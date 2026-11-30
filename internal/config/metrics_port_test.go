// metrics_port_test.go — SCOUT_METRICS_PORT and SCOUT_HEALTH_PORT are 0 or a
// TCP port (config.Load), and an App refuses one that collides with its gRPC,
// metrics or debug server. The debug server is off unless asked for.
package config

import "testing"

func TestDebugServer_OffByDefault(t *testing.T) {
	cfg, err := loadFrom(func(string) (string, bool) { return "", false })
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Debug.Enabled {
		t.Fatal("the debug server (pprof, internal state) is on without SCOUT_DEBUG_ENABLED")
	}
	if cfg.Health.Port != 0 {
		t.Fatalf("health port = %d without SCOUT_HEALTH_PORT, want 0 (off)", cfg.Health.Port)
	}
}

func TestValidateHealthPort(t *testing.T) {
	for _, tt := range []struct {
		name       string
		port       int
		debugOn    bool
		loadOK     bool
		collisions bool
	}{
		{"off", 0, true, true, false},
		{"free port", 8081, true, true, false},
		{"negative", -1, true, false, false},
		{"too large", 70000, true, false, false},
		{"debug port while debug runs", 9090, true, true, true},
		{"debug port while debug is off", 9090, false, true, false},
		{"metrics port", 9091, false, true, true},
		{"gRPC port", 50051, false, true, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c := &Config{}
			c.Server.Port, c.Debug.Port, c.Metrics.Port = 50051, 9090, 9091
			c.Debug.Enabled = tt.debugOn
			c.Health.Port = tt.port
			if err := c.validateHealthPort(); (err == nil) != tt.loadOK {
				t.Fatalf("validateHealthPort(%d) = %v, ok want %v", tt.port, err, tt.loadOK)
			}
			if !tt.loadOK {
				return
			}
			if err := c.ValidateHealthPortCollisions(); (err != nil) != tt.collisions {
				t.Fatalf("ValidateHealthPortCollisions(%d) = %v, collision want %v", tt.port, err, tt.collisions)
			}
		})
	}
}

func TestValidateMetricsPort(t *testing.T) {
	base := func() *Config {
		c := &Config{}
		c.Server.Port = 50051
		c.Debug.Enabled = true
		c.Debug.Port = 9090
		return c
	}
	for _, tt := range []struct {
		name       string
		port       int
		debugOn    bool
		loadOK     bool
		collisions bool
	}{
		{"off", 0, true, true, false},
		{"free port", 9091, true, true, false},
		{"negative", -1, true, false, false},
		{"too large", 70000, true, false, false},
		{"debug port while debug runs", 9090, true, true, true},
		{"debug port while debug is off", 9090, false, true, false},
		{"gRPC port", 50051, true, true, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c := base()
			c.Debug.Enabled = tt.debugOn
			c.Metrics.Port = tt.port
			if err := c.validateMetricsPort(); (err == nil) != tt.loadOK {
				t.Fatalf("validateMetricsPort(%d) = %v, ok want %v", tt.port, err, tt.loadOK)
			}
			if !tt.loadOK {
				return
			}
			if err := c.ValidateMetricsPortCollisions(); (err != nil) != tt.collisions {
				t.Fatalf("ValidateMetricsPortCollisions(%d) = %v, collision want %v", tt.port, err, tt.collisions)
			}
		})
	}
}
