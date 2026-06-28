package plugin

// Sensor represents a single measurable data point from hardware.
type Sensor struct {
	ID     string `json:"id"`     // unique slug e.g. "cpu_package_power"
	Device string `json:"device"` // e.g. "AMD Ryzen 5 3600"
	Name   string `json:"name"`   // e.g. "Package Power"
	Type   string `json:"type"`   // "power", "temperature", "load", "fan"
	Unit   string `json:"unit"`   // "W", "°C", "%", "RPM"
}

// Reading is a single value from a sensor poll.
type Reading struct {
	SensorID string  `json:"sensor_id"`
	Value    float64 `json:"value"`
}

// Plugin is the interface every platform collector implements.
type Plugin interface {
	// Name returns a human-readable plugin name.
	Name() string

	// Available reports whether this plugin can run on the current system.
	Available() bool

	// Discover probes the system and returns all sensors this plugin can read.
	Discover() ([]Sensor, error)

	// Collect polls all given sensors once and returns their current values.
	Collect(sensors []Sensor) ([]Reading, error)

	// Close releases any resources held by the plugin.
	Close()
}
