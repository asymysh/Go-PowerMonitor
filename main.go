package main

import (
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/gorilla/websocket"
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
	Type     string   `json:"type"`     // gauge, stat-card, multi-line, history, cost-summary
	Sensors  []string `json:"sensors"`  // sensor IDs bound to this tile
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
	config   DashboardConfig
	configMu sync.RWMutex

	wsUpgrader = websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}
	wsClients  = make(map[*websocket.Conn]bool)
	wsMu       sync.RWMutex
)

func main() {
	loadOrInitConfig()

	mux := http.NewServeMux()

	// Static files
	webSub, _ := fs.Sub(webFS, "web")
	mux.Handle("/web/", http.StripPrefix("/web/", http.FileServer(http.FS(webSub))))
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			http.Redirect(w, r, "/web/index.html", http.StatusFound)
			return
		}
		http.NotFound(w, r)
	})

	// API
	mux.HandleFunc("/api/sensors", handleSensors)
	mux.HandleFunc("/api/config", handleConfig)
	mux.HandleFunc("/api/discover", handleDiscover)
	mux.HandleFunc("/api/ws", handleWS)

	// Start fake data broadcast
	go broadcastLoop()

	addr := "localhost:11100"
	log.Printf("GoPowerMon v2 demo — http://%s", addr)
	if err := http.ListenAndServe(addr, mux); err != nil {
		log.Fatal(err)
	}
}

func handleSensors(w http.ResponseWriter, r *http.Request) {
	configMu.RLock()
	defer configMu.RUnlock()
	writeJSON(w, config.Sensors)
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
		writeJSON(w, config)
	case http.MethodPost:
		var newCfg DashboardConfig
		if err := json.NewDecoder(r.Body).Decode(&newCfg); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		configMu.Lock()
		config = newCfg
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
	wsMu.Lock()
	wsClients[conn] = true
	wsMu.Unlock()

	for {
		if _, _, err := conn.ReadMessage(); err != nil {
			break
		}
	}

	wsMu.Lock()
	delete(wsClients, conn)
	wsMu.Unlock()
	conn.Close()
}

func broadcastLoop() {
	fakePlugin, _ := plugin.Get("fake")
	sensors, _ := fakePlugin.Discover()

	ticker := time.NewTicker(1 * time.Second)
	defer ticker.Stop()

	for range ticker.C {
		readings, err := fakePlugin.Collect(sensors)
		if err != nil {
			continue
		}

		// Build payload
		configMu.RLock()
		totalPowerSensors := config.TotalPowerSensors
		configMu.RUnlock()

		readingsMap := make(map[string]float64, len(readings))
		var totalPower float64
		for _, r := range readings {
			readingsMap[r.SensorID] = r.Value
			for _, tps := range totalPowerSensors {
				if r.SensorID == tps {
					totalPower += r.Value
				}
			}
		}

		msg, _ := json.Marshal(map[string]interface{}{
			"ts":          time.Now().Unix(),
			"readings":    readingsMap,
			"total_power": totalPower,
		})

		wsMu.RLock()
		clients := make([]*websocket.Conn, 0, len(wsClients))
		for c := range wsClients {
			clients = append(clients, c)
		}
		wsMu.RUnlock()

		var dead []*websocket.Conn
		for _, c := range clients {
			if err := c.WriteMessage(websocket.TextMessage, msg); err != nil {
				dead = append(dead, c)
			}
		}
		if len(dead) > 0 {
			wsMu.Lock()
			for _, c := range dead {
				delete(wsClients, c)
				c.Close()
			}
			wsMu.Unlock()
		}
	}
}

func loadOrInitConfig() {
	data, err := os.ReadFile("config.json")
	if err == nil {
		if json.Unmarshal(data, &config) == nil && len(config.Sensors) > 0 {
			return
		}
	}

	// Default config with fake sensors + default tiles
	fakePlugin, _ := plugin.Get("fake")
	sensors, _ := fakePlugin.Discover()

	config = DashboardConfig{
		Sensors:           sensors,
		TotalPowerSensors: []string{"system_total_power"},
		Tiles: []Tile{
			{ID: "t1", Title: "System Power", Type: "gauge", Sensors: []string{"system_total_power"}, Position: TilePos{Row: 0, Col: 0, Width: 2, Height: 1}},
			{ID: "t2", Title: "CPU", Type: "stat-card", Sensors: []string{"cpu_package_power", "cpu_package_temp", "cpu_load"}, Position: TilePos{Row: 0, Col: 2, Width: 1, Height: 1}},
			{ID: "t3", Title: "GPU", Type: "stat-card", Sensors: []string{"gpu_temp", "gpu_utilization"}, Position: TilePos{Row: 0, Col: 3, Width: 1, Height: 1}},
			{ID: "t4", Title: "Temperatures", Type: "multi-line", Sensors: []string{"cpu_package_temp", "gpu_temp", "ssd_temp"}, Position: TilePos{Row: 1, Col: 0, Width: 2, Height: 1}},
			{ID: "t5", Title: "Power History", Type: "history", Sensors: []string{"system_total_power", "cpu_package_power"}, Position: TilePos{Row: 1, Col: 2, Width: 2, Height: 1}},
			{ID: "t6", Title: "Energy Cost", Type: "cost-summary", Sensors: []string{"system_total_power"}, Position: TilePos{Row: 2, Col: 0, Width: 4, Height: 1}},
		},
	}
	saveConfig()
}

func saveConfig() {
	data, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		log.Printf("Failed to marshal config: %v", err)
		return
	}
	if err := os.WriteFile("config.json", data, 0o644); err != nil {
		log.Printf("Failed to save config: %v", err)
	}
}

func writeJSON(w http.ResponseWriter, data interface{}) {
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(data); err != nil {
		log.Printf("JSON encode error: %v", err)
	}
}

// Suppress unused import warning
var _ = fmt.Sprintf
