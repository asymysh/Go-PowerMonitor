package main

import (
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"
	"time"
)

var _ = log.Println // keep log imported for waitForLHMWithWatchdog

// Config holds the application configuration loaded from config.json.
type Config struct {
	LHMEndpoint     string  `json:"lhm_endpoint"`
	ListenAddr      string  `json:"listen_addr"`
	ElectricityRate float64 `json:"electricity_rate"`
	Currency        string  `json:"currency"`
	DataDir         string  `json:"data_dir"`
	Retention       struct {
		RawHours   int `json:"raw_hours"`
		MinuteDays int `json:"minute_days"`
	} `json:"retention"`
}

func main() {
	// 1. Load config (before logger, need data dir)
	cfg, err := loadConfig()
	if err != nil {
		log.Fatalf("Failed to load config: %v", err)
	}

	// 2. Resolve data directory
	dataDir, err := filepath.Abs(cfg.DataDir)
	if err != nil {
		log.Fatalf("Resolve data dir: %v", err)
	}
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		log.Fatalf("Create data dir: %v", err)
	}

	// 3. Set up dual logger: rotating general log (10MB) + persistent error log
	logDir := filepath.Join(dataDir, "logs")
	logger, err := NewDualLogger(logDir, 10*1024*1024) // 10 MB max
	if err != nil {
		log.Fatalf("Failed to create logger: %v", err)
	}
	defer logger.Close()
	logger.WriteStartupMarker()

	logger.Info("Config loaded: LHM=%s, Listen=%s, Rate=%.2f %s/kWh",
		cfg.LHMEndpoint, cfg.ListenAddr, cfg.ElectricityRate, cfg.Currency)

	// 4. Open SQLite DB
	dbPath := filepath.Join(dataDir, "powermon.db")
	db, err := NewDB(dbPath)
	if err != nil {
		logger.Fatal("Open database: %v", err)
	}
	defer db.Close()
	logger.Info("Database opened: %s", dbPath)

	// 5. Create watchdog for LHM
	watchdog := NewWatchdog(cfg.LHMEndpoint)

	// 6. Wait for LHM — watchdog will auto-start it if not running
	logger.Info("Waiting for LibreHardwareMonitor at %s ...", cfg.LHMEndpoint)
	if err := waitForLHMWithWatchdog(cfg.LHMEndpoint, watchdog, 120*time.Second); err != nil {
		logger.Fatal("LHM not reachable after 120s: %v", err)
	}
	logger.Info("LHM connection established")

	// 7. Auto-discover sensors
	sensors, err := autoDiscoverSensors(cfg.LHMEndpoint)
	if err != nil {
		logger.Fatal("Sensor discovery failed: %v", err)
	}
	for _, s := range sensors {
		logger.Info("  [%s] %s / %s (%s) label=%s lhmID=%d", s.Type, s.Device, s.Name, s.Unit, s.Label, s.LhmID)
	}

	// 8. Upsert sensors into DB
	for i := range sensors {
		id, err := db.UpsertSensor(sensors[i].Device, sensors[i].Name, sensors[i].Type, sensors[i].Unit, sensors[i].Label)
		if err != nil {
			logger.Fatal("Upsert sensor %s: %v", sensors[i].Label, err)
		}
		sensors[i].DbID = id
	}
	logger.Info("All %d sensors registered in database", len(sensors))

	// 9. Seed electricity settings if not already set
	existing, _ := db.GetSetting("electricity_rate")
	if existing == "" {
		db.SetSetting("electricity_rate", fmt.Sprintf("%.4f", cfg.ElectricityRate))
		db.SetSetting("currency", cfg.Currency)
		logger.Info("Seeded electricity rate: %.2f %s/kWh", cfg.ElectricityRate, cfg.Currency)
	}

	// 10. Create reading buffer (2 hours)
	buffer := NewReadingBuffer(2 * time.Hour)

	// 11. Sensor state — mutable, protected by mutex for re-discovery
	state := &sensorState{
		sensors:    sensors,
		lhmToDbID:  buildLhmToDbIDMap(sensors),
		powerDbIDs: buildPowerDbIDs(sensors),
	}

	// 12. Create server with self-healing HTTP loop
	srv := NewServer(db, buffer, sensors, cfg)

	// HTTP server runs in a supervised goroutine: if ListenAndServe ever
	// returns, the loop logs the failure and restarts after a backoff. This
	// covers transient port conflicts at boot (e.g., network stack not ready)
	// and any other catastrophic listener failure.
	go superviseHTTPServer(srv, cfg.ListenAddr, logger)

	// 12. Collection ticker (1s)
	collectTicker := time.NewTicker(1 * time.Second)
	defer collectTicker.Stop()

	// 13. Flush ticker (1 hour)
	flushTicker := time.NewTicker(1 * time.Hour)
	defer flushTicker.Stop()

	// 14. Health check ticker (30s) — proactive LHM monitoring
	healthTicker := time.NewTicker(30 * time.Second)
	defer healthTicker.Stop()

	// 15. Signal handling
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)

	logger.Info("GoPowerMon running — collecting every 1s, flushing hourly")

	// Panic recovery: any unexpected panic in a tick handler should NOT kill
	// the entire process. Log it and keep going.
	defer func() {
		if r := recover(); r != nil {
			logger.Error("PANIC in main loop (recovered, restarting): %v", r)
			// Re-invoke ourselves via os.Exit + Task Scheduler restart
			os.Exit(2)
		}
	}()

	errCount := 0
	for {
		select {
		case <-collectTicker.C:
			state.mu.RLock()
			currentSensors := state.sensors
			currentMap := state.lhmToDbID
			currentPowerIDs := state.powerDbIDs
			state.mu.RUnlock()

			raw, err := collectAll(cfg.LHMEndpoint, currentSensors)
			if err != nil {
				errCount++
				if errCount%60 == 1 {
					logger.Error("Collection failed (%d consecutive): %v", errCount, err)
				}
				if watchdog.ReportFailure(err) {
					continue
				}
				continue
			}
			if errCount > 0 {
				logger.Info("Collection recovered after %d errors", errCount)
				errCount = 0
			}
			watchdog.ReportSuccess()

			values := make(map[int64]float64, len(raw))
			for lhmID, val := range raw {
				if dbID, ok := currentMap[lhmID]; ok {
					values[dbID] = val
				}
			}

			ts := time.Now().Unix()
			buffer.Add(ts, values)

			reading := BufferedReading{Ts: ts, Values: values}
			totalPower := buffer.TotalPower(currentPowerIDs)
			srv.Broadcast(reading, totalPower)

		case <-healthTicker.C:
			if err := watchdog.CheckLHMHealth(); err != nil {
				logger.Error("[health] %v", err)

				if watchdog.restartCount > 0 {
					newSensors, discErr := autoDiscoverSensors(cfg.LHMEndpoint)
					if discErr == nil && len(newSensors) > 0 {
						for i := range newSensors {
							id, uErr := db.UpsertSensor(newSensors[i].Device, newSensors[i].Name, newSensors[i].Type, newSensors[i].Unit, newSensors[i].Label)
							if uErr != nil {
								logger.Error("[health] Re-upsert sensor %s: %v", newSensors[i].Label, uErr)
								continue
							}
							newSensors[i].DbID = id
						}

						state.mu.Lock()
						state.sensors = newSensors
						state.lhmToDbID = buildLhmToDbIDMap(newSensors)
						state.powerDbIDs = buildPowerDbIDs(newSensors)
						state.mu.Unlock()

						srv.UpdateSensors(newSensors)
						logger.Info("[health] Re-discovered %d sensors after LHM restart", len(newSensors))
					}
				}
			}

		case <-flushTicker.C:
			cutoff := time.Now().Add(-5 * time.Minute).Unix()
			drained := buffer.Drain(cutoff)

			if len(drained) > 0 {
				if err := db.FlushReadings(drained); err != nil {
					logger.Error("Flush error: %v", err)
					for _, r := range drained {
						buffer.Add(r.Ts, r.Values)
					}
				} else {
					logger.Info("Flushed %d readings to SQLite", len(drained))
				}
			}

			if err := db.Compact(cfg.Retention.RawHours, cfg.Retention.MinuteDays); err != nil {
				logger.Error("Compaction error: %v", err)
			}

		case sig := <-sigCh:
			logger.Info("Received signal %v, shutting down...", sig)

			cutoff := time.Now().Add(1 * time.Second).Unix()
			drained := buffer.Drain(cutoff)
			if len(drained) > 0 {
				logger.Info("Final flush: %d readings", len(drained))
				if err := db.FlushReadings(drained); err != nil {
					logger.Error("Final flush error: %v", err)
				}
			}

			db.Close()
			logger.Info("Shutdown complete")
			return
		}
	}
}

