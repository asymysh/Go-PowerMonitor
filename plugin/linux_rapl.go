//go:build linux

package plugin

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// LinuxRAPLPlugin reads CPU package power from Intel/AMD RAPL via powercap.
type LinuxRAPLPlugin struct {
	mu          sync.Mutex
	lastEnergy  map[string]uint64
	lastTime    map[string]time.Time
	lastPower   map[string]float64
}

func init() {
	Register("linux-rapl", &LinuxRAPLPlugin{
		lastEnergy: make(map[string]uint64),
		lastTime:   make(map[string]time.Time),
		lastPower:  make(map[string]float64),
	})
}

func (p *LinuxRAPLPlugin) Name() string { return "Linux RAPL (CPU Power)" }

func (p *LinuxRAPLPlugin) Available() bool {
	entries, err := filepath.Glob("/sys/class/powercap/intel-rapl:*")
	if err == nil && len(entries) > 0 {
		return true
	}
	entries, err = filepath.Glob("/sys/class/powercap/amd-rapl:*")
	return err == nil && len(entries) > 0
}

func (p *LinuxRAPLPlugin) Discover() ([]Sensor, error) {
	var sensors []Sensor

	patterns := []string{"/sys/class/powercap/intel-rapl:*", "/sys/class/powercap/amd-rapl:*"}
	for _, pattern := range patterns {
		matches, err := filepath.Glob(pattern)
		if err != nil {
			continue
		}
		for _, path := range matches {
			energyFile := filepath.Join(path, "energy_uj")
			if !raplFileExists(energyFile) {
				continue
			}

			name := raplReadFile(filepath.Join(path, "name"))
			if name == "" {
				name = filepath.Base(path)
			}

			id := fmt.Sprintf("rapl_%s", strings.ReplaceAll(filepath.Base(path), ":", "_"))
			device := "CPU"
			if strings.Contains(name, "dram") {
				device = "DRAM"
			} else if strings.Contains(name, "uncore") {
				device = "Uncore"
			}

			sensors = append(sensors, Sensor{
				ID:     id,
				Device: device,
				Name:   fmt.Sprintf("%s Power", strings.Title(name)),
				Type:   "power",
				Unit:   "W",
			})
		}
	}
	return sensors, nil
}

func (p *LinuxRAPLPlugin) Collect(sensors []Sensor) ([]Reading, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	readings := make([]Reading, 0, len(sensors))
	now := time.Now()

	for _, s := range sensors {
		path := raplIDToPath(s.ID)
		if path == "" {
			continue
		}

		energyFile := filepath.Join(path, "energy_uj")
		raw := raplReadFile(energyFile)
		if raw == "" {
			continue
		}
		energy, err := strconv.ParseUint(raw, 10, 64)
		if err != nil {
			continue
		}

		prevEnergy, hasPrev := p.lastEnergy[s.ID]
		prevTime, hasTime := p.lastTime[s.ID]

		p.lastEnergy[s.ID] = energy
		p.lastTime[s.ID] = now

		if hasPrev && hasTime {
			dt := now.Sub(prevTime).Seconds()
			if dt > 0 {
				var dE uint64
				if energy >= prevEnergy {
					dE = energy - prevEnergy
				} else {
					maxRange := raplReadFile(filepath.Join(path, "max_energy_range_uj"))
					maxVal, _ := strconv.ParseUint(maxRange, 10, 64)
					if maxVal > 0 {
						dE = (maxVal - prevEnergy) + energy
					}
				}
				watts := float64(dE) / (dt * 1000000.0)
				p.lastPower[s.ID] = math.Round(watts*100) / 100
			}
		}

		if power, ok := p.lastPower[s.ID]; ok && power > 0 {
			readings = append(readings, Reading{SensorID: s.ID, Value: power})
		}
	}
	return readings, nil
}

func (p *LinuxRAPLPlugin) Close() {}

func raplIDToPath(id string) string {
	base := strings.TrimPrefix(id, "rapl_")
	base = strings.ReplaceAll(base, "_", ":")

	candidates := []string{
		filepath.Join("/sys/class/powercap", base),
		filepath.Join("/sys/class/powercap", "intel-"+base),
		filepath.Join("/sys/class/powercap", "amd-"+base),
	}

	for _, path := range candidates {
		if raplFileExists(filepath.Join(path, "energy_uj")) {
			return path
		}
	}

	patterns := []string{"/sys/class/powercap/intel-rapl:*", "/sys/class/powercap/amd-rapl:*"}
	for _, pattern := range patterns {
		matches, _ := filepath.Glob(pattern)
		for _, m := range matches {
			testID := fmt.Sprintf("rapl_%s", strings.ReplaceAll(filepath.Base(m), ":", "_"))
			if testID == id {
				return m
			}
		}
	}
	return ""
}

func raplFileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func raplReadFile(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}
