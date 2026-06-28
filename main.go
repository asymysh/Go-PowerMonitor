package main

import (
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/gorilla/websocket"
	"gopowermon/core"
	"gopowermon/plugin"
)

//go:embed web/*
var webFS embed.FS

// DashboardConfig holds the user's tile layout and total power formula.
type DashboardConfig struct {
	Sensors           []plugin.Sensor `json:"sensors"`
	TotalPowerSensors []string        `json:"total_power_sensors"`
	Tiles             []Tile          `json:"tiles"`
}

// Tile represents one dashboard tile.
type Tile struct {
	ID       string   `json:"id"`
	Title    string   `json:"title"`
	Type     string   `json:"type"`
	Sensors  []string `json:"sensors"`
	Position TilePos  `json:"position"`
}

// TilePos defines grid placement.
type TilePos struct {
	Row    int `json:"row"`
	Col    int `json:"col"`
	Width  int `json:"width"`
	Height int `json:"height"`
}

var (
	dashConfig DashboardConfig
	configMu   sync.RWMutex

	wsUpgrader = websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}

	engine *core.Engine
)

func main() {
	// 1. Load or init config
	loadOrInitConfig()

	// 2. Resolve data directory
	dataDir, _ := filepath.Abs("./data")
	os.MkdirAll(dataDir, 0o755)

	// 3. Logger
	logDir := filepath.Join(dataDir, "logs")
	logger, err := core.NewDualLogger(logDir, 10*1024*1024)
	if err != nil {
		log.Fatalf("Failed to create logger: %v", err)
	}
	defer logger.Close()
	logger.WriteStartupMarker()

	// 4. Open DB
	dbPath := filepath.Join(dataDir, "powermon.db")
	db, err := core.NewDB(dbPath)
	if err != nil {
		logger.Fatal("Open database: %v", err)
	}
	defer db.Close()
	logger.Info("Database opened: %s", dbPath)

	// 5. Buffer
	buffer := core.NewReadingBuffer(2 * time.Hour)

	// 6. Determine active plugins
	configMu.RLock()
	sensors := dashConfig.Sensors
	totalPower := dashConfig.TotalPowerSensors
	configMu.RUnlock()

	activePlugins := resolvePlugins(sensors, logger)

	// 7. Create engine
	engine = core.NewEngine(core.EngineConfig{
		ActivePlugins: activePlugins,
		Sensors:       sensors,
		TotalPower:    totalPower,
		DB:            db,
		Buffer:        buffer,
		Logger:        logger,
	})

	// 8. HTTP server
	mux := http.NewServeMux()
	registerRoutes(mux)

	addr := "localhost:11100"
	go func() {
		logger.Info("HTTP server listening on http://%s", addr)
		if err := http.ListenAndServe(addr, mux); err != nil {
			logger.Fatal("HTTP server: %v", err)
		}
	}()

	// 9. Signal handling
	stop := make(chan struct{})
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)

	go func() {
		<-sigCh
		logger.Info("Shutting down...")
		close(stop)
	}()

	logger.Info("GoPowerMon v2 running — %d sensors, %d plugins", len(sensors), len(activePlugins))

	// 10. Run engine (blocks until stop)
	engine.Run(stop)
	logger.Info("Shutdown complete")
}

// resolvePlugins finds which registered plugins can serve the configured sensors.
func resolvePlugins(sensors []plugin.Sensor, logger *core.DualLogger) map[string]plugin.Plugin {
	active := make(map[string]plugin.Plugin)

	allPlugins := plugin.All()
	for name, p := range allPlugins {
		if name == "fake" {
			continue
		}
		if !p.Available() {
			continue
		}
		discovered, err := p.Discover()
		if err != nil || len(discovered) == 0 {
			continue
		}

		discoveredIDs := make(map[string]bool, len(discovered))
		for _, ds := range discovered {
			discoveredIDs[ds.ID] = true
		}

		for _, s := range sensors {
			if discoveredIDs[s.ID] {
				active[name] = p
				logger.Info("Plugin '%s' active — provides sensor '%s'", name, s.ID)
				break
			}
		}
	}

	if len(active) == 0 {
		if fakeP, ok := allPlugins["fake"]; ok {
			active["fake"] = fakeP
			logger.Info("No real plugins available — using fake data")
		}
	}

	return active
}

// --- HTTP Routes ---

func registerRoutes(mux *http.ServeMux) {
	webSub, _ := fs.Sub(webFS, "web")
	mux.Handle("/web/", http.StripPrefix("/web/", http.FileServer(http.FS(webSub))))
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			http.Redirect(w, r, "/web/index.html", http.StatusFound)
			return
		}
		http.NotFound(w, r)
	})

	mux.HandleFunc("/api/sensors", handleSensors)
	mux.HandleFunc("/api/config", handleConfig)
	mux.HandleFunc("/api/discover", handleDiscover)
	mux.HandleFunc("/api/ws", handleWS)
	mux.HandleFunc("/metrics", handleMetrics)
}

func handleSensors(w http.ResponseWriter, r *http.Request) {
	configMu.RLock()
	defer configMu.RUnlock()
	writeJSON(w, dashConfig.Sensors)
}

func handleDiscover(w http.ResponseWriter, r *http.Request) {
	discovered := plugin.DiscoverAll()
	writeJSON(w, discovered)
}

