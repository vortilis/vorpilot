// expose.go provides reflection-based collection of config fields tagged
// with expose:"true". Used to pre-compute the map served by GetConfig RPC.
// Runs once at startup -- the result is an immutable map[string]string.
package config

import (
	"fmt"
	"reflect"
	"strconv"
	"time"
)

// CollectExposedFields walks the Config struct recursively and collects fields
// tagged with expose:"true". Keys are taken from the env:"SCOUT_..." tag.
// Fields without an env tag are silently skipped (expose without env = no key).
// The returned map is intended to be cached at startup and served as-is.
func CollectExposedFields(cfg *Config) map[string]string {
	if cfg == nil {
		return map[string]string{}
	}
	return collectFields(reflect.TypeOf(*cfg), reflect.ValueOf(*cfg))
}

// collectFields recursively walks a struct type/value and extracts exposed fields.
func collectFields(t reflect.Type, v reflect.Value) map[string]string {
	result := make(map[string]string)

	for i := 0; i < t.NumField(); i++ {
		field := t.Field(i)
		val := v.Field(i)

		// Skip unexported fields
		if !field.IsExported() {
			continue
		}

		// Dereference pointer if needed
		fieldType := field.Type
		fieldVal := val
		if fieldType.Kind() == reflect.Pointer {
			if fieldVal.IsNil() {
				continue
			}
			fieldType = fieldType.Elem()
			fieldVal = fieldVal.Elem()
		}

		// Recurse into nested structs (but not time.Duration which is int64)
		if fieldType.Kind() == reflect.Struct && fieldType != reflect.TypeOf(time.Duration(0)) && fieldType != reflect.TypeOf(time.Time{}) {
			for k, v := range collectFields(fieldType, fieldVal) {
				result[k] = v
			}
			continue
		}

		// Check for expose:"true" tag
		exposeTag := field.Tag.Get("expose")
		if exposeTag != "true" {
			continue
		}

		// Get env tag for key
		envTag := field.Tag.Get("env")
		if envTag == "" {
			continue
		}

		// Format value as string
		result[envTag] = formatValue(fieldVal)
	}

	return result
}

// formatValue converts a reflect.Value to its string representation.
func formatValue(v reflect.Value) string {
	// Handle time.Duration (underlying type is int64)
	if v.Type() == reflect.TypeOf(time.Duration(0)) {
		return time.Duration(v.Int()).String()
	}

	switch v.Kind() {
	case reflect.String:
		return v.String()
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return strconv.FormatInt(v.Int(), 10)
	case reflect.Bool:
		return strconv.FormatBool(v.Bool())
	default:
		return fmt.Sprintf("%v", v.Interface())
	}
}
