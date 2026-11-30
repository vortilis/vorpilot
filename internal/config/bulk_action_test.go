// bulk_action_test.go verifies BulkActionConfig: its defaults, the
// SCOUT_BULK_ACTION_* overrides, and the auto-fixes of Validate.
package config

import "testing"

func TestBulkAction_DefaultsAndEnv(t *testing.T) {
	defaults, err := LoadFrom(EnvSource(mapEnv(nil)))
	if err != nil {
		t.Fatal(err)
	}
	if got := defaults.Lifecycle.BulkAction; got != (BulkActionConfig{Workers: 4, QPS: 30, Burst: 60}) {
		t.Errorf("defaults = %+v, want 4 workers at 30/60", got)
	}

	cfg, err := LoadFrom(EnvSource(mapEnv(map[string]string{
		"SCOUT_BULK_ACTION_WORKERS": "8",
		"SCOUT_BULK_ACTION_QPS":     "50",
		"SCOUT_BULK_ACTION_BURST":   "100",
	})))
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Lifecycle.BulkAction; got != (BulkActionConfig{Workers: 8, QPS: 50, Burst: 100}) {
		t.Errorf("from env = %+v, want 8 workers at 50/100", got)
	}
}

func TestBulkAction_ValidateFixes(t *testing.T) {
	c := BulkActionConfig{Workers: 0, QPS: -1, Burst: 0}
	c.validate()
	if c != (BulkActionConfig{Workers: 4, QPS: 30, Burst: 60}) {
		t.Errorf("zero and negative values = %+v, want the defaults", c)
	}

	c = BulkActionConfig{Workers: 2, QPS: 80, Burst: 10}
	c.validate()
	if c.Burst != 80 {
		t.Errorf("burst below the rate = %d, want raised to 80", c.Burst)
	}
}
