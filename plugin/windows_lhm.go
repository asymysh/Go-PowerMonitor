//go:build windows

package plugin

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// WindowsLHMPlugin polls LibreHardwareMonitor's HTTP JSON API.
type WindowsLHMPlugin struct {
	endpoint string
	client   *http.Client
}

func init() {
	Register("windows-lhm", &WindowsLHMPlugin{
		endpoint: "http://localhost:8085",
		client:   &http.Client{Timeout: 5 * time.Second},
	})
}

func (p *WindowsLHMPlugin) Name() string { return "Windows LibreHardwareMonitor" }

func (p *WindowsLHMPlugin) Available() bool {
	resp, err := p.client.Get(p.endpoint + "/data.json")
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

func (p *WindowsLHMPlugin) Discover() ([]Sensor, error) {
	root, err := p.fetchTree()
	if err != nil {
		return nil, err
	}

	var sensors []Sensor
	var deviceOrder []string
	devices := make(map[string]*lhmDeviceCandidate)

	var walk func(node *lhmNode, deviceName string)
	walk = func(node *lhmNode, deviceName string) {
		if node == nil {
			return
		}

		currentDevice := deviceName
		isHardware := false
		for _, child := range node.Children {
			if child.Text == "Powers" || child.Text == "Temperatures" ||
				child.Text == "Fans" || child.Text == "Load" {
				isHardware = true
				break
			}
		}

		if isHardware {
			currentDevice = node.Text
			devKey := fmt.Sprintf("%s##%d", node.Text, node.ID)
			if devices[devKey] == nil {
				devices[devKey] = &lhmDeviceCandidate{displayName: node.Text}
				deviceOrder = append(deviceOrder, devKey)
			}
			currentDevice = devKey
		}

		if currentDevice == "" {
			for _, child := range node.Children {
				walk(child, currentDevice)
			}
			return
		}

		for _, child := range node.Children {
			if child.Text == "Powers" {
				for _, sensor := range child.Children {
					if !strings.HasSuffix(strings.TrimSpace(sensor.Value), " W") {
						continue
					}
					if lhmPowerPriority(sensor.Text) == 0 {
						continue
					}
					dc := devices[currentDevice]
					if dc != nil && lhmPowerPriority(sensor.Text) > dc.powerPri {
						dc.powerPri = lhmPowerPriority(sensor.Text)
						dc.powerSensor = sensor
					}
				}
			} else if child.Text == "Temperatures" {
				for _, sensor := range child.Children {
					if !strings.HasSuffix(strings.TrimSpace(sensor.Value), " °C") {
						continue
					}
					pri := lhmTempPriority(sensor.Text)
					if pri == 0 {
						continue
					}
					dc := devices[currentDevice]
					if dc != nil && pri > dc.tempPri {
						dc.tempPri = pri
						dc.tempSensor = sensor
					}
				}
			} else if child.Text == "Fans" {
				for _, sensor := range child.Children {
					dc := devices[currentDevice]
					if dc != nil && dc.fanSensor == nil {
						dc.fanSensor = sensor
					}
				}
			}
			walk(child, currentDevice)
		}
	}
	walk(root, "")

	for _, devKey := range deviceOrder {
		dc := devices[devKey]
		if dc.powerSensor != nil {
			id := lhmSanitize(dc.displayName, dc.powerSensor.Text, "power")
			sensors = append(sensors, Sensor{
				ID: id, Device: dc.displayName, Name: dc.powerSensor.Text,
				Type: "power", Unit: "W",
			})
		}
		if dc.tempSensor != nil {
			id := lhmSanitize(dc.displayName, dc.tempSensor.Text, "temp")
			sensors = append(sensors, Sensor{
				ID: id, Device: dc.displayName, Name: dc.tempSensor.Text,
				Type: "temperature", Unit: "°C",
			})
		}
		if dc.fanSensor != nil {
			id := lhmSanitize(dc.displayName, dc.fanSensor.Text, "fan")
			sensors = append(sensors, Sensor{
				ID: id, Device: dc.displayName, Name: dc.fanSensor.Text,
				Type: "fan", Unit: "RPM",
			})
		}
	}

	return sensors, nil
}

func (p *WindowsLHMPlugin) Collect(sensors []Sensor) ([]Reading, error) {
	root, err := p.fetchTree()
	if err != nil {
		return nil, err
	}

	valueMap := make(map[string]float64)
	var extractAll func(node *lhmNode, deviceName string)
	extractAll = func(node *lhmNode, deviceName string) {
		if node == nil {
			return
		}

		currentDevice := deviceName
		isHardware := false
		for _, child := range node.Children {
			if child.Text == "Powers" || child.Text == "Temperatures" || child.Text == "Fans" {
				isHardware = true
				break
			}
		}
		if isHardware {
			currentDevice = node.Text
		}

		for _, child := range node.Children {
			if child.Text == "Powers" || child.Text == "Temperatures" || child.Text == "Fans" {
				for _, sensor := range child.Children {
					val, ok := lhmParseValue(sensor.Value)
					if !ok {
						continue
					}
					var sType string
					switch child.Text {
					case "Powers":
						sType = "power"
					case "Temperatures":
						sType = "temp"
					case "Fans":
						sType = "fan"
					}
					id := lhmSanitize(currentDevice, sensor.Text, sType)
					valueMap[id] = val
				}
			}
			extractAll(child, currentDevice)
		}
	}
	extractAll(root, "")

	readings := make([]Reading, 0, len(sensors))
	for _, s := range sensors {
		if val, ok := valueMap[s.ID]; ok {
			readings = append(readings, Reading{SensorID: s.ID, Value: math.Round(val*100) / 100})
		}
	}
	return readings, nil
}

func (p *WindowsLHMPlugin) Close() {}

// --- LHM JSON types ---

type lhmNode struct {
	ID       int        `json:"id"`
	Text     string     `json:"Text"`
	Value    string     `json:"Value"`
	Children []*lhmNode `json:"Children"`
}

type lhmDeviceCandidate struct {
	displayName string
	powerSensor *lhmNode
	powerPri    int
	tempSensor  *lhmNode
	tempPri     int
	fanSensor   *lhmNode
}

func (p *WindowsLHMPlugin) fetchTree() (*lhmNode, error) {
	resp, err := p.client.Get(p.endpoint + "/data.json")
	if err != nil {
		return nil, fmt.Errorf("fetch LHM: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("LHM returned %d", resp.StatusCode)
	}

	var root lhmNode
	if err := json.NewDecoder(resp.Body).Decode(&root); err != nil {
		return nil, fmt.Errorf("decode LHM: %w", err)
	}
	return &root, nil
}

var lhmNonAlpha = regexp.MustCompile(`[^a-z0-9]+`)

func lhmSanitize(device, sensor, sType string) string {
	combined := strings.ToLower(device + "_" + sensor + "_" + sType)
	combined = lhmNonAlpha.ReplaceAllString(combined, "_")
	return strings.Trim(combined, "_")
}

func lhmParseValue(s string) (float64, bool) {
	s = strings.TrimSpace(s)
	if strings.HasSuffix(s, " W") {
		v, err := strconv.ParseFloat(strings.TrimSuffix(s, " W"), 64)
		return v, err == nil
	}
	if strings.HasSuffix(s, " °C") {
		v, err := strconv.ParseFloat(strings.TrimSuffix(s, " °C"), 64)
		return v, err == nil
	}
	if strings.HasSuffix(s, " RPM") {
		v, err := strconv.ParseFloat(strings.TrimSuffix(s, " RPM"), 64)
		return v, err == nil
	}
	return 0, false
}

func lhmPowerPriority(name string) int {
	n := strings.ToLower(name)
	switch {
	case n == "package" || n == "gpu package":
		return 100
	case strings.Contains(n, "package"):
		return 90
	default:
		return 0
	}
}

func lhmTempPriority(name string) int {
	n := strings.ToLower(name)
	switch {
	case strings.Contains(n, "tctl") || strings.Contains(n, "tdie"):
		return 100
	case n == "gpu core":
		return 95
	case strings.Contains(n, "core"):
		return 80
	case strings.Contains(n, "composite"):
		return 70
	case strings.Contains(n, "warning") || strings.Contains(n, "critical"):
		return 0
	default:
		return 10
	}
}
