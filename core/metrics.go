package core

import (
	"fmt"
	"strings"
	"sync"
)

// MetricsExporter serves Prometheus exposition format from the latest readings.
type MetricsExporter struct {
	mu       sync.RWMutex
	readings map[string]float64
	sensors  map[string]sensorMeta
}

type sensorMeta struct {
	Device string
	Name   string
	Type   string
	Unit   string
}

// NewMetricsExporter creates a new exporter.
func NewMetricsExporter() *MetricsExporter {
	return &MetricsExporter{
		readings: make(map[string]float64),
		sensors:  make(map[string]sensorMeta),
	}
}

// RegisterSensor adds sensor metadata for proper HELP/TYPE annotations.
func (m *MetricsExporter) RegisterSensor(id, device, name, sType, unit string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sensors[id] = sensorMeta{Device: device, Name: name, Type: sType, Unit: unit}
}

// Update stores the latest readings for export.
func (m *MetricsExporter) Update(readings map[string]float64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for k, v := range readings {
		m.readings[k] = v
	}
}

// Export returns the metrics in Prometheus exposition format.
func (m *MetricsExporter) Export() string {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var b strings.Builder

	for id, val := range m.readings {
		meta, hasMeta := m.sensors[id]
		metricName := "gopowermon_" + sanitizeMetricName(id)

		if hasMeta {
			promType := promTypeFor(meta.Type)
			b.WriteString(fmt.Sprintf("# HELP %s %s (%s)\n", metricName, meta.Name, meta.Unit))
			b.WriteString(fmt.Sprintf("# TYPE %s %s\n", metricName, promType))
			b.WriteString(fmt.Sprintf("%s{device=%q,sensor=%q} %g\n",
				metricName, meta.Device, meta.Name, val))
		} else {
			b.WriteString(fmt.Sprintf("%s %g\n", metricName, val))
		}
	}

	return b.String()
}

func promTypeFor(sensorType string) string {
	switch sensorType {
	case "power", "temperature", "load", "fan":
		return "gauge"
	default:
		return "gauge"
	}
}

func sanitizeMetricName(s string) string {
	var b strings.Builder
	for _, c := range s {
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' {
			b.WriteRune(c)
		} else if c >= 'A' && c <= 'Z' {
			b.WriteRune(c + ('a' - 'A'))
		} else {
			b.WriteRune('_')
		}
	}
	return b.String()
}
