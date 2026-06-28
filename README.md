# Go-PowerMonitor (GoPowerMon)

A lightweight **Windows power- and temperature-monitoring service** written in Go. It
polls [LibreHardwareMonitor](https://github.com/LibreHardwareMonitor/LibreHardwareMonitor)
once per second, records per-device **power (W)** and **temperature (°C)**, persists the
history to a local SQLite database, and serves a real-time web dashboard with live charts,
daily/weekly/monthly energy totals (kWh), and an estimated electricity cost.

It is designed to run unattended in the background, and will automatically start/restart
LibreHardwareMonitor and self-heal its own HTTP listener.

---

## Features

- **1-second sampling** of power and temperature for every detected device.
- **Real-time dashboard** (WebSocket-pushed) with live "Power by Device" charts, 24h
  power/temperature history, and per-device detail views.
- **Energy & cost tracking** — Wh/kWh totals for today / week / month, daily breakdown,
  and cost computed from a configurable per-kWh tariff and currency symbol.
- **Tiered storage with downsampling** — raw 1-second data is rolled up to 1-minute then
  1-hour aggregates, so the database stays small while long-term history is preserved.
- **Self-healing** — a watchdog keeps LibreHardwareMonitor alive (auto-restart with
  backoff) and the HTTP server restarts itself on failure.
- **Pure-Go SQLite** (`modernc.org/sqlite`) — no cgo, no C toolchain required to build.

## Requirements

- **Windows** (the watchdog/launcher use `taskkill`, `tasklist`, hidden-window process
  flags, and `C:\Program Files` paths).
- **[LibreHardwareMonitor](https://github.com/LibreHardwareMonitor/LibreHardwareMonitor)**
  installed, with its built-in **web server enabled** (default `http://localhost:8085`).
  LibreHardwareMonitor typically needs to run as administrator to read sensors.
- **Go 1.23+** to build from source.

## Build

The `web/` directory is embedded into the binary via `//go:embed`, so build from the
project root:

```sh
go build -o GoPowerMon.exe
# or, to run directly:
go run .
```

## Run

1. Install and launch LibreHardwareMonitor; enable **Options → Remote Web Server** (port 8085).
2. Put `config.json` next to the executable (or in the working directory).
3. Start it:
   ```sh
   GoPowerMon.exe
   ```
   or silently in the background (no console window):
   ```sh
   wscript launcher.vbs
   ```
4. Open the dashboard at **http://localhost:11100/**.

### Run at login (optional)

`launcher.vbs` starts the app hidden and fire-and-forget. Wire it into the Windows
**Startup** folder or **Task Scheduler** to run at login. On a crash the process exits with
code `2`, which pairs well with a Task Scheduler "restart on failure" action.

> Note: `launcher.vbs` contains a hard-coded working-directory path. Edit it if you move
> the project.

## Configuration (`config.json`)

| Key | Default | Description |
|-----|---------|-------------|
| `lhm_endpoint` | `http://localhost:8085` | Base URL of LibreHardwareMonitor's web server (fetches `<endpoint>/data.json`). |
| `listen_addr` | `localhost:11100` | Address/port the dashboard HTTP + WebSocket server binds to. |
| `electricity_rate` | `10.0` | Tariff per kWh used for cost estimates (seeded once into the DB; editable live in the UI). |
| `currency` | `₹` | Currency symbol prefixed to cost figures. |
| `data_dir` | `./data` | Directory for `powermon.db` and `logs/` (created if missing). |
| `retention.raw_hours` | `48` | Age (hours) after which raw 1-second readings are aggregated to 1-minute and deleted. |
| `retention.minute_days` | `30` | Age (days) after which 1-minute aggregates are rolled into 1-hour and deleted. |

The electricity rate and currency can also be changed from the dashboard (top-bar `/kWh`
input); the stored value then overrides `config.json` at runtime.

## How it works

```
LibreHardwareMonitor /data.json
        │ (HTTP, 1s)
        ▼
   collector  ──►  RAM buffer (2h)  ──►  WebSocket broadcast (live UI)
        │                 │
        │                 └──► hourly flush ──► SQLite (raw)
        │                                          │
        │                                   compact: raw → 1m → 1h (retention)
        ▼
   HTTP API + embedded web UI  ◄── recent from buffer, historical from DB
```

| File | Role |
|------|------|
| `main.go` | Orchestrator: config load, ticker loop (collect 1s / health 30s / flush 1h), shutdown. |
| `collector.go` | Fetches LibreHardwareMonitor's JSON tree and auto-discovers the primary power/temp sensor per device. |
| `buffer.go` | Goroutine-safe, time-bounded (2h) in-RAM ring buffer for recent readings. |
| `db.go` | SQLite schema, writes, history queries, and downsampling/retention compaction. |
| `server.go` | HTTP + WebSocket server; embeds and serves the `web/` dashboard. |
| `logger.go` | Rotating general log + persistent error log. |
| `watchdog.go` | Keeps LibreHardwareMonitor running (restart with backoff). |

### HTTP API

| Endpoint | Description |
|----------|-------------|
| `GET /` | Redirects to the dashboard (`/web/index.html`). |
| `GET /api/sensors` | List registered sensors. |
| `GET /api/current` | Latest reading per sensor + total power. |
| `GET /api/history?sensor_id=<id>&range=<1h\|6h\|24h\|7d\|30d>` | Per-sensor time series. |
| `GET /api/history/total-power?range=<...>` | Summed power across all power sensors. |
| `GET /api/summary?period=<today\|week\|month>` | Energy (Wh), avg/peak power, and cost. |
| `GET /api/settings` · `POST /api/settings` | Get/set the electricity rate. |
| `GET /api/ws` | WebSocket stream of live readings (pushed every second). |

### Storage

SQLite (`data/powermon.db`, WAL mode) with tables: `sensors`, `readings` (raw 1s),
`readings_1m`, `readings_1h`, and `settings`. Queries are served from the appropriate tier
by range (≤24h raw, ≤7d minute, >7d hour); recent ranges come straight from the RAM buffer.

## Tech stack

- Go 1.23, [`gorilla/websocket`](https://github.com/gorilla/websocket),
  [`modernc.org/sqlite`](https://pkg.go.dev/modernc.org/sqlite) (pure Go).
- Frontend: vanilla JS + [Chart.js](https://www.chartjs.org/) (no build step; embedded in the binary).

## License

No license file is currently included. Add one (e.g. MIT) if you intend others to reuse it.
