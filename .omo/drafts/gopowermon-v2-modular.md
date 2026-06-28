# gopowermon-v2-modular - Draft

## Status: awaiting-approval

## Components
1. **plugin-system** — Plugin interface + registry + auto-discovery + platform detection
2. **core-engine** — Tick loop, buffer, DB, logger (extracted from existing)
3. **platform-plugins** — darwin-iokit (Ryzentosh), darwin-powermetrics (Apple Silicon), windows-lhm, linux-hwmon, linux-rapl, smartctl (cross-platform)
4. **configurable-dashboard** — Tile engine with drag-drop editor, setup wizard, config persistence
5. **total-power-formula** — User-configurable sensor selection for power total

## Decisions Made (from conversation)
- TDD approach with incremental commits
- All plugins compiled in via build tags, disabled at runtime
- In-browser drag-drop tile editor
- Total power formula: user picks sensors via UI
- Auto-discovery → setup wizard → user confirms → config.json
- Plugin detection order on macOS: AMDRyzenCPU IOKit → Apple Silicon check → Intel fallback
- SQLite schema unchanged (backward compat)
- Go 1.23+, CGo for darwin-iokit plugin only

## Research Findings
- Existing Ryzen5-Hackintosh branch: collector_darwin.go (CGo IOKit), main.go, db.go, buffer.go, server.go, logger.go, web/
- IOKit selectors 4 (power/temp/clock) and 6 (per-core load) confirmed working
- IOAccelerator "Total Power(W)" = verified wall power on this system
- smartctl works cross-platform for NVMe temps
- VirtualSMC + SMCAMDProcessor + SMCRadeonSensors kexts provide the data layer on macOS
- Windows version uses LHM HTTP JSON tree with auto-discovery

## Approach
- Branch `v2-modular` from `main` (clean slate)
- Phase 1: Core package extraction (db, buffer, logger) + plugin interface + registry
- Phase 2: Platform plugins (reuse existing collector code)
- Phase 3: Engine (tick loop wiring plugins → core)
- Phase 4: Configurable dashboard UI (tile engine, setup wizard, drag-drop)
- Phase 5: Integration + verification

## Open Forks (for user)
None — all decisions resolved from conversation history.
