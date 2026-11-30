// metrics_port.go — validation of the metrics and health server ports.
// config.Load checks each port itself; whether it collides with the servers an
// App runs beside it is the App's check (ValidateMetricsPortCollisions,
// ValidateHealthPortCollisions), as a process the extension builds itself may
// run none of them.
package config

import "fmt"

// validateMetricsPort: SCOUT_METRICS_PORT is 0 (no server) or a TCP port.
func (c *Config) validateMetricsPort() error {
	port := c.Metrics.Port
	if port != 0 && (port < 1 || port > 65535) {
		return fmt.Errorf("invalid metrics config: SCOUT_METRICS_PORT %d is not a TCP port", port)
	}
	return nil
}

// ValidateMetricsPortCollisions refuses a metrics port that is the gRPC port
// or, when the debug server runs, the debug server's port: an App runs these
// servers side by side (the health port is checked against it by
// ValidateHealthPortCollisions).
func (c *Config) ValidateMetricsPortCollisions() error {
	port := c.Metrics.Port
	if port == 0 {
		return nil
	}
	if c.Debug.Enabled && port == c.Debug.Port {
		return fmt.Errorf("invalid metrics config: SCOUT_METRICS_PORT %d is the debug server's port", port)
	}
	if port == c.Server.Port {
		return fmt.Errorf("invalid metrics config: SCOUT_METRICS_PORT %d is the gRPC port", port)
	}
	return nil
}

// validateHealthPort: SCOUT_HEALTH_PORT is 0 (no server) or a TCP port.
func (c *Config) validateHealthPort() error {
	port := c.Health.Port
	if port != 0 && (port < 1 || port > 65535) {
		return fmt.Errorf("invalid health config: SCOUT_HEALTH_PORT %d is not a TCP port", port)
	}
	return nil
}

// ValidateHealthPortCollisions refuses a health port that is the gRPC port,
// the metrics port, or — when the debug server runs — the debug server's port.
func (c *Config) ValidateHealthPortCollisions() error {
	port := c.Health.Port
	if port == 0 {
		return nil
	}
	if c.Debug.Enabled && port == c.Debug.Port {
		return fmt.Errorf("invalid health config: SCOUT_HEALTH_PORT %d is the debug server's port", port)
	}
	if port == c.Metrics.Port {
		return fmt.Errorf("invalid health config: SCOUT_HEALTH_PORT %d is the metrics port", port)
	}
	if port == c.Server.Port {
		return fmt.Errorf("invalid health config: SCOUT_HEALTH_PORT %d is the gRPC port", port)
	}
	return nil
}
