package main

import (
	"database/sql"
	"fmt"
	"log"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

// TimeValue is a single data point for charts/history.
type TimeValue struct {
	Ts    int64   `json:"ts"`
	Value float64 `json:"value"`
}

// DailySummary holds aggregated power stats for a single day.
type DailySummary struct {
	TotalWh float64
	AvgW    float64
	PeakW   float64
	MinW    float64
	Samples int
}

// SensorRow is a sensor record from the database.
type SensorRow struct {
	ID     int64  `json:"id"`
	Device string `json:"device"`
	Name   string `json:"name"`
	Type   string `json:"type"`
	Unit   string `json:"unit"`
	Label  string `json:"label"`
}

// DB wraps the SQLite database handle.
type DB struct {
	conn *sql.DB
}

const schema = `
PRAGMA journal_mode=WAL;
PRAGMA busy_timeout=5000;
PRAGMA synchronous=NORMAL;

CREATE TABLE IF NOT EXISTS sensors (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    device TEXT NOT NULL,
    name TEXT NOT NULL,
    type TEXT NOT NULL,
    unit TEXT NOT NULL,
    label TEXT NOT NULL UNIQUE
);

CREATE TABLE IF NOT EXISTS readings (
    ts INTEGER NOT NULL,
    sensor_id INTEGER NOT NULL,
    value REAL NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_readings_sensor_ts ON readings(sensor_id, ts);

CREATE TABLE IF NOT EXISTS readings_1m (
    ts INTEGER NOT NULL,
    sensor_id INTEGER NOT NULL,
    avg_val REAL, min_val REAL, max_val REAL,
    PRIMARY KEY (ts, sensor_id)
);

CREATE TABLE IF NOT EXISTS readings_1h (
    ts INTEGER NOT NULL,
    sensor_id INTEGER NOT NULL,
    avg_val REAL, min_val REAL, max_val REAL,
    PRIMARY KEY (ts, sensor_id)
);

CREATE TABLE IF NOT EXISTS settings (
    key TEXT PRIMARY KEY,
    value TEXT NOT NULL
);
`

// NewDB opens or creates the SQLite database and runs schema migrations.
func NewDB(path string) (*DB, error) {
	conn, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("open db: %w", err)
	}

	conn.SetMaxOpenConns(1)

	// Run schema statements one at a time (PRAGMA + DDL)
	for _, stmt := range splitStatements(schema) {
		stmt = strings.TrimSpace(stmt)
		if stmt == "" {
			continue
		}
		if _, err := conn.Exec(stmt); err != nil {
			return nil, fmt.Errorf("migrate (%s): %w", truncate(stmt, 60), err)
		}
	}

	return &DB{conn: conn}, nil
}

// splitStatements splits a multi-statement SQL string on semicolons,
// respecting that some statements may contain semicolons in strings (unlikely here).
func splitStatements(s string) []string {
	var stmts []string
	for _, part := range strings.Split(s, ";") {
		part = strings.TrimSpace(part)
		if part != "" {
			stmts = append(stmts, part)
		}
	}
	return stmts
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}

// Close closes the database connection.
func (d *DB) Close() error {
	return d.conn.Close()
}

// UpsertSensor inserts a sensor if it doesn't exist, then returns its ID.
func (d *DB) UpsertSensor(device, name, sType, unit, label string) (int64, error) {
	_, err := d.conn.Exec(
		`INSERT OR IGNORE INTO sensors (device, name, type, unit, label) VALUES (?, ?, ?, ?, ?)`,
		device, name, sType, unit, label,
	)
	if err != nil {
		return 0, fmt.Errorf("upsert sensor: %w", err)
	}

	var id int64
	err = d.conn.QueryRow(`SELECT id FROM sensors WHERE label = ?`, label).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("select sensor id: %w", err)
	}
	return id, nil
}

