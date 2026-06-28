package core

import (
	"encoding/json"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"gopowermon/plugin"
)

// Engine orchestrates the collection tick loop, buffer, DB flush, and WS broadcast.
type Engine struct {
	plugins    map[string]plugin.Plugin
	sensors    []plugin.Sensor
	sensorMap  map[string]int64 // sensor ID -> DB ID
	db         *DB
	buffer     *ReadingBuffer
	logger     *DualLogger
	totalPower []string // sensor IDs that sum to total power
	metrics    *MetricsExporter

	wsMu      sync.RWMutex
	wsClients map[*websocket.Conn]bool
}

// EngineConfig holds runtime configuration for the engine.
type EngineConfig struct {
	ActivePlugins map[string]plugin.Plugin
	Sensors       []plugin.Sensor
	TotalPower    []string
	DB            *DB
	Buffer        *ReadingBuffer
	Logger        *DualLogger
}

// NewEngine creates a new collection engine.
func NewEngine(cfg EngineConfig) *Engine {
	sensorMap := make(map[string]int64, len(cfg.Sensors))
	for _, s := range cfg.Sensors {
		id, err := cfg.DB.UpsertSensor(s.Device, s.Name, s.Type, s.Unit, s.ID)
		if err != nil {
			cfg.Logger.Error("Upsert sensor %s: %v", s.ID, err)
			continue
		}
		sensorMap[s.ID] = id
	}

	metrics := NewMetricsExporter()
	for _, s := range cfg.Sensors {
		metrics.RegisterSensor(s.ID, s.Device, s.Name, s.Type, s.Unit)
	}

	return &Engine{
		plugins:    cfg.ActivePlugins,
		sensors:    cfg.Sensors,
		sensorMap:  sensorMap,
		db:         cfg.DB,
		buffer:     cfg.Buffer,
		logger:     cfg.Logger,
		totalPower: cfg.TotalPower,
		metrics:    metrics,
		wsClients:  make(map[*websocket.Conn]bool),
	}
}

// Run starts the collection loop. Blocks until stop is called via context or signal.
func (e *Engine) Run(stop <-chan struct{}) {
	collectTicker := time.NewTicker(1 * time.Second)
	defer collectTicker.Stop()

	flushTicker := time.NewTicker(1 * time.Hour)
	defer flushTicker.Stop()

	errCount := 0

	for {
		select {
		case <-stop:
			e.finalFlush()
			return

		case <-collectTicker.C:
			readings := e.collectAll()
			if len(readings) == 0 {
				errCount++
				if errCount%60 == 1 {
					e.logger.Error("Collection returned 0 readings (%d consecutive)", errCount)
				}
				continue
			}
			if errCount > 0 {
				e.logger.Info("Collection recovered after %d empty cycles", errCount)
				errCount = 0
			}

			ts := time.Now().Unix()
			values := make(map[int64]float64, len(readings))
			readingsMap := make(map[string]float64, len(readings))

			for _, r := range readings {
				readingsMap[r.SensorID] = r.Value
				if dbID, ok := e.sensorMap[r.SensorID]; ok {
					values[dbID] = r.Value
				}
			}

			e.buffer.Add(ts, values)
			e.metrics.Update(readingsMap)

			// Compute total power
			var totalPower float64
			for _, sid := range e.totalPower {
				if v, ok := readingsMap[sid]; ok {
					totalPower += v
				}
			}

			// Broadcast to WS clients
			e.broadcast(ts, readingsMap, totalPower)

		case <-flushTicker.C:
			e.flush()
		}
	}
}

func (e *Engine) collectAll() []plugin.Reading {
	var all []plugin.Reading

	// Group sensors by plugin
	pluginSensors := make(map[string][]plugin.Sensor)
	for _, s := range e.sensors {
		for name, p := range e.plugins {
			// Check if this plugin owns this sensor by trying to collect
			discovered, _ := p.Discover()
			for _, ds := range discovered {
				if ds.ID == s.ID {
					pluginSensors[name] = append(pluginSensors[name], s)
					break
				}
			}
		}
	}

	for name, sensors := range pluginSensors {
		p := e.plugins[name]
		readings, err := p.Collect(sensors)
		if err != nil {
			e.logger.Error("Plugin %s collect error: %v", name, err)
			continue
		}
		all = append(all, readings...)
	}

	return all
}

func (e *Engine) flush() {
	cutoff := time.Now().Add(-5 * time.Minute).Unix()
	drained := e.buffer.Drain(cutoff)
	if len(drained) == 0 {
		return
	}

	if err := e.db.FlushReadings(drained); err != nil {
		e.logger.Error("Flush error: %v", err)
		// Re-add to buffer
		for _, r := range drained {
			e.buffer.Add(r.Ts, r.Values)
		}
	} else {
		e.logger.Info("Flushed %d readings to SQLite", len(drained))
	}
}

func (e *Engine) finalFlush() {
	cutoff := time.Now().Add(1 * time.Second).Unix()
	drained := e.buffer.Drain(cutoff)
	if len(drained) > 0 {
		e.logger.Info("Final flush: %d readings", len(drained))
		if err := e.db.FlushReadings(drained); err != nil {
			e.logger.Error("Final flush error: %v", err)
		}
	}
}

// --- WebSocket management ---

// AddWSClient registers a WebSocket connection for broadcasts.
func (e *Engine) AddWSClient(conn *websocket.Conn) {
	e.wsMu.Lock()
	e.wsClients[conn] = true
	e.wsMu.Unlock()
}

// RemoveWSClient unregisters a WebSocket connection.
func (e *Engine) RemoveWSClient(conn *websocket.Conn) {
	e.wsMu.Lock()
	delete(e.wsClients, conn)
	e.wsMu.Unlock()
}

func (e *Engine) broadcast(ts int64, readings map[string]float64, totalPower float64) {
	e.wsMu.RLock()
	clients := make([]*websocket.Conn, 0, len(e.wsClients))
	for c := range e.wsClients {
		clients = append(clients, c)
	}
	e.wsMu.RUnlock()

	if len(clients) == 0 {
		return
	}

	msg, err := json.Marshal(map[string]interface{}{
		"ts":          ts,
		"readings":    readings,
		"total_power": totalPower,
	})
	if err != nil {
		return
	}

	var dead []*websocket.Conn
	for _, c := range clients {
		if err := c.WriteMessage(websocket.TextMessage, msg); err != nil {
			dead = append(dead, c)
		}
	}

	if len(dead) > 0 {
		e.wsMu.Lock()
		for _, c := range dead {
			delete(e.wsClients, c)
			c.Close()
		}
		e.wsMu.Unlock()
	}
}

// Buffer returns the engine's reading buffer (for API queries).
func (e *Engine) Buffer() *ReadingBuffer { return e.buffer }

// GetDB returns the engine's database (for API queries).
func (e *Engine) GetDB() *DB { return e.db }

// Metrics returns the Prometheus metrics exporter.
func (e *Engine) Metrics() *MetricsExporter { return e.metrics }