// sensorState holds the mutable sensor configuration, protected by a mutex
// for safe re-discovery after LHM restarts.
type sensorState struct {
	mu         sync.RWMutex
	sensors    []DiscoveredSensor
	lhmToDbID  map[int]int64
	powerDbIDs []int64
}

func buildLhmToDbIDMap(sensors []DiscoveredSensor) map[int]int64 {
	m := make(map[int]int64, len(sensors))
	for _, s := range sensors {
		m[s.LhmID] = s.DbID
	}
	return m
}

func buildPowerDbIDs(sensors []DiscoveredSensor) []int64 {
	var ids []int64
	for _, s := range sensors {
		if s.Type == "Power" {
			ids = append(ids, s.DbID)
		}
	}
	return ids
}

// waitForLHMWithWatchdog waits for LHM, using the watchdog to start it if needed.
func waitForLHMWithWatchdog(endpoint string, wd *Watchdog, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	client := &http.Client{Timeout: 3 * time.Second}

	attempt := 0
	for time.Now().Before(deadline) {
		attempt++
		resp, err := client.Get(endpoint + "/data.json")
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return nil
			}
		}

		// After 5 failed attempts, try starting LHM via watchdog
		if attempt == 5 && !isLHMRunning() {
			log.Println("LHM not running — watchdog starting it...")
			wd.restartLHM()
		}

		time.Sleep(2 * time.Second)
	}

	return fmt.Errorf("LHM at %s did not respond within %v", endpoint, timeout)
}

