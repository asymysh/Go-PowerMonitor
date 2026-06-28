package plugin

import (
	"math"
	"math/rand"
	"time"
)

// FakePlugin generates realistic mock sensor data for UI development.
type FakePlugin struct {
	startTime time.Time
}

func init() {
	Register("fake", &FakePlugin{startTime: time.Now()})
}

func (f *FakePlugin) Name() string    { return "Fake Data (Demo)" }
func (f *FakePlugin) Available() bool  { return true }
func (f *FakePlugin) Close()           {}

func (f *FakePlugin) Discover() ([]Sensor, error) {
	return []Sensor{
		{ID: "cpu_package_power", Device: "AMD Ryzen 5 3600", Name: "Package Power", Type: "power", Unit: "W"},
		{ID: "cpu_package_temp", Device: "AMD Ryzen 5 3600", Name: "Package Temp", Type: "temperature", Unit: "°C"},
		{ID: "cpu_load", Device: "AMD Ryzen 5 3600", Name: "CPU Load", Type: "load", Unit: "%"},
		{ID: "system_total_power", Device: "System", Name: "Total Power (Wall)", Type: "power", Unit: "W"},
		{ID: "gpu_temp", Device: "AMD Radeon RX 580", Name: "GPU Temp", Type: "temperature", Unit: "°C"},
		{ID: "gpu_utilization", Device: "AMD Radeon RX 580", Name: "GPU Utilization", Type: "load", Unit: "%"},
		{ID: "ssd_temp", Device: "Samsung NVMe 512GB", Name: "SSD Temp", Type: "temperature", Unit: "°C"},
	}, nil
}

func (f *FakePlugin) Collect(sensors []Sensor) ([]Reading, error) {
	elapsed := time.Since(f.startTime).Seconds()
	readings := make([]Reading, 0, len(sensors))

	for _, s := range sensors {
		var val float64
		switch s.ID {
		case "cpu_package_power":
			val = 35 + 15*math.Sin(elapsed/30) + rand.Float64()*5
		case "cpu_package_temp":
			val = 65 + 10*math.Sin(elapsed/45) + rand.Float64()*3
		case "cpu_load":
			val = 20 + 30*math.Sin(elapsed/20) + rand.Float64()*10
			if val < 0 {
				val = 2
			}
			if val > 100 {
				val = 98
			}
		case "system_total_power":
			val = 120 + 40*math.Sin(elapsed/25) + rand.Float64()*10
		case "gpu_temp":
			val = 55 + 8*math.Sin(elapsed/60) + rand.Float64()*2
		case "gpu_utilization":
			val = 5 + 20*math.Sin(elapsed/15) + rand.Float64()*5
			if val < 0 {
				val = 0
			}
		case "ssd_temp":
			val = 42 + 3*math.Sin(elapsed/120) + rand.Float64()*1
		default:
			val = 50 + rand.Float64()*10
		}
		readings = append(readings, Reading{SensorID: s.ID, Value: math.Round(val*100) / 100})
	}
	return readings, nil
}
