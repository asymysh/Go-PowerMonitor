package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// DiscoveredSensor represents a power or temperature sensor found in LHM.
type DiscoveredSensor struct {
	Device string // e.g. "AMD Ryzen 9 5900X"
	Name   string // e.g. "Package" or "GPU Package"
	Type   string // "Power" or "Temperature"
	Unit   string // "W" or "°C"
	Label  string // auto-generated slug e.g. "amd_ryzen_9_5900x_package"
	LhmID  int    // runtime LHM node ID
	DbID   int64  // database sensor ID (set after DB upsert)
}

type lhmNode struct {
	ID       int        `json:"id"`
	Text     string     `json:"Text"`
	Value    string     `json:"Value"`
	Children []*lhmNode `json:"Children"`
}

var nonAlphaNum = regexp.MustCompile(`[^a-z0-9]+`)
var multiUnderscore = regexp.MustCompile(`_+`)

// sanitizeLabel creates a slug from device + sensor name.
// Example: "AMD Ryzen 9 5900X" + "Package" → "amd_ryzen_9_5900x_package"
func sanitizeLabel(device, sensorName string) string {
	combined := strings.ToLower(device + "_" + sensorName)
	combined = nonAlphaNum.ReplaceAllString(combined, "_")
	combined = multiUnderscore.ReplaceAllString(combined, "_")
	combined = strings.Trim(combined, "_")
	return combined
}