// FlushReadings bulk-inserts buffered readings into the raw readings table
// in a single transaction. This is the ONLY write path for readings data.
func (d *DB) FlushReadings(readings []BufferedReading) error {
	if len(readings) == 0 {
		return nil
	}

	tx, err := d.conn.Begin()
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback()

	stmt, err := tx.Prepare(`INSERT INTO readings (ts, sensor_id, value) VALUES (?, ?, ?)`)
	if err != nil {
		return fmt.Errorf("prepare insert: %w", err)
	}
	defer stmt.Close()

	count := 0
	for _, r := range readings {
		for sensorID, value := range r.Values {
			if _, err := stmt.Exec(r.Ts, sensorID, value); err != nil {
				return fmt.Errorf("insert reading: %w", err)
			}
			count++
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit tx: %w", err)
	}

	log.Printf("[powermon] Flushed %d readings to SQLite (%d samples, %d sensor-values)",
		len(readings), len(readings), count)
	return nil
}

// QueryHistory returns time-series data for a sensor over a time range.
// Automatically selects the appropriate table based on range width:
//   - <= 24h: raw readings
//   - <= 7d:  readings_1m (minute aggregates)
//   - > 7d:   readings_1h (hour aggregates)
func (d *DB) QueryHistory(sensorID int64, from, to int64) ([]TimeValue, error) {
	rangeSec := to - from

	var query string
	switch {
	case rangeSec <= 24*3600:
		query = `SELECT ts, value FROM readings WHERE sensor_id = ? AND ts >= ? AND ts <= ? ORDER BY ts`
	case rangeSec <= 7*24*3600:
		query = `SELECT ts, avg_val FROM readings_1m WHERE sensor_id = ? AND ts >= ? AND ts <= ? ORDER BY ts`
	default:
		query = `SELECT ts, avg_val FROM readings_1h WHERE sensor_id = ? AND ts >= ? AND ts <= ? ORDER BY ts`
	}

	rows, err := d.conn.Query(query, sensorID, from, to)
	if err != nil {
		return nil, fmt.Errorf("query history: %w", err)
	}
	defer rows.Close()

	var result []TimeValue
	for rows.Next() {
		var tv TimeValue
		if err := rows.Scan(&tv.Ts, &tv.Value); err != nil {
			return nil, fmt.Errorf("scan history row: %w", err)
		}
		result = append(result, tv)
	}
	return result, rows.Err()
}

// QueryTotalPowerHistory returns summed power for multiple sensors grouped by timestamp.
func (d *DB) QueryTotalPowerHistory(powerSensorIDs []int64, from, to int64) ([]TimeValue, error) {
	if len(powerSensorIDs) == 0 {
		return nil, nil
	}

	rangeSec := to - from
	placeholders := makePlaceholders(len(powerSensorIDs))
	args := make([]interface{}, 0, len(powerSensorIDs)+2)
	for _, id := range powerSensorIDs {
		args = append(args, id)
	}
	args = append(args, from, to)

	var query string
	switch {
	case rangeSec <= 24*3600:
		query = fmt.Sprintf(
			`SELECT ts, SUM(value) FROM readings WHERE sensor_id IN (%s) AND ts >= ? AND ts <= ? GROUP BY ts ORDER BY ts`,
			placeholders)
	case rangeSec <= 7*24*3600:
		query = fmt.Sprintf(
			`SELECT ts, SUM(avg_val) FROM readings_1m WHERE sensor_id IN (%s) AND ts >= ? AND ts <= ? GROUP BY ts ORDER BY ts`,
			placeholders)
	default:
		query = fmt.Sprintf(
			`SELECT ts, SUM(avg_val) FROM readings_1h WHERE sensor_id IN (%s) AND ts >= ? AND ts <= ? GROUP BY ts ORDER BY ts`,
			placeholders)
	}

	rows, err := d.conn.Query(query, args...)
	if err != nil {
		return nil, fmt.Errorf("query total power history: %w", err)
	}
	defer rows.Close()

	var result []TimeValue
	for rows.Next() {
		var tv TimeValue
		if err := rows.Scan(&tv.Ts, &tv.Value); err != nil {
			return nil, fmt.Errorf("scan total power row: %w", err)
		}
		result = append(result, tv)
	}
	return result, rows.Err()
}

// QueryDailySummary computes power summary stats for a single date (YYYY-MM-DD).
func (d *DB) QueryDailySummary(powerSensorIDs []int64, date string) (*DailySummary, error) {
	if len(powerSensorIDs) == 0 {
		return &DailySummary{}, nil
	}

	t, err := time.Parse("2006-01-02", date)
	if err != nil {
		return nil, fmt.Errorf("parse date: %w", err)
	}
	from := t.Unix()
	to := t.Add(24 * time.Hour).Unix()

	placeholders := makePlaceholders(len(powerSensorIDs))
	args := make([]interface{}, 0, len(powerSensorIDs)+2)
	for _, id := range powerSensorIDs {
		args = append(args, id)
	}
	args = append(args, from, to)

	// Get total power per timestamp, then aggregate
	query := fmt.Sprintf(
		`SELECT ts, SUM(value) as total FROM readings WHERE sensor_id IN (%s) AND ts >= ? AND ts < ? GROUP BY ts ORDER BY ts`,
		placeholders)

	rows, err := d.conn.Query(query, args...)
	if err != nil {
		return nil, fmt.Errorf("query daily summary: %w", err)
	}
	defer rows.Close()

	var sumW, peakW, minW float64
	var samples int
	first := true

	for rows.Next() {
		var ts int64
		var total float64
		if err := rows.Scan(&ts, &total); err != nil {
			return nil, fmt.Errorf("scan daily row: %w", err)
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
	if err := rows.Err(); err != nil {
		return nil, err
	}

	var avgW, totalWh float64
	if samples > 0 {
		avgW = sumW / float64(samples)
		// Each sample represents 1 second at that wattage
		totalWh = sumW / 3600.0
	}

	return &DailySummary{
		TotalWh: totalWh,
		AvgW:    avgW,
		PeakW:   peakW,
		MinW:    minW,
		Samples: samples,
	}, nil
}

// Compact aggregates raw readings into minute and hour tables, then deletes
// the compacted source data. Run inside a single transaction.
//
//   - Raw readings older than rawHours → aggregate into readings_1m, then delete
//   - 1m readings older than minuteDays → aggregate into readings_1h, then delete
func (d *DB) Compact(rawHours, minuteDays int) error {
	now := time.Now().Unix()

	// --- Raw → 1m ---
	rawCutoff := now - int64(rawHours)*3600
	if err := d.aggregateToMinute(rawCutoff); err != nil {
		return fmt.Errorf("aggregate raw->1m: %w", err)
	}

	// --- 1m → 1h ---
	minCutoff := now - int64(minuteDays)*24*3600
	if err := d.aggregateToHour(minCutoff); err != nil {
		return fmt.Errorf("aggregate 1m->1h: %w", err)
	}

	return nil
}

func (d *DB) aggregateToMinute(beforeTs int64) error {
	tx, err := d.conn.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	// Insert aggregated data: group by sensor_id and minute-aligned timestamp
	_, err = tx.Exec(`
		INSERT OR REPLACE INTO readings_1m (ts, sensor_id, avg_val, min_val, max_val)
		SELECT (ts / 60) * 60, sensor_id, AVG(value), MIN(value), MAX(value)
		FROM readings
		WHERE ts < ?
		GROUP BY sensor_id, (ts / 60) * 60
	`, beforeTs)
	if err != nil {
		return fmt.Errorf("insert 1m aggregates: %w", err)
	}

	// Delete compacted raw data
	res, err := tx.Exec(`DELETE FROM readings WHERE ts < ?`, beforeTs)
	if err != nil {
		return fmt.Errorf("delete raw: %w", err)
	}

	deleted, _ := res.RowsAffected()
	if deleted > 0 {
		log.Printf("[powermon] Compacted %d raw readings into 1m aggregates", deleted)
	}

	return tx.Commit()
}

func (d *DB) aggregateToHour(beforeTs int64) error {
	tx, err := d.conn.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	_, err = tx.Exec(`
		INSERT OR REPLACE INTO readings_1h (ts, sensor_id, avg_val, min_val, max_val)
		SELECT (ts / 3600) * 3600, sensor_id, AVG(avg_val), MIN(min_val), MAX(max_val)
		FROM readings_1m
		WHERE ts < ?
		GROUP BY sensor_id, (ts / 3600) * 3600
	`, beforeTs)
	if err != nil {
		return fmt.Errorf("insert 1h aggregates: %w", err)
	}

	res, err := tx.Exec(`DELETE FROM readings_1m WHERE ts < ?`, beforeTs)
	if err != nil {
		return fmt.Errorf("delete 1m: %w", err)
	}

	deleted, _ := res.RowsAffected()
	if deleted > 0 {
		log.Printf("[powermon] Compacted %d minute-aggregates into 1h aggregates", deleted)
	}

	return tx.Commit()
}

// GetAllSensors returns all registered sensors.
func (d *DB) GetAllSensors() ([]SensorRow, error) {
	rows, err := d.conn.Query(`SELECT id, device, name, type, unit, label FROM sensors ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var sensors []SensorRow
	for rows.Next() {
		var s SensorRow
		if err := rows.Scan(&s.ID, &s.Device, &s.Name, &s.Type, &s.Unit, &s.Label); err != nil {
			return nil, err
		}
		sensors = append(sensors, s)
	}
	return sensors, rows.Err()
}

// GetSetting retrieves a setting value by key.
func (d *DB) GetSetting(key string) (string, error) {
	var val string
	err := d.conn.QueryRow(`SELECT value FROM settings WHERE key = ?`, key).Scan(&val)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return val, err
}

// SetSetting stores a setting key-value pair.
func (d *DB) SetSetting(key, value string) error {
	_, err := d.conn.Exec(
		`INSERT INTO settings (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`,
		key, value,
	)
	return err
}

func makePlaceholders(n int) string {
	if n <= 0 {
		return ""
	}
	return strings.Repeat("?,", n-1) + "?"
}
