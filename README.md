# Go-PowerMonitor (macOS / Hackintosh)

A lightweight power- and temperature-monitoring service for **AMD Hackintosh** systems. Reads sensors via IOKit (AMDRyzenCPUPowerManagement kext) and IOAccelerator, stores history in SQLite, and serves a real-time web dashboard with energy (kWh) and electricity-cost tracking.

## System Requirements

- **macOS Hackintosh** with AMD Ryzen CPU
- **AMDRyzenCPUPowerManagement** kext (trulyspinach/SMCAMDProcessor)
- **SMCRadeonSensors** kext (for GPU temperature)
- **AMD Radeon GPU** (IOAccelerator provides power + utilization)
- **smartmontools** (`brew install smartmontools`) for NVMe temperature
- **Go 1.23+** with CGo (requires Xcode Command Line Tools)

## Sensors

| Sensor | Source | Method |
|--------|--------|--------|
| CPU Package Power (W) | AMDRyzenCPUPowerManagement | IOKit selector 4 |
| CPU Package Temp (°C) | AMDRyzenCPUPowerManagement | IOKit selector 4 |
| CPU Load (%) | AMDRyzenCPUPowerManagement | IOKit selector 6 |
| System Total Power (W) | IOAccelerator `Total Power(W)` | ioreg parse |
| GPU Temp (°C) | IOAccelerator `Temperature(C)` | ioreg parse |
| GPU Utilization (%) | IOAccelerator `Device Utilization %` | ioreg parse |
| SSD Temp (°C) | NVMe SMART | smartctl |

> **Note**: The IOAccelerator "Total Power(W)" field on this system reports actual wall power draw (verified ±2% against a kill-a-watt meter). This is used as the authoritative system power figure for energy/cost calculations.

## Build

```sh
go build -o GoPowerMon .
```

Requires CGo for IOKit access. The `web/` directory is embedded into the binary.

## Run

```sh
sudo ./GoPowerMon
```

Root/sudo is required for IOKit access to the AMD CPU kext. Dashboard at **http://localhost:11100/**.

## Configuration (`config.json`)

| Key | Default | Description |
|-----|---------|-------------|
| `listen_addr` | `localhost:11100` | HTTP + WebSocket bind address |
| `electricity_rate` | `10.0` | Tariff per kWh for cost estimates |
| `currency` | `₹` | Currency symbol |
| `data_dir` | `./data` | Directory for SQLite DB + logs |
| `smartctl_path` | `/usr/local/bin/smartctl` | Path to smartctl binary |
| `retention.raw_hours` | `48` | Hours before raw→1m compaction |
| `retention.minute_days` | `30` | Days before 1m→1h compaction |

## Architecture

```
IOKit (AMD CPU kext)  ─┐
ioreg (GPU stats)     ─┼──► Collector (1s) ──► RAM buffer (2h) ──► WebSocket (live UI)
smartctl (SSD temp)   ─┘                              │
                                                      └──► hourly flush ──► SQLite
                                                                              │
                                                                       compact: raw → 1m → 1h
```

## Branch Info

This is the `Ryzen5-Hackintosh` branch — configured for a Ryzen 5 3600 + AMD Radeon Hackintosh running macOS. See `Ryzen9-HomeLAB` for the Windows/LibreHardwareMonitor version.
