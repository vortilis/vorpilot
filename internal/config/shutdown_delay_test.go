// shutdown_delay_test.go — SCOUT_SHUTDOWN_DELAY: 0 by default (shutdown starts
// at once), a duration when set, and a negative value is refused at load.
package config

import (
	"testing"
	"time"
)

func TestShutdownDelay(t *testing.T) {
	for _, tt := range []struct {
		name   string
		value  string
		want   time.Duration
		loadOK bool
	}{
		{"unset", "", 0, true},
		{"set", "5s", 5 * time.Second, true},
		{"zero", "0s", 0, true},
		{"negative", "-1s", 0, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cfg, err := loadFrom(func(name string) (string, bool) {
				if name == "SCOUT_SHUTDOWN_DELAY" && tt.value != "" {
					return tt.value, true
				}
				return "", false
			})
			if (err == nil) != tt.loadOK {
				t.Fatalf("load with SCOUT_SHUTDOWN_DELAY=%q: err = %v, ok want %v", tt.value, err, tt.loadOK)
			}
			if err == nil && cfg.Server.ShutdownDelay != tt.want {
				t.Fatalf("ShutdownDelay = %v, want %v", cfg.Server.ShutdownDelay, tt.want)
			}
		})
	}
}
