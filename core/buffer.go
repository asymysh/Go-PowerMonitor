package core

import (
	"sync"
	"time"
)

// BufferedReading holds a single timestamped set of sensor readings.
type BufferedReading struct {
	Ts     int64              // unix timestamp
	Values map[int64]float64  // sensor DbID -> value
}

// ReadingBuffer is a goroutine-safe, time-bounded ring buffer for sensor readings.
// All recent readings are held in RAM; SQLite is only flushed periodically.
type ReadingBuffer struct {
	mu       sync.RWMutex
	readings []BufferedReading
	maxAge   time.Duration
}

// NewReadingBuffer creates a new buffer that retains readings for up to maxAge.
func NewReadingBuffer(maxAge time.Duration) *ReadingBuffer {
	return &ReadingBuffer{
		readings: make([]BufferedReading, 0, 8192),
		maxAge:   maxAge,
	}
}

// Add appends a reading and prunes entries older than maxAge.
func (b *ReadingBuffer) Add(ts int64, values map[int64]float64) {
	b.mu.Lock()
	defer b.mu.Unlock()

	b.readings = append(b.readings, BufferedReading{Ts: ts, Values: values})
	b.prune()
}

// prune removes entries older than maxAge from the front. Must be called with lock held.
func (b *ReadingBuffer) prune() {
	cutoff := time.Now().Add(-b.maxAge).Unix()
	i := 0
	for i < len(b.readings) && b.readings[i].Ts < cutoff {
		i++
	}
	if i > 0 {
		// Slide remaining entries to front to avoid unbounded growth
		n := copy(b.readings, b.readings[i:])
		// Clear references for GC
		for j := n; j < len(b.readings); j++ {
			b.readings[j] = BufferedReading{}
		}
		b.readings = b.readings[:n]
	}
}

// Latest returns the most recent reading. Returns false if buffer is empty.
func (b *ReadingBuffer) Latest() (BufferedReading, bool) {
	b.mu.RLock()
	defer b.mu.RUnlock()

	if len(b.readings) == 0 {
		return BufferedReading{}, false
	}
	return b.readings[len(b.readings)-1], true
}

// Range returns all readings with timestamps in [from, to] inclusive.
func (b *ReadingBuffer) Range(from, to int64) []BufferedReading {
	b.mu.RLock()
	defer b.mu.RUnlock()

	var result []BufferedReading
	for _, r := range b.readings {
		if r.Ts >= from && r.Ts <= to {
			result = append(result, r)
		}
	}
	return result
}

// Drain removes and returns readings with timestamps strictly before the given
// timestamp. This is used by the hourly flush to move data to SQLite.
// It keeps readings at or after `before` in the buffer so live queries still work.
func (b *ReadingBuffer) Drain(before int64) []BufferedReading {
	b.mu.Lock()
	defer b.mu.Unlock()

	splitIdx := 0
	for splitIdx < len(b.readings) && b.readings[splitIdx].Ts < before {
		splitIdx++
	}

	if splitIdx == 0 {
		return nil
	}

	drained := make([]BufferedReading, splitIdx)
	copy(drained, b.readings[:splitIdx])

	// Slide remaining
	n := copy(b.readings, b.readings[splitIdx:])
	for j := n; j < len(b.readings); j++ {
		b.readings[j] = BufferedReading{}
	}
	b.readings = b.readings[:n]

	return drained
}

// SparklineData returns the last `count` values for a specific sensor.
// Used for rendering mini sparkline charts in the dashboard.
func (b *ReadingBuffer) SparklineData(sensorID int64, count int) []float64 {
	b.mu.RLock()
	defer b.mu.RUnlock()

	result := make([]float64, 0, count)

	// Walk backwards from end, collect up to `count` values
	start := len(b.readings) - count
	if start < 0 {
		start = 0
	}

	for i := start; i < len(b.readings); i++ {
		if v, ok := b.readings[i].Values[sensorID]; ok {
			result = append(result, v)
		}
	}
	return result
}

// TotalPower returns the sum of current power readings for the given sensor IDs
// from the most recent buffer entry.
func (b *ReadingBuffer) TotalPower(powerSensorIDs []int64) float64 {
	b.mu.RLock()
	defer b.mu.RUnlock()

	if len(b.readings) == 0 {
		return 0
	}

	latest := b.readings[len(b.readings)-1]
	var total float64
	for _, id := range powerSensorIDs {
		if v, ok := latest.Values[id]; ok {
			total += v
		}
	}
	return total
}
