// expose_test.go contains unit tests for CollectExposedFields.
// Tests use local helper structs with controlled tag combinations
// to isolate behavior from the real Config struct.
package config

import (
	"reflect"
	"testing"
	"time"
)

// TestCollectExposedFields_Basic verifies that the real Config struct with
// ProcessRole tagged expose:"true" returns the correct key/value pair.
func TestCollectExposedFields_Basic(t *testing.T) {
	result := CollectExposedFields(&Config{ProcessRole: "main"})

	if val := result["SCOUT_PROCESS_ROLE"]; val != "main" {
		t.Errorf("SCOUT_PROCESS_ROLE = %q, want main (all: %v)", val, result)
	}
}

// TestDebugImage_ReachesTheUI verifies that the administrator's debug image is
// read from the environment and served to the web UI, and is empty when unset.
func TestDebugImage_ReachesTheUI(t *testing.T) {
	for _, want := range []string{"registry.local/tools:1", ""} {
		cfg, err := LoadFrom(func(key string) (string, bool) {
			if key != "SCOUT_DEBUG_IMAGE" || want == "" {
				return "", false
			}
			return want, true
		})
		if err != nil {
			t.Fatal(err)
		}
		if got, exposed := CollectExposedFields(cfg)["SCOUT_DEBUG_IMAGE"]; !exposed || got != want {
			t.Errorf("exposed %q (%v), want %q", got, exposed, want)
		}
	}
}

// TestCollectExposedFields_NilConfig verifies nil config returns empty map.
func TestCollectExposedFields_NilConfig(t *testing.T) {
	result := CollectExposedFields(nil)
	if result == nil {
		t.Fatal("expected non-nil map for nil config")
	}
	if len(result) != 0 {
		t.Errorf("expected empty map, got %d entries", len(result))
	}
}

// --- Helper structs for isolated tests ---

type noExposedFields struct {
	Name string `json:"name"`
	Port int    `json:"port"`
}

type withDuration struct {
	Timeout time.Duration `json:"timeout" env:"SCOUT_TIMEOUT" expose:"true"`
}

type withBool struct {
	Enabled bool `json:"enabled" env:"SCOUT_ENABLED" expose:"true"`
}

type withInt struct {
	MaxItems int `json:"max_items" env:"SCOUT_MAX_ITEMS" expose:"true"`
}

type missingEnvTag struct {
	Value string `json:"value" expose:"true"`
}

type inner struct {
	Nested string `json:"nested" env:"SCOUT_NESTED" expose:"true"`
}

type outer struct {
	Inner inner  `json:"inner"`
	Top   string `json:"top" env:"SCOUT_TOP" expose:"true"`
}

type multipleExposed struct {
	Alpha string       `json:"alpha" env:"SCOUT_ALPHA" expose:"true"`
	Beta  int          `json:"beta" env:"SCOUT_BETA" expose:"true"`
	Inner withDuration `json:"inner"`
	Skip  string       `json:"skip"`
}

// collect is a test helper that calls the internal collectFields function
// with a helper struct value.
func collect(v interface{}) map[string]string {
	rv := reflect.ValueOf(v)
	return collectFields(rv.Type(), rv)
}

// TestCollectExposedFields_NoExposedFields verifies a struct with no expose tags
// returns an empty (not nil) map.
func TestCollectExposedFields_NoExposedFields(t *testing.T) {
	result := collect(noExposedFields{Name: "test", Port: 8080})
	if result == nil {
		t.Fatal("expected non-nil map")
	}
	if len(result) != 0 {
		t.Errorf("expected empty map, got %d entries", len(result))
	}
}

// TestCollectExposedFields_NestedStruct verifies exposed fields inside
// nested structs are found by recursive traversal.
func TestCollectExposedFields_NestedStruct(t *testing.T) {
	result := collect(outer{
		Inner: inner{Nested: "deep-value"},
		Top:   "top-value",
	})

	if len(result) != 2 {
		t.Fatalf("expected 2 entries, got %d: %v", len(result), result)
	}
	if result["SCOUT_NESTED"] != "deep-value" {
		t.Errorf("SCOUT_NESTED: expected 'deep-value', got %q", result["SCOUT_NESTED"])
	}
	if result["SCOUT_TOP"] != "top-value" {
		t.Errorf("SCOUT_TOP: expected 'top-value', got %q", result["SCOUT_TOP"])
	}
}

// TestCollectExposedFields_DurationFormat verifies time.Duration fields
// are formatted using Duration.String() (e.g., "30s").
func TestCollectExposedFields_DurationFormat(t *testing.T) {
	result := collect(withDuration{Timeout: 30 * time.Second})

	val, ok := result["SCOUT_TIMEOUT"]
	if !ok {
		t.Fatal("expected SCOUT_TIMEOUT key")
	}
	if val != "30s" {
		t.Errorf("expected '30s', got %q", val)
	}
}

// TestCollectExposedFields_BoolFormat verifies bool fields are formatted
// as "true" or "false".
func TestCollectExposedFields_BoolFormat(t *testing.T) {
	result := collect(withBool{Enabled: true})
	if result["SCOUT_ENABLED"] != "true" {
		t.Errorf("expected 'true', got %q", result["SCOUT_ENABLED"])
	}

	result2 := collect(withBool{Enabled: false})
	if result2["SCOUT_ENABLED"] != "false" {
		t.Errorf("expected 'false', got %q", result2["SCOUT_ENABLED"])
	}
}

// TestCollectExposedFields_IntFormat verifies int fields are formatted
// as decimal strings.
func TestCollectExposedFields_IntFormat(t *testing.T) {
	result := collect(withInt{MaxItems: 42})

	val, ok := result["SCOUT_MAX_ITEMS"]
	if !ok {
		t.Fatal("expected SCOUT_MAX_ITEMS key")
	}
	if val != "42" {
		t.Errorf("expected '42', got %q", val)
	}
}

// TestCollectExposedFields_MissingEnvTag verifies that a field with
// expose:"true" but no env tag is silently skipped.
func TestCollectExposedFields_MissingEnvTag(t *testing.T) {
	result := collect(missingEnvTag{Value: "should-not-appear"})

	if len(result) != 0 {
		t.Errorf("expected empty map for missing env tag, got %d: %v", len(result), result)
	}
}

// TestCollectExposedFields_MultipleTags verifies multiple exposed fields
// across nested structs are all collected.
func TestCollectExposedFields_MultipleTags(t *testing.T) {
	result := collect(multipleExposed{
		Alpha: "a-val",
		Beta:  99,
		Inner: withDuration{Timeout: 5 * time.Minute},
		Skip:  "invisible",
	})

	if len(result) != 3 {
		t.Fatalf("expected 3 entries, got %d: %v", len(result), result)
	}
	if result["SCOUT_ALPHA"] != "a-val" {
		t.Errorf("SCOUT_ALPHA: expected 'a-val', got %q", result["SCOUT_ALPHA"])
	}
	if result["SCOUT_BETA"] != "99" {
		t.Errorf("SCOUT_BETA: expected '99', got %q", result["SCOUT_BETA"])
	}
	if result["SCOUT_TIMEOUT"] != "5m0s" {
		t.Errorf("SCOUT_TIMEOUT: expected '5m0s', got %q", result["SCOUT_TIMEOUT"])
	}
}
