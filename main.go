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
	"syscall"
	"time"
)

// Config holds the application configuration loaded from config.json.
type Config struct {
	ListenAddr      string  `json:"listen_addr"`
	ElectricityRate float64 `json:"electricity_rate"`
	Currency        string  `json:"currency"`
	DataDir         string  `json:"data_dir"`
	SmartctlPath    string  `json:"smartctl_path"`
	Retention       struct {
		RawHours   int `json:"raw_hours"`
		MinuteDays int `json:"minute_days"`
	} `json:"retention"`
}

// DiscoveredSensor represents a sensor in the system.
type DiscoveredSensor struct {
	Device string
	Name   string
	Type   string // "Power" or "Temperature" or "Load"
	Unit   string // "W", "°C", "%"
	Label  string
	DbID   int64
}

func main() {
	// 1. Load config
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

	// 3. Set up dual logger
	logDir := filepath.Join(dataDir, "logs")
	logger, err := NewDualLogger(logDir, 10*1024*1024)
	if err != nil {
		log.Fatalf("Failed to create logger: %v", err)
	}
	defer logger.Close()
	logger.WriteStartupMarker()

	logger.Info("Config loaded: Listen=%s, Rate=%.2f %s/kWh",
		cfg.ListenAddr, cfg.ElectricityRate, cfg.Currency)

	// 4. Open SQLite DB
	dbPath := filepath.Join(dataDir, "powermon.db")
	db, err := NewDB(dbPath)
	if err != nil {
		logger.Fatal("Open database: %v", err)
	}
	defer db.Close()
	logger.Info("Database opened: %s", dbPath)

	// 5. Initialize collector (IOKit connection)
	collector, err := NewCollector(cfg.SmartctlPath)
	if err != nil {
		logger.Fatal("Failed to init collector: %v", err)
	}
	defer collector.Close()
	logger.Info("IOKit collector initialized")

	// 6. Define sensors — static for this Hackintosh
	sensors := []DiscoveredSensor{
		{Device: "AMD Ryzen 5 3600", Name: "Package Power", Type: "PowerComponent", Unit: "W", Label: "cpu_package_power"},
		{Device: "AMD Ryzen 5 3600", Name: "Package Temp", Type: "Temperature", Unit: "°C", Label: "cpu_package_temp"},
		{Device: "AMD Ryzen 5 3600", Name: "CPU Load", Type: "Load", Unit: "%", Label: "cpu_load"},
		{Device: "System", Name: "Total Power (Wall)", Type: "Power", Unit: "W", Label: "system_total_power"},
		{Device: "AMD Radeon GPU", Name: "GPU Temp", Type: "Temperature", Unit: "°C", Label: "gpu_temp"},
		{Device: "AMD Radeon GPU", Name: "GPU Utilization", Type: "Load", Unit: "%", Label: "gpu_utilization"},
		{Device: "Samsung NVMe", Name: "SSD Temp", Type: "Temperature", Unit: "°C", Label: "ssd_temp"},
	}

	// 7. Upsert sensors into DB
	for i := range sensors {
		id, err := db.UpsertSensor(sensors[i].Device, sensors[i].Name, sensors[i].Type, sensors[i].Unit, sensors[i].Label)
		if err != nil {
			logger.Fatal("Upsert sensor %s: %v", sensors[i].Label, err)
		}
		sensors[i].DbID = id
	}
	logger.Info("All %d sensors registered in database", len(sensors))

	// 8. Seed electricity settings
	existing, _ := db.GetSetting("electricity_rate")
	if existing == "" {
		db.SetSetting("electricity_rate", fmt.Sprintf("%.4f", cfg.ElectricityRate))
		db.SetSetting("currency", cfg.Currency)
		logger.Info("Seeded electricity rate: %.2f %s/kWh", cfg.ElectricityRate, cfg.Currency)
	}

	// 9. Create reading buffer (2 hours)
	buffer := NewReadingBuffer(2 * time.Hour)

	// 10. Build lookup maps
	powerDbIDs := buildPowerDbIDs(sensors)

	// 11. Create server
	srv := NewServer(db, buffer, sensors, cfg)

	// 12. HTTP server in supervised goroutine
	go superviseHTTPServer(srv, cfg.ListenAddr, logger)

	// 13. Collection ticker (1s)
	collectTicker := time.NewTicker(1 * time.Second)
	defer collectTicker.Stop()

	// 14. Flush ticker (1 hour)
	flushTicker := time.NewTicker(1 * time.Hour)
	defer flushTicker.Stop()

	// 15. Signal handling
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)

	logger.Info("GoPowerMon (macOS) running — collecting every 1s, flushing hourly")

	errCount := 0
	for {
		select {
		case <-collectTicker.C:
			reading, err := collector.Collect()
			if err != nil {
				errCount++
				if errCount%60 == 1 {
					logger.Error("Collection failed (%d consecutive): %v", errCount, err)
				}
				continue
			}
			if errCount > 0 {
				logger.Info("Collection recovered after %d errors", errCount)
				errCount = 0
			}

			// Map reading fields to sensor DB IDs
			values := mapReadingToValues(reading, sensors)

			ts := reading.Ts
			buffer.Add(ts, values)

			bufReading := BufferedReading{Ts: ts, Values: values}
			totalPower := buffer.TotalPower(powerDbIDs)
			srv.Broadcast(bufReading, totalPower)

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

// mapReadingToValues converts a SensorReading to a map keyed by DB sensor ID.
func mapReadingToValues(r SensorReading, sensors []DiscoveredSensor) map[int64]float64 {
	values := make(map[int64]float64, len(sensors))
	for _, s := range sensors {
		switch s.Label {
		case "cpu_package_power":
			values[s.DbID] = r.CPUPowerW
		case "cpu_package_temp":
			values[s.DbID] = r.CPUTempC
		case "cpu_load":
			values[s.DbID] = r.CPULoadPct
		case "system_total_power":
			values[s.DbID] = r.SystemTotalW
		case "gpu_temp":
			values[s.DbID] = r.GPUTempC
		case "gpu_utilization":
			values[s.DbID] = r.GPUUtilPct
		case "ssd_temp":
			values[s.DbID] = r.SSDTempC
		}
	}
	return values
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

// superviseHTTPServer runs the HTTP server in a self-healing loop.
func superviseHTTPServer(srv *Server, addr string, logger *DualLogger) {
	backoff := 1 * time.Second
	maxBackoff := 30 * time.Second
	consecutiveFails := 0

	for {
		mux := http.NewServeMux()
		srv.RegisterRoutes(mux)
		httpServer := &http.Server{
			Addr:    addr,
			Handler: mux,
		}

		listener, err := net.Listen("tcp", addr)
		if err != nil {
			consecutiveFails++
			if consecutiveFails == 1 || consecutiveFails%10 == 0 {
				logger.Error("HTTP listener bind failed (%d): %v — retrying in %v", consecutiveFails, err, backoff)
			}
			time.Sleep(backoff)
			backoff *= 2
			if backoff > maxBackoff {
				backoff = maxBackoff
			}
			continue
		}

		if consecutiveFails > 0 {
			logger.Info("HTTP listener recovered after %d failures", consecutiveFails)
		}
		consecutiveFails = 0
		backoff = 1 * time.Second

		logger.Info("HTTP server listening on http://%s", addr)
		err = httpServer.Serve(listener)

		if err != nil && err != http.ErrServerClosed {
			logger.Error("HTTP server stopped: %v — restarting", err)
		}
		time.Sleep(2 * time.Second)
	}
}

// loadConfig searches for config.json next to the executable, then cwd.
func loadConfig() (*Config, error) {
	exePath, err := os.Executable()
	if err == nil {
		exeDir := filepath.Dir(exePath)
		cfgPath := filepath.Join(exeDir, "config.json")
		if cfg, err := readConfig(cfgPath); err == nil {
			return cfg, nil
		}
	}
	if cfg, err := readConfig("config.json"); err == nil {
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
	if cfg.ListenAddr == "" {
		cfg.ListenAddr = "localhost:11100"
	}
	if cfg.Currency == "" {
		cfg.Currency = "₹"
	}
	if cfg.DataDir == "" {
		cfg.DataDir = "./data"
	}
	if cfg.SmartctlPath == "" {
		cfg.SmartctlPath = "/usr/local/bin/smartctl"
	}
	if cfg.Retention.RawHours == 0 {
		cfg.Retention.RawHours = 48
	}
	if cfg.Retention.MinuteDays == 0 {
		cfg.Retention.MinuteDays = 30
	}
	return &cfg, nil
}
