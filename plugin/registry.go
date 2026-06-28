package plugin

import "sync"

var (
	registryMu sync.RWMutex
	registry   = make(map[string]Plugin)
)

// Register adds a plugin to the global registry. Call from init().
func Register(name string, p Plugin) {
	registryMu.Lock()
	defer registryMu.Unlock()
	registry[name] = p
}

// All returns all registered plugins.
func All() map[string]Plugin {
	registryMu.RLock()
	defer registryMu.RUnlock()
	out := make(map[string]Plugin, len(registry))
	for k, v := range registry {
		out[k] = v
	}
	return out
}

// DiscoverAll runs Available() then Discover() on every registered plugin.
// Returns sensors grouped by plugin name.
func DiscoverAll() map[string][]Sensor {
	registryMu.RLock()
	defer registryMu.RUnlock()

	result := make(map[string][]Sensor)
	for name, p := range registry {
		if !p.Available() {
			continue
		}
		sensors, err := p.Discover()
		if err != nil || len(sensors) == 0 {
			continue
		}
		result[name] = sensors
	}
	return result
}

// Get returns a plugin by name.
func Get(name string) (Plugin, bool) {
	registryMu.RLock()
	defer registryMu.RUnlock()
	p, ok := registry[name]
	return p, ok
}
