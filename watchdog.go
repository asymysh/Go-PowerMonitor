package main

import (
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Watchdog monitors LHM health and restarts it when needed.
type Watchdog struct {
	mu              sync.Mutex
	lhmEndpoint     string
	lhmExePath      string
	consecutiveFails int
	lastRestart     time.Time
	restartCount    int
	maxRestarts     int           // max restarts before giving up (resets after stable period)
	stableAfter     time.Duration // how long LHM must be up to reset restart count
	failThreshold   int           // consecutive failures before restart
	backoffBase     time.Duration // base backoff between restarts
}

func NewWatchdog(lhmEndpoint string) *Watchdog {
	// Find LHM executable
	lhmPath := findLHMPath()
	if lhmPath == "" {
		log.Println("[watchdog] WARNING: Could not find LibreHardwareMonitor.exe — auto-restart disabled")
	} else {
		log.Printf("[watchdog] LHM path: %s", lhmPath)
	}

	return &Watchdog{
		lhmEndpoint:   lhmEndpoint,
		lhmExePath:    lhmPath,
		maxRestarts:   10,
		stableAfter:   10 * time.Minute,
		failThreshold: 5, // 5 consecutive failures (~5 seconds) before restart
		backoffBase:   5 * time.Second,
	}
}

// findLHMPath searches common locations for LHM executable.
func findLHMPath() string {
	candidates := []string{
		`C:\Program Files\LibreHardwareMonitor\LibreHardwareMonitor.exe`,
		`C:\Program Files (x86)\LibreHardwareMonitor\LibreHardwareMonitor.exe`,
	}

	// Also check next to our own executable
	if exePath, err := os.Executable(); err == nil {
		dir := filepath.Dir(exePath)
		candidates = append(candidates, filepath.Join(dir, "LibreHardwareMonitor", "LibreHardwareMonitor.exe"))
	}

	// Check PATH
	if p, err := exec.LookPath("LibreHardwareMonitor.exe"); err == nil {
		candidates = append([]string{p}, candidates...)
	}

	for _, p := range candidates {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return ""
}

// ReportSuccess is called after a successful LHM fetch.
func (w *Watchdog) ReportSuccess() {
	w.mu.Lock()
	defer w.mu.Unlock()

	w.consecutiveFails = 0

	// Reset restart count if LHM has been stable long enough
	if w.restartCount > 0 && time.Since(w.lastRestart) > w.stableAfter {
		log.Printf("[watchdog] LHM stable for %v — resetting restart counter", w.stableAfter)
		w.restartCount = 0
	}
}

// ReportFailure is called after a failed LHM fetch. Returns true if caller
// should skip this tick (watchdog is handling recovery).
func (w *Watchdog) ReportFailure(err error) bool {
	w.mu.Lock()
	defer w.mu.Unlock()

	w.consecutiveFails++

	if w.consecutiveFails < w.failThreshold {
		return false // not enough failures yet, keep trying
	}

	if w.lhmExePath == "" {
		if w.consecutiveFails == w.failThreshold {
			log.Println("[watchdog] LHM unreachable but no exe path found — cannot auto-restart")
		}
		return false
	}

	if w.restartCount >= w.maxRestarts {
		if w.consecutiveFails == w.failThreshold {
			log.Printf("[watchdog] LHM unreachable — max restarts (%d) exhausted, giving up", w.maxRestarts)
		}
		return false
	}

	// Exponential backoff: 5s, 10s, 20s, 40s, ...
	backoff := w.backoffBase * time.Duration(1<<uint(w.restartCount))
	if backoff > 5*time.Minute {
		backoff = 5 * time.Minute
	}

	if time.Since(w.lastRestart) < backoff {
		return true // still in backoff window, skip
	}

	// Restart LHM
	w.restartCount++
	w.lastRestart = time.Now()
	w.consecutiveFails = 0

	log.Printf("[watchdog] LHM unreachable — restarting (attempt %d/%d)", w.restartCount, w.maxRestarts)

	go w.restartLHM()
	return true
}

// restartLHM kills any existing LHM process and starts a fresh one.
func (w *Watchdog) restartLHM() {
	// Kill existing LHM processes
	killCmd := exec.Command("taskkill", "/F", "/IM", "LibreHardwareMonitor.exe")
	killCmd.Run() // ignore errors — process may not exist

	time.Sleep(2 * time.Second)

	// Start LHM hidden — no visible window
	cmd := exec.Command(w.lhmExePath)
	cmd.Dir = filepath.Dir(w.lhmExePath)
	cmd.Stdout = nil
	cmd.Stderr = nil
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow: true,
	}

	if err := cmd.Start(); err != nil {
		log.Printf("[watchdog] Failed to start LHM: %v", err)
		return
	}

	log.Printf("[watchdog] LHM started (PID %d) — waiting for web server...", cmd.Process.Pid)

	// Don't wait for the process — let it run independently
	go cmd.Wait()

	// Wait for web server to become available
	for i := 0; i < 30; i++ {
		time.Sleep(2 * time.Second)
		_, err := fetchLHMTree(w.lhmEndpoint)
		if err == nil {
			log.Println("[watchdog] LHM web server is up")
			return
		}
	}
	log.Println("[watchdog] WARNING: LHM started but web server not responding after 60s")
}

// IsLHMProcess checks if a process name looks like LHM.
func isLHMRunning() bool {
	cmd := exec.Command("tasklist", "/FI", "IMAGENAME eq LibreHardwareMonitor.exe", "/FO", "CSV", "/NH")
	out, err := cmd.Output()
	if err != nil {
		return false
	}
	return strings.Contains(string(out), "LibreHardwareMonitor")
}

// CheckLHMHealth does a proactive health check (call periodically).
func (w *Watchdog) CheckLHMHealth() error {
	_, err := fetchLHMTree(w.lhmEndpoint)
	if err != nil {
		// Check if process is even running
		if !isLHMRunning() {
			return fmt.Errorf("LHM process not running: %w", err)
		}
		return fmt.Errorf("LHM running but web server unreachable: %w", err)
	}
	return nil
}
