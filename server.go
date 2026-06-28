package main

import (
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"log"
	"math"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

//go:embed web/*
var webFS embed.FS

var wsUpgrader = websocket.Upgrader{
	CheckOrigin: func(r *http.Request) bool { return true },
}

// Server handles HTTP/WebSocket requests and serves the dashboard.
type Server struct {
	db        *DB
	buffer    *ReadingBuffer
	sensorMu  sync.RWMutex
	sensors   []DiscoveredSensor
	config    *Config
	wsMu      sync.RWMutex
	wsClients map[*websocket.Conn]bool
}

// UpdateSensors replaces the sensor list (after LHM restart + re-discovery).
func (s *Server) UpdateSensors(sensors []DiscoveredSensor) {
	s.sensorMu.Lock()
	s.sensors = sensors
	s.sensorMu.Unlock()
}

// NewServer creates a new Server instance.
func NewServer(db *DB, buffer *ReadingBuffer, sensors []DiscoveredSensor, config *Config) *Server {
	return &Server{
		db:        db,
		buffer:    buffer,
		sensors:   sensors,
		config:    config,
		wsClients: make(map[*websocket.Conn]bool),
	}
}

// RegisterRoutes sets up all HTTP routes on the given mux.
func (s *Server) RegisterRoutes(mux *http.ServeMux) {
	// Static files
	webSub, _ := fs.Sub(webFS, "web")
	fileServer := http.FileServer(http.FS(webSub))

	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			http.Redirect(w, r, "/web/index.html", http.StatusFound)
			return
		}
		http.NotFound(w, r)
	})
	mux.Handle("/web/", http.StripPrefix("/web/", fileServer))

	// API routes
	mux.HandleFunc("/api/sensors", s.handleSensors)
	mux.HandleFunc("/api/current", s.handleCurrent)
	mux.HandleFunc("/api/history", s.handleHistory)
	mux.HandleFunc("/api/history/total-power", s.handleTotalPowerHistory)
	mux.HandleFunc("/api/summary", s.handleSummary)
	mux.HandleFunc("/api/settings", s.handleSettings)
	mux.HandleFunc("/api/ws", s.handleWS)
}

// ---------- API Handlers ----------

func (s *Server) handleSensors(w http.ResponseWriter, r *http.Request) {
	sensors, err := s.db.GetAllSensors()
	if err != nil {
		httpError(w, "failed to get sensors", err, http.StatusInternalServerError)
		return
	}
	writeJSON(w, sensors)
}

func (s *Server) handleCurrent(w http.ResponseWriter, r *http.Request) {
	latest, ok := s.buffer.Latest()
	if !ok {
		writeJSON(w, map[string]interface{}{
			"ts":          0,
			"readings":    map[string]float64{},
			"total_power": 0.0,
		})
		return
	}

	readings := make(map[string]float64)
	var totalPower float64

	for _, sensor := range s.sensors {
		if v, exists := latest.Values[sensor.DbID]; exists {
			readings[sensor.Label] = round2(v)
			if sensor.Type == "Power" {
				totalPower += v
			}
		}
	}

	writeJSON(w, map[string]interface{}{
		"ts":          latest.Ts,
		"readings":    readings,
		"total_power": round2(totalPower),
	})
}

func (s *Server) handleHistory(w http.ResponseWriter, r *http.Request) {
	sensorIDStr := r.URL.Query().Get("sensor_id")
	rangeStr := r.URL.Query().Get("range")

	sensorID, err := strconv.ParseInt(sensorIDStr, 10, 64)
	if err != nil {
		httpError(w, "invalid sensor_id", err, http.StatusBadRequest)
		return
	}

	from, to, err := parseRange(rangeStr)
	if err != nil {
		httpError(w, "invalid range", err, http.StatusBadRequest)
		return
	}

	var data []TimeValue

	switch rangeStr {
	case "1h", "6h":
		// Serve entirely from RAM buffer
		bufData := s.buffer.Range(from, to)
		data = bufferToTimeSeries(bufData, sensorID)

	case "24h":
		// Merge buffer + DB raw
		dbData, err := s.db.QueryHistory(sensorID, from, to)
		if err != nil {
			httpError(w, "db query failed", err, http.StatusInternalServerError)
			return
		}
		bufData := s.buffer.Range(from, to)
		bufTV := bufferToTimeSeries(bufData, sensorID)
		data = mergeTimeSeries(dbData, bufTV)

	case "7d":
		// DB readings_1m
		data, err = s.db.QueryHistory(sensorID, from, to)
		if err != nil {
			httpError(w, "db query failed", err, http.StatusInternalServerError)
			return
		}

	case "30d":
		// DB readings_1h
		data, err = s.db.QueryHistory(sensorID, from, to)
		if err != nil {
			httpError(w, "db query failed", err, http.StatusInternalServerError)
			return
		}

	default:
		httpError(w, "unsupported range", fmt.Errorf("range=%s", rangeStr), http.StatusBadRequest)
		return
	}

	writeJSON(w, data)
}

