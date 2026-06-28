package core

import (
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// RotatingWriter writes to a file, rotating when it exceeds maxBytes.
// Old file is renamed to .1 (only 1 backup kept).
type RotatingWriter struct {
	mu       sync.Mutex
	filePath string
	maxBytes int64
	file     *os.File
	written  int64
}

func NewRotatingWriter(path string, maxBytes int64) (*RotatingWriter, error) {
	rw := &RotatingWriter{
		filePath: path,
		maxBytes: maxBytes,
	}
	if err := rw.openFile(); err != nil {
		return nil, err
	}
	return rw, nil
}

func (rw *RotatingWriter) openFile() error {
	f, err := os.OpenFile(rw.filePath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		return err
	}
	// Get current size
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return err
	}
	rw.file = f
	rw.written = info.Size()
	return nil
}

func (rw *RotatingWriter) Write(p []byte) (n int, err error) {
	rw.mu.Lock()
	defer rw.mu.Unlock()

	// Check if rotation needed
	if rw.written+int64(len(p)) > rw.maxBytes {
		rw.rotate()
	}

	n, err = rw.file.Write(p)
	rw.written += int64(n)
	return
}

func (rw *RotatingWriter) rotate() {
	rw.file.Close()

	// Remove old backup
	backup := rw.filePath + ".1"
	os.Remove(backup)

	// Rename current to backup
	os.Rename(rw.filePath, backup)

	// Open fresh file
	rw.openFile()
}

func (rw *RotatingWriter) Close() error {
	rw.mu.Lock()
	defer rw.mu.Unlock()
	if rw.file != nil {
		return rw.file.Close()
	}
	return nil
}

// ErrorWriter appends to an error-only log file. Never rotated.
type ErrorWriter struct {
	mu       sync.Mutex
	filePath string
	file     *os.File
}

func NewErrorWriter(path string) (*ErrorWriter, error) {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		return nil, err
	}
	return &ErrorWriter{filePath: path, file: f}, nil
}

func (ew *ErrorWriter) Write(p []byte) (n int, err error) {
	ew.mu.Lock()
	defer ew.mu.Unlock()
	return ew.file.Write(p)
}

func (ew *ErrorWriter) Close() error {
	ew.mu.Lock()
	defer ew.mu.Unlock()
	if ew.file != nil {
		return ew.file.Close()
	}
	return nil
}

// DualLogger splits log output: everything goes to the rotating log,
// errors also go to the persistent error log.
type DualLogger struct {
	infoLogger  *log.Logger // general log (rotating)
	errorLogger *log.Logger // error-only log (persistent)
	rotWriter   *RotatingWriter
	errWriter   *ErrorWriter
}

func NewDualLogger(logDir string, maxBytes int64) (*DualLogger, error) {
	if err := os.MkdirAll(logDir, 0755); err != nil {
		return nil, fmt.Errorf("create log dir: %w", err)
	}

	rotWriter, err := NewRotatingWriter(filepath.Join(logDir, "powermon.log"), maxBytes)
	if err != nil {
		return nil, fmt.Errorf("create rotating log: %w", err)
	}

	errWriter, err := NewErrorWriter(filepath.Join(logDir, "errors.log"))
	if err != nil {
		rotWriter.Close()
		return nil, fmt.Errorf("create error log: %w", err)
	}

	// General logger writes to rotating file
	infoLogger := log.New(rotWriter, "[powermon] ", log.LstdFlags|log.Lmsgprefix)

	// Error logger writes to BOTH rotating file AND persistent error file
	errorMulti := io.MultiWriter(rotWriter, errWriter)
	errorLogger := log.New(errorMulti, "[powermon] ", log.LstdFlags|log.Lmsgprefix)

	return &DualLogger{
		infoLogger:  infoLogger,
		errorLogger: errorLogger,
		rotWriter:   rotWriter,
		errWriter:   errWriter,
	}, nil
}

func (dl *DualLogger) Info(format string, args ...interface{}) {
	dl.infoLogger.Printf(format, args...)
}

func (dl *DualLogger) Error(format string, args ...interface{}) {
	// Prefix with ERROR and timestamp in error log
	msg := fmt.Sprintf(format, args...)
	dl.errorLogger.Printf("ERROR %s", msg)
}

func (dl *DualLogger) Fatal(format string, args ...interface{}) {
	msg := fmt.Sprintf(format, args...)
	dl.errorLogger.Printf("FATAL %s", msg)
	dl.Close()
	os.Exit(1)
}

func (dl *DualLogger) Close() {
	dl.rotWriter.Close()
	dl.errWriter.Close()
}

// WriteStartupMarker writes a separator to the error log on each startup.
func (dl *DualLogger) WriteStartupMarker() {
	ts := time.Now().Format("2006-01-02 15:04:05")
	marker := fmt.Sprintf("\n========== GoPowerMon started at %s ==========\n", ts)
	dl.errWriter.Write([]byte(marker))
}
