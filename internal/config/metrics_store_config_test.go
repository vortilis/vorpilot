// metrics_store_config_test.go — loading and validation of MetricsStoreConfig.
package config

import (
	"testing"
	"time"
)

func TestMetricsStoreConfig_LoadOverridesDefaults(t *testing.T) {
	cfg := defaultMetricsStoreConfig()
	mapEnv(map[string]string{
		"SCOUT_METRICS_STORE_ENABLED":            "false",
		"SCOUT_METRICS_STORE_CACHE_TTL":          "45s",
		"SCOUT_METRICS_STORE_MAX_RESPONSE_BYTES": "1024",
		"SCOUT_METRICS_STORE_RATE_WINDOW":        "-1m", // not positive: ignored
	}).loadMetricsStoreConfig(&cfg)
	if cfg.Enabled || cfg.CacheTTL != 45*time.Second || cfg.MaxResponseBytes != 1024 || cfg.RateWindow != 5*time.Minute {
		t.Fatalf("got %+v", cfg)
	}
	if err := defaultMetricsStoreConfig().Validate(); err != nil {
		t.Fatalf("defaults must validate: %v", err)
	}
}

func TestMetricsStoreConfig_ValidateRelations(t *testing.T) {
	cases := map[string]func(*MetricsStoreConfig){
		"backoff ceiling below floor": func(c *MetricsStoreConfig) { c.RetryBackoffMax = c.RetryBackoffMin / 2 },
		"query outlasts fill":         func(c *MetricsStoreConfig) { c.QueryTimeout = c.FillTimeout },
		"wait outlasts fill":          func(c *MetricsStoreConfig) { c.DetectWait = c.FillTimeout },
	}
	for name, mutate := range cases {
		cfg := defaultMetricsStoreConfig()
		mutate(&cfg)
		if cfg.Validate() == nil {
			t.Errorf("%s: want an error", name)
		}
	}
}
