//go:build darwin

package plugin

/*
#cgo CFLAGS: -x objective-c
#cgo LDFLAGS: -framework IOKit -framework CoreFoundation

#include <IOKit/IOKitLib.h>
#include <CoreFoundation/CoreFoundation.h>
#include <string.h>

static io_connect_t amd_conn = 0;

int amd_open(void) {
    if (amd_conn != 0) return 0;

    mach_port_t masterPort;
    io_iterator_t iterator;
    io_object_t device;

    IOMasterPort(MACH_PORT_NULL, &masterPort);
    CFMutableDictionaryRef matching = IOServiceMatching("AMDRyzenCPUPowerManagement");
    IOServiceGetMatchingServices(masterPort, matching, &iterator);
    device = IOIteratorNext(iterator);
    IOObjectRelease(iterator);
    if (device == 0) return -1;

    kern_return_t kr = IOServiceOpen(device, mach_task_self(), 0, &amd_conn);
    IOObjectRelease(device);
    return (kr == kIOReturnSuccess) ? 0 : -2;
}

// Selector 4: [power, temp, pstate, clock_per_core...]
int amd_get_all(float *out, int maxFloats, int *numCores) {
    if (amd_conn == 0) return -1;

    uint64_t scalarOutput[1] = {0};
    uint32_t scalarOutputCount = 1;
    size_t structOutputSize = maxFloats * sizeof(float);

    kern_return_t kr = IOConnectCallMethod(amd_conn, 4,
        NULL, 0, NULL, 0,
        scalarOutput, &scalarOutputCount,
        out, &structOutputSize);

    if (kr != kIOReturnSuccess) return (int)kr;
    *numCores = (int)scalarOutput[0];
    return 0;
}

// Selector 6: per-core load (0.0 - 1.0)
int amd_get_load(float *out, int maxFloats) {
    if (amd_conn == 0) return -1;

    uint32_t scalarOutputCount = 0;
    size_t structOutputSize = maxFloats * sizeof(float);

    kern_return_t kr = IOConnectCallMethod(amd_conn, 6,
        NULL, 0, NULL, 0,
        NULL, &scalarOutputCount,
        out, &structOutputSize);

    return (kr == kIOReturnSuccess) ? 0 : (int)kr;
}

void amd_close(void) {
    if (amd_conn != 0) {
        IOServiceClose(amd_conn);
        amd_conn = 0;
    }
}

// Check if AMDRyzenCPUPowerManagement service exists
int amd_available(void) {
    mach_port_t masterPort;
    io_iterator_t iterator;
    io_object_t device;

    IOMasterPort(MACH_PORT_NULL, &masterPort);
    CFMutableDictionaryRef matching = IOServiceMatching("AMDRyzenCPUPowerManagement");
    IOServiceGetMatchingServices(masterPort, matching, &iterator);
    device = IOIteratorNext(iterator);
    IOObjectRelease(iterator);
    if (device == 0) return 0;
    IOObjectRelease(device);
    return 1;
}
*/
import "C"

import (
	"fmt"
	"math"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
)

// DarwinIOKitPlugin reads AMD Ryzen CPU sensors via IOKit and GPU via IOAccelerator.
// Designed for AMD Hackintosh systems with AMDRyzenCPUPowerManagement kext.
type DarwinIOKitPlugin struct {
	opened bool
}

func init() {
	Register("darwin-iokit", &DarwinIOKitPlugin{})
}

func (p *DarwinIOKitPlugin) Name() string { return "macOS AMD Hackintosh (IOKit)" }

func (p *DarwinIOKitPlugin) Available() bool {
	return C.amd_available() == 1
}