func (s *Server) handleTotalPowerHistory(w http.ResponseWriter, r *http.Request) {
	rangeStr := r.URL.Query().Get("range")
	from, to, err := parseRange(rangeStr)
	if err != nil {
		httpError(w, "invalid range", err, http.StatusBadRequest)
		return
	}

	powerIDs := s.powerSensorIDs()

	var data []TimeValue

	switch rangeStr {
	case "1h", "6h":
		bufData := s.buffer.Range(from, to)
		data = bufferToTotalPower(bufData, powerIDs)

	case "24h":
		dbData, err := s.db.QueryTotalPowerHistory(powerIDs, from, to)
		if err != nil {
			httpError(w, "db query failed", err, http.StatusInternalServerError)
			return
		}
		bufData := s.buffer.Range(from, to)
		bufTV := bufferToTotalPower(bufData, powerIDs)
		data = mergeTimeSeries(dbData, bufTV)

	case "7d", "30d":
		data, err = s.db.QueryTotalPowerHistory(powerIDs, from, to)
		if err != nil {
			httpError(w, "db query failed", err, http.StatusInternalServerError)
			return
		}

	default:
		httpError(w, "unsupported range", fmt.Errorf("range=%s", rangeStr), http.StatusBadRequest)
		return
	}

	writeJSON(w, data)
}

func (s *Server) handleSummary(w http.ResponseWriter, r *http.Request) {
	period := r.URL.Query().Get("period")
	powerIDs := s.powerSensorIDs()

	rate, currency := s.getElectricityRate()
	now := time.Now()

	type dayEntry struct {
		Date  string  `json:"date"`
		Wh    float64 `json:"wh"`
		AvgW  float64 `json:"avg_w"`
		PeakW float64 `json:"peak_w"`
	}

	var days []dayEntry
	var totalWh, avgW, peakW float64
	var totalSamples int

	switch period {
	case "today":
		// Combine RAM buffer + DB for today
		todayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
		fromTs := todayStart.Unix()
		toTs := now.Unix()

		// From DB
		dbSummary, err := s.db.QueryDailySummary(powerIDs, todayStart.Format("2006-01-02"))
		if err != nil {
			log.Printf("[powermon] DB daily summary error: %v", err)
		}

		// From buffer
		bufData := s.buffer.Range(fromTs, toTs)
		bufSummary := computeBufferPowerSummary(bufData, powerIDs)

		// Merge
		totalSamples = bufSummary.Samples
		totalWh = bufSummary.TotalWh
		peakW = bufSummary.PeakW
		if dbSummary != nil && dbSummary.Samples > 0 {
			totalSamples += dbSummary.Samples
			totalWh += dbSummary.TotalWh
			if dbSummary.PeakW > peakW {
				peakW = dbSummary.PeakW
			}
		}
		if totalSamples > 0 {
			avgW = (totalWh * 3600) / float64(totalSamples) // totalWh = sumW/3600, so sumW = totalWh*3600
		}

		days = append(days, dayEntry{
			Date:  todayStart.Format("2006-01-02"),
			Wh:    round2(totalWh),
			AvgW:  round2(avgW),
			PeakW: round2(peakW),
		})

	case "week":
		for i := 6; i >= 0; i-- {
			day := now.AddDate(0, 0, -i)
			dateStr := day.Format("2006-01-02")
			summary, err := s.db.QueryDailySummary(powerIDs, dateStr)
			if err != nil {
				log.Printf("[powermon] Summary error for %s: %v", dateStr, err)
				continue
			}
			if summary.Samples == 0 && i == 0 {
				// Today: supplement from buffer
				todayStart := time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, day.Location())
				bufData := s.buffer.Range(todayStart.Unix(), now.Unix())
				bufSum := computeBufferPowerSummary(bufData, powerIDs)
				summary.TotalWh += bufSum.TotalWh
				summary.Samples += bufSum.Samples
				if bufSum.PeakW > summary.PeakW {
					summary.PeakW = bufSum.PeakW
				}
				if summary.Samples > 0 {
					summary.AvgW = (summary.TotalWh * 3600) / float64(summary.Samples)
				}
			}
			totalWh += summary.TotalWh
			totalSamples += summary.Samples
			if summary.PeakW > peakW {
				peakW = summary.PeakW
			}
			days = append(days, dayEntry{
				Date:  dateStr,
				Wh:    round2(summary.TotalWh),
				AvgW:  round2(summary.AvgW),
				PeakW: round2(summary.PeakW),
			})
		}
		if totalSamples > 0 {
			avgW = (totalWh * 3600) / float64(totalSamples)
		}

	case "month":
		for i := 29; i >= 0; i-- {
			day := now.AddDate(0, 0, -i)
			dateStr := day.Format("2006-01-02")
			summary, err := s.db.QueryDailySummary(powerIDs, dateStr)
			if err != nil {
				continue
			}
			if i == 0 {
				todayStart := time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, day.Location())
				bufData := s.buffer.Range(todayStart.Unix(), now.Unix())
				bufSum := computeBufferPowerSummary(bufData, powerIDs)
				summary.TotalWh += bufSum.TotalWh
				summary.Samples += bufSum.Samples
				if bufSum.PeakW > summary.PeakW {
					summary.PeakW = bufSum.PeakW
				}
				if summary.Samples > 0 {
					summary.AvgW = (summary.TotalWh * 3600) / float64(summary.Samples)
				}
			}
			totalWh += summary.TotalWh
			totalSamples += summary.Samples
			if summary.PeakW > peakW {
				peakW = summary.PeakW
			}
			days = append(days, dayEntry{
				Date:  dateStr,
				Wh:    round2(summary.TotalWh),
				AvgW:  round2(summary.AvgW),
				PeakW: round2(summary.PeakW),
			})
		}
		if totalSamples > 0 {
			avgW = (totalWh * 3600) / float64(totalSamples)
		}

	default:
		httpError(w, "invalid period", fmt.Errorf("period=%s", period), http.StatusBadRequest)
		return
	}

	cost := (totalWh / 1000.0) * rate

	writeJSON(w, map[string]interface{}{
		"period":   period,
		"total_wh": round2(totalWh),
		"avg_w":    round2(avgW),
		"peak_w":   round2(peakW),
		"cost":     fmt.Sprintf("%s%.2f", currency, cost),
		"days":     days,
	})
}

