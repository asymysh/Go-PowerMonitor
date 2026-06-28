package plugin

import (
	"fmt"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
)

// SmartctlPlugin reads NVMe/SSD temperature via smartmontools.
type SmartctlPlugin struct {
	path string
}

func init() {
	Register("smartctl", &SmartctlPlugin{})
}

func (p *SmartctlPlugin) Name() string { return "NVMe/SSD Temperature (smartctl)" }

func (p *SmartctlPlugin) Available() bool {
	path := p.findSmartctl()
	return path != ""
}

func (p *SmartctlPlugin) Discover() ([]Sensor, error) {
	path := p.findSmartctl()
	if path == "" {
		return nil, fmt.Errorf("smartctl not found")
	}
	p.path = path

	// Detect NVMe devices
	var sensors []Sensor
	disks := p.listDisks()
	for _, disk := range disks {
		temp := p.readTemp(disk)
		if temp > 0 {
			model := p.readModel(disk)
			if model == "" {
				model = disk
			}
			id := fmt.Sprintf("ssd_temp_%s", strings.ReplaceAll(disk, "/dev/", ""))
			sensors = append(sensors, Sensor{
				ID:     id,
				Device: model,
				Name:   "SSD Temp",
				Type:   "temperature",
				Unit:   "°C",
			})
		}
	}
	return sensors, nil
}

func (p *SmartctlPlugin) Collect(sensors []Sensor) ([]Reading, error) {
	readings := make([]Reading, 0, len(sensors))
	for _, s := range sensors {
		// Extract disk path from sensor ID
		diskName := strings.TrimPrefix(s.ID, "ssd_temp_")
		disk := "/dev/" + diskName
		temp := p.readTemp(disk)
		if temp > 0 {
			readings = append(readings, Reading{SensorID: s.ID, Value: temp})
		}
	}
	return readings, nil
}

func (p *SmartctlPlugin) Close() {}

func (p *SmartctlPlugin) findSmartctl() string {
	candidates := []string{"/usr/local/bin/smartctl", "/usr/sbin/smartctl", "/opt/homebrew/bin/smartctl"}
	for _, c := range candidates {
		if out, err := exec.Command(c, "--version").Output(); err == nil && len(out) > 0 {
			return c
		}
	}
	if path, err := exec.LookPath("smartctl"); err == nil {
		return path
	}
	return ""
}

func (p *SmartctlPlugin) listDisks() []string {
	switch runtime.GOOS {
	case "darwin":
		return []string{"/dev/disk0"}
	case "linux":
		out, err := exec.Command("lsblk", "-dnpo", "NAME", "-I", "259").Output()
		if err != nil {
			return []string{"/dev/nvme0n1"}
		}
		var disks []string
		for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
			if line != "" {
				disks = append(disks, line)
			}
		}
		if len(disks) == 0 {
			return []string{"/dev/nvme0n1"}
		}
		return disks
	default:
		return []string{"/dev/sda"}
	}
}

func (p *SmartctlPlugin) readTemp(disk string) float64 {
	path := p.path
	if path == "" {
		path = p.findSmartctl()
	}
	if path == "" {
		return 0
	}
	out, err := exec.Command(path, "-A", disk).Output()
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(out), "\n") {
		if strings.HasPrefix(line, "Temperature:") {
			fields := strings.Fields(line)
			if len(fields) >= 2 {
				v, _ := strconv.ParseFloat(fields[1], 64)
				return v
			}
		}
	}
	return 0
}

func (p *SmartctlPlugin) readModel(disk string) string {
	path := p.path
	if path == "" {
		return ""
	}
	out, err := exec.Command(path, "-i", disk).Output()
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(out), "\n") {
		if strings.HasPrefix(line, "Model Number:") {
			return strings.TrimSpace(strings.TrimPrefix(line, "Model Number:"))
		}
	}
	return ""
}