// fetchLHMTree fetches and parses the LHM JSON tree from the given endpoint.
func fetchLHMTree(endpoint string) (*lhmNode, error) {
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Get(endpoint + "/data.json")
	if err != nil {
		return nil, fmt.Errorf("fetch LHM tree: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("LHM returned status %d", resp.StatusCode)
	}

	var root lhmNode
	if err := json.NewDecoder(resp.Body).Decode(&root); err != nil {
		return nil, fmt.Errorf("decode LHM JSON: %w", err)
	}
	return &root, nil
}

// parseSensorValue parses strings like "47.5 W" or "48.3 °C" into a float.
func parseSensorValue(s string) (float64, bool) {
	s = strings.TrimSpace(s)
	if strings.HasSuffix(s, " W") {
		v, err := strconv.ParseFloat(strings.TrimSuffix(s, " W"), 64)
		return v, err == nil
	}
	if strings.HasSuffix(s, " °C") {
		v, err := strconv.ParseFloat(strings.TrimSuffix(s, " °C"), 64)
		return v, err == nil
	}
	return 0, false
}

// isStorageDevice checks if a device name looks like an SSD/NVMe/HDD.
// For storage devices we keep ALL temperature sensors (not just the best one).
func isStorageDevice(name string) bool {
	n := strings.ToLower(name)
	return strings.Contains(n, "ssd") || strings.Contains(n, "nvme") ||
		strings.Contains(n, "wd_black") || strings.Contains(n, "wd blue") ||
		strings.Contains(n, "samsung") || strings.Contains(n, "crucial") ||
		strings.Contains(n, "kingston") || strings.Contains(n, "hynix") ||
		strings.Contains(n, "intel ssd") || strings.Contains(n, "sabrent") ||
		strings.Contains(n, "sn770") || strings.Contains(n, "sn850") ||
		strings.Contains(n, "980 pro") || strings.Contains(n, "970 evo") ||
		strings.Contains(n, "hdd") || strings.Contains(n, "hard d")
}

// powerPriority returns how good a power sensor name is as the "primary" for
// a device. Higher = better. Returns 0 for sensors we should skip entirely.
func powerPriority(name string) int {
	n := strings.ToLower(name)
	switch {
	case n == "package" || n == "gpu package":
		return 100
	case strings.Contains(n, "package"):
		return 90
	default:
		return 0 // skip individual cores, SMU, etc.
	}
}

// tempPriority returns how good a temperature sensor name is as the "primary"
// for a device. Higher = better. Returns 0 for sensors we should skip.
func tempPriority(name string) int {
	n := strings.ToLower(name)
	switch {
	case strings.Contains(n, "tctl") || strings.Contains(n, "tdie"):
		return 100
	case n == "gpu core":
		return 95
	case n == "core":
		return 90
	case strings.Contains(n, "core"):
		return 80
	case strings.Contains(n, "composite"):
		return 70
	case strings.Contains(n, "cpu") || strings.Contains(n, "chipset") ||
		strings.Contains(n, "vrm") || strings.Contains(n, "motherboard"):
		return 60
	case strings.Contains(n, "hot spot"):
		return 50
	case strings.Contains(n, "junction"):
		return 40
	case strings.Contains(n, "warning") || strings.Contains(n, "critical"):
		return 0 // these are thresholds, not readings
	default:
		return 10
	}
}

// candidate holds a potential sensor during discovery, before we pick the best.
type candidate struct {
	sensor   DiscoveredSensor
	priority int
}

// autoDiscoverSensors walks the LHM JSON tree and discovers the PRIMARY power
// and temperature sensor per hardware device. Individual cores, SMU readings,
// and redundant sensors are filtered out — only the package/total level is kept.
func autoDiscoverSensors(endpoint string) ([]DiscoveredSensor, error) {
	root, err := fetchLHMTree(endpoint)
	if err != nil {
		return nil, err
	}

	// Per-device best candidates
	type deviceCandidates struct {
		displayName string // the actual device name for labels/display
		isStorage   bool   // if true, keep ALL temp sensors
		power       candidate
		temp        candidate
		extraTemps  []DiscoveredSensor // additional temp sensors (for storage devices)
	}
	var deviceOrder []string
	devices := make(map[string]*deviceCandidates)

	var walkHardware func(node *lhmNode, deviceName string)
	walkHardware = func(node *lhmNode, deviceName string) {
		if node == nil {
			return
		}

		currentDevice := deviceName
		isHardware := false

		for _, child := range node.Children {
			if child.Text == "Powers" || child.Text == "Temperatures" ||
				child.Text == "Clocks" || child.Text == "Voltages" ||
				child.Text == "Fans" || child.Text == "Controls" ||
				child.Text == "Load" || child.Text == "Data" ||
				child.Text == "Throughput" {
				isHardware = true
				break
			}
		}

		if isHardware {
			// Handle duplicate device names (e.g., two "NVIDIA Quadro RTX 4000")
			// by appending the LHM node ID to make a unique key
			currentDevice = node.Text
			devKey := fmt.Sprintf("%s##%d", node.Text, node.ID)
			if devices[devKey] == nil {
				devices[devKey] = &deviceCandidates{
					displayName: node.Text,
					isStorage:   isStorageDevice(node.Text),
				}
				deviceOrder = append(deviceOrder, devKey)
			}
			currentDevice = devKey
		}

		if currentDevice != "" {
			if devices[currentDevice] == nil {
				devices[currentDevice] = &deviceCandidates{
					displayName: currentDevice,
					isStorage:   isStorageDevice(currentDevice),
				}
				deviceOrder = append(deviceOrder, currentDevice)
			}
		}

		for _, child := range node.Children {
			if currentDevice != "" {
				if child.Text == "Powers" {
					for _, sensor := range child.Children {
						if _, ok := parseSensorValue(sensor.Value); !ok {
							continue
						}
						if !strings.HasSuffix(strings.TrimSpace(sensor.Value), " W") {
							continue
						}
						pri := powerPriority(sensor.Text)
						if pri == 0 {
							continue // skip individual cores
						}
						if pri > devices[currentDevice].power.priority {
							devices[currentDevice].power = candidate{
								sensor: DiscoveredSensor{
									Device: currentDevice,
									Name:   sensor.Text,
									Type:   "Power",
									Unit:   "W",
									LhmID:  sensor.ID,
								},
								priority: pri,
							}
						}
					}
				} else if child.Text == "Temperatures" {
					for _, sensor := range child.Children {
						if _, ok := parseSensorValue(sensor.Value); !ok {
							continue
						}
						if !strings.HasSuffix(strings.TrimSpace(sensor.Value), " °C") {
							continue
						}
						pri := tempPriority(sensor.Text)
						if pri == 0 {
							continue // skip thresholds (warning/critical)
						}

						ds := DiscoveredSensor{
							Device: currentDevice,
							Name:   sensor.Text,
							Type:   "Temperature",
							Unit:   "°C",
							LhmID:  sensor.ID,
						}

						if devices[currentDevice].isStorage {
							// Storage devices: keep ALL temp sensors
							if pri > devices[currentDevice].temp.priority {
								// If we had a previous best, move it to extras
								if devices[currentDevice].temp.priority > 0 {
									devices[currentDevice].extraTemps = append(
										devices[currentDevice].extraTemps,
										devices[currentDevice].temp.sensor,
									)
								}
								devices[currentDevice].temp = candidate{sensor: ds, priority: pri}
							} else {
								devices[currentDevice].extraTemps = append(
									devices[currentDevice].extraTemps, ds,
								)
							}
						} else {
							// Non-storage: keep only the best temp sensor
							if pri > devices[currentDevice].temp.priority {
								devices[currentDevice].temp = candidate{sensor: ds, priority: pri}
							}
						}
					}
				}
			}

			walkHardware(child, currentDevice)
		}
	}

	walkHardware(root, "")

	// Build final sensor list: one power + one temp per device (if available)
	// Storage devices get ALL their temp sensors.
	var sensors []DiscoveredSensor
	for _, devKey := range deviceOrder {
		dc := devices[devKey]
		if dc.power.priority > 0 {
			s := dc.power.sensor
			s.Device = dc.displayName
			s.Label = sanitizeLabel(s.Device, s.Name)
			sensors = append(sensors, s)
		}
		if dc.temp.priority > 0 {
			s := dc.temp.sensor
			s.Device = dc.displayName
			s.Label = sanitizeLabel(s.Device, s.Name)
			sensors = append(sensors, s)
		}
		// Extra temps (storage devices only)
		for _, extra := range dc.extraTemps {
			extra.Device = dc.displayName
			extra.Label = sanitizeLabel(extra.Device, extra.Name)
			sensors = append(sensors, extra)
		}
	}

	// Deduplicate labels: append _0, _1 for collisions (e.g., two Quadro RTX 4000)
	labelCount := make(map[string]int)
	for i := range sensors {
		labelCount[sensors[i].Label]++
	}
	labelIndex := make(map[string]int)
	for i := range sensors {
		lbl := sensors[i].Label
		if labelCount[lbl] > 1 {
			idx := labelIndex[lbl]
			sensors[i].Label = fmt.Sprintf("%s_%d", lbl, idx)
			labelIndex[lbl] = idx + 1
		}
	}

	return sensors, nil
}

// collectAll fetches the LHM tree and returns current values for all known
// sensors, keyed by LHM node ID.
func collectAll(endpoint string, sensors []DiscoveredSensor) (map[int]float64, error) {
	root, err := fetchLHMTree(endpoint)
	if err != nil {
		return nil, err
	}

	// Build set of IDs we care about
	wantIDs := make(map[int]bool, len(sensors))
	for _, s := range sensors {
		wantIDs[s.LhmID] = true
	}

	result := make(map[int]float64, len(sensors))

	var walk func(node *lhmNode)
	walk = func(node *lhmNode) {
		if node == nil {
			return
		}
		if wantIDs[node.ID] {
			if v, ok := parseSensorValue(node.Value); ok {
				result[node.ID] = v
			}
		}
		for _, child := range node.Children {
			walk(child)
		}
	}
	walk(root)

	return result, nil
}
