package main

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
// scalarOutput[0] = numPhyCores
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
*/
import "C"

import (
	"fmt"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// SensorReading holds all collected values for a single poll cycle.
type SensorReading struct {
	Ts             int64
	CPUPowerW      float64
	CPUTempC       float64
	CPULoadPct     float64
	GPUPowerW      float64 // "Total Power(W)" from IOAccelerator = system total
	GPUTempC       float64
	GPUUtilPct     float64
	SSDTempC       float64
	SystemTotalW   float64 // = GPUPowerW (confirmed to be wall power)
}

// Collector reads hardware sensors on macOS via IOKit + CLI tools.
type Collector struct {
	smartctlPath string
	lastSSDPoll  time.Time
	cachedSSDTemp float64
}

// NewCollector initializes the IOKit connection to the AMD CPU kext.
func NewCollector(smartctlPath string) (*Collector, error) {
	rc := C.amd_open()
	if rc != 0 {
		return nil, fmt.Errorf("failed to open AMDRyzenCPUPowerManagement (rc=%d)", int(rc))
	}
	return &Collector{
		smartctlPath: smartctlPath,
	}, nil
}

// Close releases the IOKit connection.
func (c *Collector) Close() {
	C.amd_close()
}

// Collect performs a single poll of all sensors.
func (c *Collector) Collect() (SensorReading, error) {
	r := SensorReading{Ts: time.Now().Unix()}

	// --- CPU via IOKit (selector 4 + 6) ---
	var cpuData [64]C.float
	var numCores C.int
	rc := C.amd_get_all(&cpuData[0], 64, &numCores)
	if rc != 0 {
		return r, fmt.Errorf("amd_get_all failed (rc=%d)", int(rc))
	}

	r.CPUPowerW = float64(cpuData[0])
	r.CPUTempC = float64(cpuData[1])

	// Per-core load
	var loadData [64]C.float
	rc = C.amd_get_load(&loadData[0], 64)
	if rc == 0 {
		var totalLoad float64
		cores := int(numCores)
		for i := 0; i < cores; i++ {
			totalLoad += float64(loadData[i])
		}
		r.CPULoadPct = (totalLoad / float64(cores)) * 100.0
	}

	// --- GPU via ioreg ---
	gpuPower, gpuTemp, gpuUtil := readGPUStats()
	r.GPUPowerW = gpuPower
	r.GPUTempC = gpuTemp
	r.GPUUtilPct = gpuUtil
	r.SystemTotalW = gpuPower // confirmed: this field = wall power

	// --- SSD via smartctl (poll every 30s to avoid disk overhead) ---
	if time.Since(c.lastSSDPoll) > 30*time.Second {
		c.cachedSSDTemp = readSSDTemp(c.smartctlPath)
		c.lastSSDPoll = time.Now()
	}
	r.SSDTempC = c.cachedSSDTemp

	return r, nil
}

var (
	reTotalPower = regexp.MustCompile(`"Total Power\(W\)"=(\d+)`)
	reTemp       = regexp.MustCompile(`"Temperature\(C\)"=(\d+)`)
	reUtil       = regexp.MustCompile(`"Device Utilization %"=(\d+)`)
)

func readGPUStats() (power, temp, util float64) {
	out, err := exec.Command("ioreg", "-r", "-c", "IOAccelerator").Output()
	if err != nil {
		return 0, 0, 0
	}

	s := string(out)

	// Find the PerformanceStatistics line (not Accum)
	lines := strings.Split(s, "\n")
	for _, line := range lines {
		if strings.Contains(line, "PerformanceStatistics") && !strings.Contains(line, "Accum") {
			if m := reTotalPower.FindStringSubmatch(line); m != nil {
				power, _ = strconv.ParseFloat(m[1], 64)
			}
			if m := reTemp.FindStringSubmatch(line); m != nil {
				temp, _ = strconv.ParseFloat(m[1], 64)
			}
			if m := reUtil.FindStringSubmatch(line); m != nil {
				util, _ = strconv.ParseFloat(m[1], 64)
			}
			return
		}
	}
	return
}

func readSSDTemp(smartctlPath string) float64 {
	if smartctlPath == "" {
		smartctlPath = "/usr/local/bin/smartctl"
	}
	out, err := exec.Command(smartctlPath, "-A", "/dev/disk0").Output()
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
