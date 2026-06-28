//go:build linux

package plugin

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// LinuxHwmonPlugin reads sensors from /sys/class/hwmon.
type LinuxHwmonPlugin struct{}

func init() {
	Register("linux-hwmon", &LinuxHwmonPlugin{})
}

func (p *LinuxHwmonPlugin) Name() string { return "Linux hwmon (/sys/class/hwmon)" }

func (p *LinuxHwmonPlugin) Available() bool {
	entries, err := os.ReadDir("/sys/class/hwmon")
	return err == nil && len(entries) > 0
}

func (p *LinuxHwmonPlugin) Discover() ([]Sensor, error) {
	entries, err := os.ReadDir("/sys/class/hwmon")
	if err != nil {
		return nil, fmt.Errorf("read /sys/class/hwmon: %w", err)
	}

	var sensors []Sensor
	for _, entry := range entries {
		hwmonPath := filepath.Join("/sys/class/hwmon", entry.Name())
		deviceName := readSysFile(filepath.Join(hwmonPath, "name"))
		if deviceName == "" {
			deviceName = entry.Name()
		}

		sensors = append(sensors, discoverHwmonTemp(hwmonPath, deviceName)...)
		sensors = append(sensors, discoverHwmonPower(hwmonPath, deviceName)...)
		sensors = append(sensors, discoverHwmonFan(hwmonPath, deviceName)...)
	}

	return sensors, nil
}

func (p *LinuxHwmonPlugin) Collect(sensors []Sensor) ([]Reading, error) {
	readings := make([]Reading, 0, len(sensors))
	for _, s := range sensors {
		path := sensorIDToPath(s.ID)
		if path == "" {
			continue
		}
		raw := readSysFile(path)
		if raw == "" {
			continue
		}
		val, err := strconv.ParseFloat(raw, 64)
		if err != nil {
			continue
		}

		switch s.Type {
		case "temperature":
			val = val / 1000.0 // millidegrees → °C
		case "power":
			val = val / 1000000.0 // microwatts → W
		}

		readings = append(readings, Reading{SensorID: s.ID, Value: math.Round(val*100) / 100})
	}
	return readings, nil
}

func (p *LinuxHwmonPlugin) Close() {}

func discoverHwmonTemp(hwmonPath, deviceName string) []Sensor {
	var sensors []Sensor
	for i := 1; i <= 16; i++ {
		inputPath := filepath.Join(hwmonPath, fmt.Sprintf("temp%d_input", i))
		if !fileExists(inputPath) {
			break
		}
		label := readSysFile(filepath.Join(hwmonPath, fmt.Sprintf("temp%d_label", i)))
		if label == "" {
			label = fmt.Sprintf("Temp %d", i)
		}
		id := fmt.Sprintf("hwmon_%s_temp%d", sanitizeID(deviceName), i)
		sensors = append(sensors, Sensor{
			ID: id, Device: deviceName, Name: label, Type: "temperature", Unit: "°C",
		})
	}
	return sensors
}

func discoverHwmonPower(hwmonPath, deviceName string) []Sensor {
	var sensors []Sensor
	for i := 1; i <= 8; i++ {
		inputPath := filepath.Join(hwmonPath, fmt.Sprintf("power%d_input", i))
		if !fileExists(inputPath) {
			avgPath := filepath.Join(hwmonPath, fmt.Sprintf("power%d_average", i))
			if !fileExists(avgPath) {
				break
			}
			inputPath = avgPath
		}
		label := readSysFile(filepath.Join(hwmonPath, fmt.Sprintf("power%d_label", i)))
		if label == "" {
			label = fmt.Sprintf("Power %d", i)
		}
		id := fmt.Sprintf("hwmon_%s_power%d", sanitizeID(deviceName), i)
		sensors = append(sensors, Sensor{
			ID: id, Device: deviceName, Name: label, Type: "power", Unit: "W",
		})
	}
	return sensors
}

func discoverHwmonFan(hwmonPath, deviceName string) []Sensor {
	var sensors []Sensor
	for i := 1; i <= 8; i++ {
		inputPath := filepath.Join(hwmonPath, fmt.Sprintf("fan%d_input", i))
		if !fileExists(inputPath) {
			break
		}
		label := readSysFile(filepath.Join(hwmonPath, fmt.Sprintf("fan%d_label", i)))
		if label == "" {
			label = fmt.Sprintf("Fan %d", i)
		}
		id := fmt.Sprintf("hwmon_%s_fan%d", sanitizeID(deviceName), i)
		sensors = append(sensors, Sensor{
			ID: id, Device: deviceName, Name: label, Type: "fan", Unit: "RPM",
		})
	}
	return sensors
}

func sensorIDToPath(id string) string {
	// Parse: hwmon_<device>_<type><num>
	// Reconstruct the sysfs path by scanning hwmon entries
	entries, err := os.ReadDir("/sys/class/hwmon")
	if err != nil {
		return ""
	}

	for _, entry := range entries {
		hwmonPath := filepath.Join("/sys/class/hwmon", entry.Name())
		deviceName := readSysFile(filepath.Join(hwmonPath, "name"))
		if deviceName == "" {
			deviceName = entry.Name()
		}

		prefix := fmt.Sprintf("hwmon_%s_", sanitizeID(deviceName))
		if !strings.HasPrefix(id, prefix) {
			continue
		}

		suffix := strings.TrimPrefix(id, prefix)
		inputPath := filepath.Join(hwmonPath, suffix+"_input")
		if fileExists(inputPath) {
			return inputPath
		}
		avgPath := filepath.Join(hwmonPath, suffix+"_average")
		if fileExists(avgPath) {
			return avgPath
		}
	}
	return ""
}

func readSysFile(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func sanitizeID(s string) string {
	s = strings.ToLower(s)
	var b strings.Builder
	for _, c := range s {
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') {
			b.WriteRune(c)
		} else {
			b.WriteRune('_')
		}
	}
	return strings.Trim(b.String(), "_")
}
