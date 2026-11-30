// load_from_test.go verifies LoadFrom — Load over a given environment: it
// reads only that source, records every variable the loaders ask for, and its
// empty-source result is Defaults. mapEnv is the map-backed source the
// package's tests share.
package config

import "testing"

func mapEnv(values map[string]string) envSource {
	return func(key string) (string, bool) {
		v, ok := values[key]
		return v, ok
	}
}

func TestLoadFrom_ReadsOnlyTheGivenSource(t *testing.T) {
	t.Setenv("SCOUT_LOG_LEVEL", "ERROR")
	asked := map[string]bool{}
	cfg, err := LoadFrom(func(key string) (string, bool) {
		asked[key] = true
		if key == "SCOUT_LOG_LEVEL" {
			return "DEBUG", true
		}
		return "", false
	})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Logger.Level != "DEBUG" {
		t.Errorf("log level = %q, want the given source's DEBUG", cfg.Logger.Level)
	}
	if !asked["SCOUT_LOG_LEVEL"] || !asked["SCOUT_PROCESS_ROLE"] {
		t.Errorf("the loaders' reads were not recorded: %d names", len(asked))
	}
}

func TestLoadFrom_EmptySourceIsDefaults(t *testing.T) {
	defaults, err := Defaults()
	if err != nil {
		t.Fatalf("Defaults must validate: %v", err)
	}
	empty, err := LoadFrom(EnvSource(mapEnv(nil)))
	if err != nil {
		t.Fatal(err)
	}
	if empty.Logger.Level != defaults.Logger.Level || empty.Metrics != defaults.Metrics ||
		empty.Lifecycle.AccessScope != defaults.Lifecycle.AccessScope {
		t.Errorf("LoadFrom(empty) differs from Defaults")
	}
}
