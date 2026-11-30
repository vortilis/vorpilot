// Package config provides configuration management for the system's components.
package config

import (
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"time"
)

// envSource reads one environment variable: its value and whether it is set.
// Every loader takes it as a parameter instead of calling os.Getenv, so the same
// code builds the process config (os.LookupEnv), the Scout defaults (emptyEnv,
// see Defaults) and a config from any given source (LoadFrom — a recording
// source lists every name the loaders read). There is no package-level source
// to swap: loading never races with a reader.
type envSource func(string) (string, bool)

// processEnv is the real environment of the process.
func processEnv() envSource { return os.LookupEnv }

// emptyEnv is an environment with nothing set: loading from it yields the
// defaults of every section.
func emptyEnv(string) (string, bool) { return "", false }

// EnvSource is an environment given from outside the package: the source
// LoadFrom runs the core's loaders over, and the environment of a section an
// extension loads itself with the reads the core's loaders use — a
// malformed value is an error, not a silent default, and a recording source
// still lists every name the section reads. Unlike envSource it is exported
// with methods, which keeps the core's own loaders on their unexported
// helpers.
type EnvSource func(string) (string, bool)

// ProcessEnv is the real environment of the process.
func ProcessEnv() EnvSource { return os.LookupEnv }

// String is the variable's value, defaultValue when it is unset or empty.
func (e EnvSource) String(key, defaultValue string) string {
	return envSource(e).getEnv(key, defaultValue)
}

// Int parses an integer; unset or empty gives defaultValue.
func (e EnvSource) Int(key string, defaultValue int) (int, error) {
	return envSource(e).strictEnvInt(key, defaultValue)
}

// Duration parses a Go duration; unset or empty gives defaultValue.
func (e EnvSource) Duration(key string, defaultValue time.Duration) (time.Duration, error) {
	return envSource(e).strictEnvDuration(key, defaultValue)
}

// Bool parses a boolean; unset or empty gives defaultValue.
func (e EnvSource) Bool(key string, defaultValue bool) (bool, error) {
	return envSource(e).strictEnvBool(key, defaultValue)
}

// Helper functions for loading environment variables with a fallback to default values.
// Used in all config files (config.go, lifecycle.go, ...)
// for consistent loading of ENV variables.

// value returns the variable's value, empty when unset.
func (env envSource) value(key string) string {
	v, _ := env(key)
	return v
}

// getEnv returns the environment variable or the default value.
func (env envSource) getEnv(key, defaultValue string) string {
	if value := env.value(key); value != "" {
		return value
	}
	return defaultValue
}

// getEnvInt returns an integer environment variable.
func (env envSource) getEnvInt(key string, defaultValue int) int {
	if value := env.value(key); value != "" {
		if intValue, err := strconv.Atoi(value); err == nil {
			return intValue
		}
	}
	return defaultValue
}

// getEnvDuration returns an environment variable as a duration.
func (env envSource) getEnvDuration(key string, defaultValue time.Duration) time.Duration {
	if value := env.value(key); value != "" {
		if duration, err := time.ParseDuration(value); err == nil {
			return duration
		}
	}
	return defaultValue
}

// getEnvBool returns a boolean environment variable.
func (env envSource) getEnvBool(key string, defaultValue bool) bool {
	if value := env.value(key); value != "" {
		if boolValue, err := strconv.ParseBool(value); err == nil {
			return boolValue
		}
	}
	return defaultValue
}

// ValidateHostPort is validateHostPort for an extension's sections.
func ValidateHostPort(key, value string) error { return validateHostPort(key, value) }

// validateHostPort accepts host:port with a port in 1..65535, never a URL; key
// names the variable in the error.
func validateHostPort(key, value string) error {
	if strings.Contains(value, "://") {
		return fmt.Errorf("%s must be host:port, not a URL", key)
	}
	host, port, err := net.SplitHostPort(value)
	if err != nil || strings.TrimSpace(host) == "" || strings.TrimSpace(port) == "" {
		return fmt.Errorf("%s must be a valid host:port", key)
	}
	parsedPort, err := strconv.Atoi(port)
	if err != nil || parsedPort < 1 || parsedPort > 65535 {
		return fmt.Errorf("%s port must be between 1 and 65535", key)
	}
	return nil
}

// The strict variants: a malformed value is an error naming the variable, for
// the sections an extension loads itself (through EnvSource).

func (env envSource) strictEnvInt(key string, defaultValue int) (int, error) {
	raw, ok := env(key)
	if !ok || raw == "" {
		return defaultValue, nil
	}
	value, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("%s must be an integer", key)
	}
	return value, nil
}

func (env envSource) strictEnvDuration(key string, defaultValue time.Duration) (time.Duration, error) {
	raw, ok := env(key)
	if !ok || raw == "" {
		return defaultValue, nil
	}
	value, err := time.ParseDuration(raw)
	if err != nil {
		return 0, fmt.Errorf("%s must be a duration", key)
	}
	return value, nil
}

func (env envSource) strictEnvBool(key string, defaultValue bool) (bool, error) {
	raw, ok := env(key)
	if !ok || raw == "" {
		return defaultValue, nil
	}
	value, err := strconv.ParseBool(raw)
	if err != nil {
		return false, fmt.Errorf("%s must be a boolean", key)
	}
	return value, nil
}