// superviseHTTPServer runs the HTTP server in a loop that restarts on any failure.
// Uses exponential backoff capped at 30 seconds. This guarantees the dashboard
// will eventually come back up even after transient port conflicts at boot.
func superviseHTTPServer(srv *Server, addr string, logger *DualLogger) {
	backoff := 1 * time.Second
	maxBackoff := 30 * time.Second
	consecutiveFails := 0

	for {
		// Fresh mux + server every iteration — ListenAndServe can't be reused
		mux := http.NewServeMux()
		srv.RegisterRoutes(mux)
		httpServer := &http.Server{
			Addr:    addr,
			Handler: mux,
		}

		// Synchronous probe: bind a listener to verify the port is available
		// before declaring the server "up". This catches the silent boot-time
		// race where ListenAndServe blocks but never actually listens.
		listener, err := net.Listen("tcp", addr)
		if err != nil {
			consecutiveFails++
			if consecutiveFails == 1 || consecutiveFails%10 == 0 {
				logger.Error("HTTP listener bind failed (%d consecutive): %v — retrying in %v", consecutiveFails, err, backoff)
			}
			time.Sleep(backoff)
			backoff *= 2
			if backoff > maxBackoff {
				backoff = maxBackoff
			}
			continue
		}

		// Successfully bound. Reset backoff counter.
		if consecutiveFails > 0 {
			logger.Info("HTTP listener recovered after %d failures", consecutiveFails)
		}
		consecutiveFails = 0
		backoff = 1 * time.Second

		logger.Info("HTTP server listening on http://%s", addr)
		err = httpServer.Serve(listener)

		// Serve returned — either ErrServerClosed (graceful shutdown) or fatal.
		// In either case, log and re-loop. We never give up.
		if err != nil && err != http.ErrServerClosed {
			logger.Error("HTTP server stopped unexpectedly: %v — restarting", err)
		} else {
			logger.Error("HTTP server returned without error (unexpected) — restarting")
		}

		// Brief pause before restart to avoid tight crash loops
		time.Sleep(2 * time.Second)
	}
}

// loadConfig searches for config.json next to the executable first, then in cwd.
func loadConfig() (*Config, error) {
	exePath, err := os.Executable()
	if err == nil {
		exeDir := filepath.Dir(exePath)
		cfgPath := filepath.Join(exeDir, "config.json")
		if cfg, err := readConfig(cfgPath); err == nil {
			return cfg, nil
		}
	}
	cfgPath := "config.json"
	if cfg, err := readConfig(cfgPath); err == nil {
		return cfg, nil
	}
	return nil, fmt.Errorf("config.json not found next to executable or in current directory")
}

func readConfig(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	if cfg.LHMEndpoint == "" {
		cfg.LHMEndpoint = "http://localhost:8085"
	}
	if cfg.ListenAddr == "" {
		cfg.ListenAddr = "localhost:11100"
	}
	if cfg.Currency == "" {
		cfg.Currency = "₹"
	}
	if cfg.DataDir == "" {
		cfg.DataDir = "./data"
	}
	if cfg.Retention.RawHours == 0 {
		cfg.Retention.RawHours = 48
	}
	if cfg.Retention.MinuteDays == 0 {
		cfg.Retention.MinuteDays = 30
	}
	return &cfg, nil
}