func handleConfig(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		configMu.RLock()
		defer configMu.RUnlock()
		writeJSON(w, dashConfig)
	case http.MethodPost:
		var newCfg DashboardConfig
		if err := json.NewDecoder(r.Body).Decode(&newCfg); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		configMu.Lock()
		dashConfig = newCfg
		configMu.Unlock()
		saveConfig()
		writeJSON(w, map[string]string{"status": "ok"})
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func handleWS(w http.ResponseWriter, r *http.Request) {
	conn, err := wsUpgrader.Upgrade(w, r, nil)
	if err != nil {
		log.Printf("WS upgrade error: %v", err)
		return
	}

	engine.AddWSClient(conn)

	for {
		if _, _, err := conn.ReadMessage(); err != nil {
			break
		}
	}

	engine.RemoveWSClient(conn)
	conn.Close()
}

func handleMetrics(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	w.Write([]byte(engine.Metrics().Export()))
}

// --- Config ---

func loadOrInitConfig() {
	data, err := os.ReadFile("config.json")
	if err == nil {
		if json.Unmarshal(data, &dashConfig) == nil && len(dashConfig.Sensors) > 0 {
			return
		}
	}

	// Auto-discover and create default config
	discovered := plugin.DiscoverAll()
	var allSensors []plugin.Sensor
	seen := make(map[string]bool)

	// Prefer real plugins over fake — add real ones first
	for name, sensors := range discovered {
		if name == "fake" {
			continue
		}
		for _, s := range sensors {
			if !seen[s.ID] {
				seen[s.ID] = true
				allSensors = append(allSensors, s)
			}
		}
	}

	// Only fall back to fake if no real sensors found
	if len(allSensors) == 0 {
		if fakeSensors, ok := discovered["fake"]; ok {
			allSensors = fakeSensors
		}
	}

	// Auto-pick total power sensor
	var totalPower []string
	for _, s := range allSensors {
		if s.Type == "power" && (contains(s.ID, "total") || contains(s.Name, "Total")) {
			totalPower = append(totalPower, s.ID)
		}
	}

	dashConfig = DashboardConfig{
		Sensors:           allSensors,
		TotalPowerSensors: totalPower,
		Tiles:             generateDefaultTiles(allSensors, totalPower),
	}
	saveConfig()
}

func generateDefaultTiles(sensors []plugin.Sensor, totalPower []string) []Tile {
	var tiles []Tile
	id := 1

	if len(totalPower) > 0 {
		tiles = append(tiles, Tile{
			ID: fmt.Sprintf("t%d", id), Title: "System Power", Type: "gauge",
			Sensors: totalPower, Position: TilePos{Row: 0, Col: 0, Width: 2, Height: 1},
		})
		id++
	}

	// Stat cards grouped by device
	devices := map[string][]string{}
	for _, s := range sensors {
		devices[s.Device] = append(devices[s.Device], s.ID)
	}
	col := 2
	for device, sensorIDs := range devices {
		short := device
		if len(short) > 15 {
			parts := splitWords(short)
			if len(parts) > 2 {
				short = parts[0] + " " + parts[1]
			}
		}
		tiles = append(tiles, Tile{
			ID: fmt.Sprintf("t%d", id), Title: short, Type: "stat-card",
			Sensors: sensorIDs, Position: TilePos{Row: 0, Col: col % 4, Width: 1, Height: 1},
		})
		id++
		col++
	}

	// Temperature chart
	var tempIDs []string
	for _, s := range sensors {
		if s.Type == "temperature" {
			tempIDs = append(tempIDs, s.ID)
		}
	}
	if len(tempIDs) > 0 {
		tiles = append(tiles, Tile{
			ID: fmt.Sprintf("t%d", id), Title: "Temperatures", Type: "multi-line",
			Sensors: tempIDs, Position: TilePos{Row: 1, Col: 0, Width: 2, Height: 1},
		})
		id++
	}

	// Power history
	var powerIDs []string
	for _, s := range sensors {
		if s.Type == "power" {
			powerIDs = append(powerIDs, s.ID)
		}
	}
	if len(powerIDs) > 0 {
		tiles = append(tiles, Tile{
			ID: fmt.Sprintf("t%d", id), Title: "Power History", Type: "history",
			Sensors: powerIDs, Position: TilePos{Row: 1, Col: 2, Width: 2, Height: 1},
		})
		id++
	}

	// Cost summary
	if len(totalPower) > 0 {
		tiles = append(tiles, Tile{
			ID: fmt.Sprintf("t%d", id), Title: "Energy Cost", Type: "cost-summary",
			Sensors: totalPower, Position: TilePos{Row: 2, Col: 0, Width: 4, Height: 1},
		})
	}

	return tiles
}

func saveConfig() {
	data, _ := json.MarshalIndent(dashConfig, "", "  ")
	os.WriteFile("config.json", data, 0o644)
}

func writeJSON(w http.ResponseWriter, data interface{}) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(data)
}

func contains(s, substr string) bool {
	return len(s) >= len(substr) && (s == substr || len(s) > 0 && containsLower(s, substr))
}

func containsLower(s, sub string) bool {
	sl := toLower(s)
	subl := toLower(sub)
	for i := 0; i <= len(sl)-len(subl); i++ {
		if sl[i:i+len(subl)] == subl {
			return true
		}
	}
	return false
}

func toLower(s string) string {
	b := make([]byte, len(s))
	for i := range s {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		b[i] = c
	}
	return string(b)
}

func splitWords(s string) []string {
	var words []string
	word := ""
	for _, c := range s {
		if c == ' ' || c == '-' || c == '_' {
			if word != "" {
				words = append(words, word)
				word = ""
			}
		} else {
			word += string(c)
		}
	}
	if word != "" {
		words = append(words, word)
	}
	return words
}