func (s *Server) handleSettings(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		rate, currency := s.getElectricityRate()
		writeJSON(w, map[string]interface{}{
			"electricity_rate": rate,
			"currency":         currency,
		})

	case http.MethodPost:
		var body struct {
			ElectricityRate float64 `json:"electricity_rate"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			httpError(w, "invalid JSON", err, http.StatusBadRequest)
			return
		}
		if err := s.db.SetSetting("electricity_rate", fmt.Sprintf("%.4f", body.ElectricityRate)); err != nil {
			httpError(w, "save failed", err, http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]string{"status": "ok"})

	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

// ---------- WebSocket ----------

func (s *Server) handleWS(w http.ResponseWriter, r *http.Request) {
	conn, err := wsUpgrader.Upgrade(w, r, nil)
	if err != nil {
		log.Printf("[powermon] WS upgrade error: %v", err)
		return
	}

	s.wsMu.Lock()
	s.wsClients[conn] = true
	s.wsMu.Unlock()

	log.Printf("[powermon] WebSocket client connected (%d total)", len(s.wsClients))

	// Keep reading to detect disconnect
	for {
		if _, _, err := conn.ReadMessage(); err != nil {
			break
		}
	}

	s.wsMu.Lock()
	delete(s.wsClients, conn)
	s.wsMu.Unlock()
	conn.Close()

	log.Printf("[powermon] WebSocket client disconnected (%d remaining)", len(s.wsClients))
}

// Broadcast sends a reading to all connected WebSocket clients.
// Dead clients are removed.
func (s *Server) Broadcast(reading BufferedReading, totalPower float64) {
	s.wsMu.RLock()
	clients := make([]*websocket.Conn, 0, len(s.wsClients))
	for c := range s.wsClients {
		clients = append(clients, c)
	}
	s.wsMu.RUnlock()

	if len(clients) == 0 {
		return
	}

	// Build payload
	readings := make(map[string]float64)
	for _, sensor := range s.sensors {
		if v, ok := reading.Values[sensor.DbID]; ok {
			readings[sensor.Label] = round2(v)
		}
	}

	msg, err := json.Marshal(map[string]interface{}{
		"ts":          reading.Ts,
		"readings":    readings,
		"total_power": round2(totalPower),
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
		s.wsMu.Lock()
		for _, c := range dead {
			delete(s.wsClients, c)
			c.Close()
		}
		s.wsMu.Unlock()
	}
}

// ---------- Helpers ----------

func (s *Server) powerSensorIDs() []int64 {
	var ids []int64
	for _, sensor := range s.sensors {
		if sensor.Type == "Power" {
			ids = append(ids, sensor.DbID)
		}
	}
	return ids
}

func (s *Server) getElectricityRate() (float64, string) {
	rateStr, _ := s.db.GetSetting("electricity_rate")
	rate, err := strconv.ParseFloat(rateStr, 64)
	if err != nil {
		rate = s.config.ElectricityRate
	}

	currency, _ := s.db.GetSetting("currency")
	if currency == "" {
		currency = s.config.Currency
	}

	return rate, currency
}

func parseRange(rangeStr string) (int64, int64, error) {
	now := time.Now().Unix()
	switch rangeStr {
	case "1h":
		return now - 3600, now, nil
	case "6h":
		return now - 6*3600, now, nil
	case "24h":
		return now - 24*3600, now, nil
	case "7d":
		return now - 7*24*3600, now, nil
	case "30d":
		return now - 30*24*3600, now, nil
	default:
		return 0, 0, fmt.Errorf("unsupported range: %s", rangeStr)
	}
}

func bufferToTimeSeries(buf []BufferedReading, sensorID int64) []TimeValue {
	result := make([]TimeValue, 0, len(buf))
	for _, r := range buf {
		if v, ok := r.Values[sensorID]; ok {
			result = append(result, TimeValue{Ts: r.Ts, Value: round2(v)})
		}
	}
	return result
}

func bufferToTotalPower(buf []BufferedReading, powerIDs []int64) []TimeValue {
	result := make([]TimeValue, 0, len(buf))
	for _, r := range buf {
		var total float64
		for _, id := range powerIDs {
			if v, ok := r.Values[id]; ok {
				total += v
			}
		}
		result = append(result, TimeValue{Ts: r.Ts, Value: round2(total)})
	}
	return result
}

// mergeTimeSeries merges two sorted TimeValue slices, preferring the second
// (buffer) for duplicate timestamps.
func mergeTimeSeries(db, buf []TimeValue) []TimeValue {
	// Build set of buffer timestamps
	bufTs := make(map[int64]bool, len(buf))
	for _, tv := range buf {
		bufTs[tv.Ts] = true
	}

	// Take DB entries that don't overlap with buffer
	merged := make([]TimeValue, 0, len(db)+len(buf))
	for _, tv := range db {
		if !bufTs[tv.Ts] {
			merged = append(merged, tv)
		}
	}
	merged = append(merged, buf...)

	// Sort by timestamp
	sortTimeValues(merged)
	return merged
}

func sortTimeValues(tvs []TimeValue) {
	// Simple insertion sort — data is mostly sorted already
	for i := 1; i < len(tvs); i++ {
		key := tvs[i]
		j := i - 1
		for j >= 0 && tvs[j].Ts > key.Ts {
			tvs[j+1] = tvs[j]
			j--
		}
		tvs[j+1] = key
	}
}

func computeBufferPowerSummary(buf []BufferedReading, powerIDs []int64) DailySummary {
	var sumW, peakW, minW float64
	var samples int
	first := true

	for _, r := range buf {
		var total float64
		for _, id := range powerIDs {
			if v, ok := r.Values[id]; ok {
				total += v
			}
		}
		sumW += total
		if total > peakW {
			peakW = total
		}
		if first || total < minW {
			minW = total
			first = false
		}
		samples++
	}

	var avgW, totalWh float64
	if samples > 0 {
		avgW = sumW / float64(samples)
		totalWh = sumW / 3600.0
	}

	return DailySummary{
		TotalWh: totalWh,
		AvgW:    avgW,
		PeakW:   peakW,
		MinW:    minW,
		Samples: samples,
	}
}

func writeJSON(w http.ResponseWriter, data interface{}) {
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(data); err != nil {
		log.Printf("[powermon] JSON encode error: %v", err)
	}
}

func httpError(w http.ResponseWriter, msg string, err error, code int) {
	log.Printf("[powermon] HTTP error: %s: %v", msg, err)
	http.Error(w, fmt.Sprintf("%s: %v", msg, err), code)
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}