func (p *DarwinIOKitPlugin) Discover() ([]Sensor, error) {
	if !p.Available() {
		return nil, fmt.Errorf("AMDRyzenCPUPowerManagement not found")
	}

	sensors := []Sensor{
		{ID: "cpu_package_power", Device: "AMD Ryzen CPU", Name: "Package Power", Type: "power", Unit: "W"},
		{ID: "cpu_package_temp", Device: "AMD Ryzen CPU", Name: "Package Temp", Type: "temperature", Unit: "°C"},
		{ID: "cpu_load", Device: "AMD Ryzen CPU", Name: "CPU Load", Type: "load", Unit: "%"},
	}

	// Check if IOAccelerator has GPU data
	gpuPower, gpuTemp, _ := readGPUStatsIOKit()
	if gpuPower > 0 || gpuTemp > 0 {
		sensors = append(sensors,
			Sensor{ID: "system_total_power", Device: "System (GPU Rail)", Name: "Total Power (Wall)", Type: "power", Unit: "W"},
			Sensor{ID: "gpu_temp", Device: "AMD Radeon GPU", Name: "GPU Temp", Type: "temperature", Unit: "°C"},
			Sensor{ID: "gpu_utilization", Device: "AMD Radeon GPU", Name: "GPU Utilization", Type: "load", Unit: "%"},
		)
	}

	return sensors, nil
}

func (p *DarwinIOKitPlugin) Collect(sensors []Sensor) ([]Reading, error) {
	if !p.opened {
		rc := C.amd_open()
		if rc != 0 {
			return nil, fmt.Errorf("amd_open failed (rc=%d)", int(rc))
		}
		p.opened = true
	}

	readings := make([]Reading, 0, len(sensors))

	// CPU data via IOKit selector 4
	var cpuData [64]C.float
	var numCores C.int
	rc := C.amd_get_all(&cpuData[0], 64, &numCores)

	var cpuPower, cpuTemp, cpuLoad float64
	if rc == 0 {
		cpuPower = float64(cpuData[0])
		cpuTemp = float64(cpuData[1])

		// Per-core load via selector 6
		var loadData [64]C.float
		if C.amd_get_load(&loadData[0], 64) == 0 {
			var totalLoad float64
			cores := int(numCores)
			for i := 0; i < cores; i++ {
				totalLoad += float64(loadData[i])
			}
			cpuLoad = (totalLoad / float64(cores)) * 100.0
		}
	}

	// GPU data via ioreg
	gpuPower, gpuTemp, gpuUtil := readGPUStatsIOKit()

	for _, s := range sensors {
		var val float64
		switch s.ID {
		case "cpu_package_power":
			val = cpuPower
		case "cpu_package_temp":
			val = cpuTemp
		case "cpu_load":
			val = cpuLoad
		case "system_total_power":
			val = gpuPower
		case "gpu_temp":
			val = gpuTemp
		case "gpu_utilization":
			val = gpuUtil
		default:
			continue
		}
		readings = append(readings, Reading{SensorID: s.ID, Value: math.Round(val*100) / 100})
	}

	return readings, nil
}

func (p *DarwinIOKitPlugin) Close() {
	if p.opened {
		C.amd_close()
		p.opened = false
	}
}

var (
	reIOKitTotalPower = regexp.MustCompile(`"Total Power\(W\)"=(\d+)`)
	reIOKitTemp       = regexp.MustCompile(`"Temperature\(C\)"=(\d+)`)
	reIOKitUtil       = regexp.MustCompile(`"Device Utilization %"=(\d+)`)
)

func readGPUStatsIOKit() (power, temp, util float64) {
	out, err := exec.Command("ioreg", "-r", "-c", "IOAccelerator").Output()
	if err != nil {
		return 0, 0, 0
	}

	lines := strings.Split(string(out), "\n")
	for _, line := range lines {
		if strings.Contains(line, "PerformanceStatistics") && !strings.Contains(line, "Accum") {
			if m := reIOKitTotalPower.FindStringSubmatch(line); m != nil {
				power, _ = strconv.ParseFloat(m[1], 64)
			}
			if m := reIOKitTemp.FindStringSubmatch(line); m != nil {
				temp, _ = strconv.ParseFloat(m[1], 64)
			}
			if m := reIOKitUtil.FindStringSubmatch(line); m != nil {
				util, _ = strconv.ParseFloat(m[1], 64)
			}
			return
		}
	}
	return
}
