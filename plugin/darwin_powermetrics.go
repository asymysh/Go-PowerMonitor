//go:build darwin

package plugin

import (
	"fmt"
	"math"
	"os/exec"
	"regexp"
	"runtime"
	"strconv"
	"strings"
)

// DarwinPowermetricsPlugin reads CPU/GPU power on Apple Silicon via powermetrics.
type DarwinPowermetricsPlugin struct{}

func init() {
	Register("darwin-powermetrics", &DarwinPowermetricsPlugin{})
}

func (p *DarwinPowermetricsPlugin) Name() string { return "macOS Apple Silicon (powermetrics)" }

func (p *DarwinPowermetricsPlugin) Available() bool {
	if runtime.GOARCH != "arm64" {
		return false
	}
	_, err := exec.LookPath("powermetrics")
	return err == nil
}

func (p *DarwinPowermetricsPlugin) Discover() ([]Sensor, error) {
	if !p.Available() {
		return nil, fmt.Errorf("not Apple Silicon or powermetrics not found")
	}

	return []Sensor{
		{ID: "apple_cpu_power", Device: "Apple Silicon", Name: "CPU Power", Type: "power", Unit: "W"},
		{ID: "apple_gpu_power", Device: "Apple Silicon", Name: "GPU Power", Type: "power", Unit: "W"},
		{ID: "apple_ane_power", Device: "Apple Silicon", Name: "ANE Power", Type: "power", Unit: "W"},
		{ID: "apple_package_power", Device: "Apple Silicon", Name: "Package Power", Type: "power", Unit: "W"},
	}, nil
}

var (
	rePmetricsCPU  = regexp.MustCompile(`CPU Power:\s+([\d.]+)\s+mW`)
	rePmetricsGPU  = regexp.MustCompile(`GPU Power:\s+([\d.]+)\s+mW`)
	rePmetricsANE  = regexp.MustCompile(`ANE Power:\s+([\d.]+)\s+mW`)
	rePmetricsPkg  = regexp.MustCompile(`Combined Power \(CPU \+ GPU \+ ANE\):\s+([\d.]+)\s+mW`)
)

func (p *DarwinPowermetricsPlugin) Collect(sensors []Sensor) ([]Reading, error) {
	out, err := exec.Command("powermetrics",
		"--samplers", "cpu_power",
		"-i", "1000",
		"-n", "1",
		"--show-all",
	).Output()
	if err != nil {
		return nil, fmt.Errorf("powermetrics: %w", err)
	}

	s := string(out)
	values := map[string]float64{}

	if m := rePmetricsCPU.FindStringSubmatch(s); m != nil {
		v, _ := strconv.ParseFloat(m[1], 64)
		values["apple_cpu_power"] = v / 1000.0
	}
	if m := rePmetricsGPU.FindStringSubmatch(s); m != nil {
		v, _ := strconv.ParseFloat(m[1], 64)
		values["apple_gpu_power"] = v / 1000.0
	}
	if m := rePmetricsANE.FindStringSubmatch(s); m != nil {
		v, _ := strconv.ParseFloat(m[1], 64)
		values["apple_ane_power"] = v / 1000.0
	}
	if m := rePmetricsPkg.FindStringSubmatch(s); m != nil {
		v, _ := strconv.ParseFloat(m[1], 64)
		values["apple_package_power"] = v / 1000.0
	}

	// Fallback: sum CPU+GPU+ANE if package not found
	if _, ok := values["apple_package_power"]; !ok {
		values["apple_package_power"] = values["apple_cpu_power"] + values["apple_gpu_power"] + values["apple_ane_power"]
	}

	readings := make([]Reading, 0, len(sensors))
	for _, sensor := range sensors {
		if val, ok := values[sensor.ID]; ok {
			readings = append(readings, Reading{
				SensorID: sensor.ID,
				Value:    math.Round(val*100) / 100,
			})
		}
	}
	return readings, nil
}

func (p *DarwinPowermetricsPlugin) Close() {}

// Suppress unused import
var _ = strings.Contains
