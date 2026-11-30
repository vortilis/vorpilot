// logger_test.go — the Scout logger: configuration (levels, formats, outputs),
// context fields and the typed and gRPC log helpers.
package logger

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/sirupsen/logrus"
)

func TestNew(t *testing.T) {
	tests := []struct {
		name        string
		config      *Config
		expectError bool
	}{
		{
			name:        "Default config",
			config:      DefaultConfig(),
			expectError: false,
		},
		{
			name:        "Nil config",
			config:      nil,
			expectError: false,
		},
		{
			name: "Custom config with JSON format",
			config: &Config{
				Level:     LevelDebug,
				Format:    "json",
				Output:    "stdout",
				Component: "test-component",
			},
			expectError: false,
		},
		{
			name: "Custom config with text format",
			config: &Config{
				Level:     LevelWarn,
				Format:    "text",
				Output:    "stderr",
				Component: "test-component",
			},
			expectError: false,
		},
		{
			name: "Invalid log level",
			config: &Config{
				Level:     "INVALID",
				Format:    "json",
				Output:    "stdout",
				Component: "test",
			},
			expectError: true,
		},
		{
			name: "Invalid format",
			config: &Config{
				Level:     LevelInfo,
				Format:    "invalid",
				Output:    "stdout",
				Component: "test",
			},
			expectError: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			logger, err := New(tt.config)

			if tt.expectError {
				if err == nil {
					t.Error("Expected error but got none")
				}
				if logger != nil {
					t.Error("Expected nil logger for error case")
				}
			} else {
				if err != nil {
					t.Errorf("Unexpected error: %v", err)
				}
				if logger == nil {
					t.Error("Expected non-nil logger")
				}
			}
		})
	}
}

func TestDefaultConfig(t *testing.T) {
	config := DefaultConfig()

	if config.Level != LevelInfo {
		t.Errorf("Expected default level %s, got %s", LevelInfo, config.Level)
	}

	if config.Format != "json" {
		t.Errorf("Expected default format json, got %s", config.Format)
	}

	if config.Output != "stdout" {
		t.Errorf("Expected default output stdout, got %s", config.Output)
	}

	if config.Component != "scout" {
		t.Errorf("Expected default component scout, got %s", config.Component)
	}
}

func TestParseLogLevel(t *testing.T) {
	tests := []struct {
		name        string
		level       LogLevel
		expected    logrus.Level
		expectError bool
	}{
		{"Debug level", LevelDebug, logrus.DebugLevel, false},
		{"Info level", LevelInfo, logrus.InfoLevel, false},
		{"Warn level", LevelWarn, logrus.WarnLevel, false},
		{"Error level", LevelError, logrus.ErrorLevel, false},
		{"Invalid level", "INVALID", logrus.InfoLevel, true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			level, err := parseLogLevel(tt.level)

			if tt.expectError {
				if err == nil {
					t.Error("Expected error but got none")
				}
			} else {
				if err != nil {
					t.Errorf("Unexpected error: %v", err)
				}
				if level != tt.expected {
					t.Errorf("Expected level %v, got %v", tt.expected, level)
				}
			}
		})
	}
}

func TestLogger_BasicLogging(t *testing.T) {
	// Create a buffer to capture the output
	var buf bytes.Buffer

	// Create a logger with the buffer
	loggerInstance := logrus.New()
	loggerInstance.SetOutput(&buf)
	loggerInstance.SetFormatter(&logrus.JSONFormatter{
		TimestampFormat: time.RFC3339Nano,
		FieldMap: logrus.FieldMap{
			logrus.FieldKeyTime:  "timestamp",
			logrus.FieldKeyLevel: "level",
			logrus.FieldKeyMsg:   "message",
		},
	})
	loggerInstance.SetLevel(logrus.DebugLevel) // Set the debug level

	logger := &Logger{
		logger:    loggerInstance,
		component: "test",
	}

	tests := []struct {
		name    string
		logFunc func()
		level   string
		message string
	}{
		{
			name:    "Debug message",
			logFunc: func() { logger.TypedDebug(LogTypeSystem, "debug message") },
			level:   "debug",
			message: "debug message",
		},
		{
			name:    "Info message",
			logFunc: func() { logger.TypedInfo(LogTypeSystem, "info message") },
			level:   "info",
			message: "info message",
		},
		{
			name:    "Warn message",
			logFunc: func() { logger.TypedWarn(LogTypeSystem, "warn message") },
			level:   "warning",
			message: "warn message",
		},
		{
			name:    "Error message",
			logFunc: func() { logger.TypedError(LogTypeSystem, "error message") },
			level:   "error",
			message: "error message",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			buf.Reset()
			tt.logFunc()

			var logEntry map[string]interface{}
			if err := json.Unmarshal(buf.Bytes(), &logEntry); err != nil {
				t.Fatalf("Failed to parse JSON log: %v", err)
			}

			if logEntry["level"] != tt.level {
				t.Errorf("Expected level %s, got %v", tt.level, logEntry["level"])
			}

			if logEntry["message"] != tt.message {
				t.Errorf("Expected message %s, got %v", tt.message, logEntry["message"])
			}

			if logEntry["component"] != "test" {
				t.Errorf("Expected component test, got %v", logEntry["component"])
			}
		})
	}
}

func TestLogger_FormattedLogging(t *testing.T) {
	var buf bytes.Buffer

	loggerInstance := logrus.New()
	loggerInstance.SetOutput(&buf)
	loggerInstance.SetFormatter(&logrus.JSONFormatter{
		TimestampFormat: time.RFC3339Nano,
		FieldMap: logrus.FieldMap{
			logrus.FieldKeyTime:  "timestamp",
			logrus.FieldKeyLevel: "level",
			logrus.FieldKeyMsg:   "message",
		},
	})
	loggerInstance.SetLevel(logrus.DebugLevel)

	logger := &Logger{
		logger:    loggerInstance,
		component: "test",
	}

	logger.TypedInfof(LogTypeSystem, "formatted message with %s and %d", "string", 42)

	var logEntry map[string]interface{}
	if err := json.Unmarshal(buf.Bytes(), &logEntry); err != nil {
		t.Fatalf("Failed to parse JSON log: %v", err)
	}

	expectedMessage := "formatted message with string and 42"
	if logEntry["message"] != expectedMessage {
		t.Errorf("Expected message %s, got %v", expectedMessage, logEntry["message"])
	}
}

func TestLogger_WithContext(t *testing.T) {
	var buf bytes.Buffer

	loggerInstance := logrus.New()
	loggerInstance.SetOutput(&buf)
	loggerInstance.SetFormatter(&logrus.JSONFormatter{})

	logger := &Logger{
		logger:    loggerInstance,
		component: "test",
	}

	// Create a context with a trace ID
	ctx := context.WithValue(context.Background(), TraceIDKey, "test-trace-123")
	ctx = context.WithValue(ctx, ServiceKey, "test-service")
	ctx = context.WithValue(ctx, MethodKey, "test-method")

	entry := logger.WithContext(ctx)
	entry.Info("test message")

	var logEntry map[string]interface{}
	if err := json.Unmarshal(buf.Bytes(), &logEntry); err != nil {
		t.Fatalf("Failed to parse JSON log: %v", err)
	}

	if logEntry["trace_id"] != "test-trace-123" {
		t.Errorf("Expected trace_id test-trace-123, got %v", logEntry["trace_id"])
	}

	if logEntry["service"] != "test-service" {
		t.Errorf("Expected service test-service, got %v", logEntry["service"])
	}

	if logEntry["method"] != "test-method" {
		t.Errorf("Expected method test-method, got %v", logEntry["method"])
	}

	if logEntry["component"] != "test" {
		t.Errorf("Expected component test, got %v", logEntry["component"])
	}
}

func TestLogger_WithFields(t *testing.T) {
	var buf bytes.Buffer

	loggerInstance := logrus.New()
	loggerInstance.SetOutput(&buf)
	loggerInstance.SetFormatter(&logrus.JSONFormatter{})

	logger := &Logger{
		logger:    loggerInstance,
		component: "test",
	}

	fields := logrus.Fields{
		"key1": "value1",
		"key2": 123,
		"key3": true,
	}

	entry := logger.WithFields(fields)
	entry.Info("test message")

	var logEntry map[string]interface{}
	if err := json.Unmarshal(buf.Bytes(), &logEntry); err != nil {
		t.Fatalf("Failed to parse JSON log: %v", err)
	}

	if logEntry["key1"] != "value1" {
		t.Errorf("Expected key1 value1, got %v", logEntry["key1"])
	}

	// JSON numbers are parsed as float64
	if logEntry["key2"] != float64(123) {
		t.Errorf("Expected key2 123, got %v", logEntry["key2"])
	}

	if logEntry["key3"] != true {
		t.Errorf("Expected key3 true, got %v", logEntry["key3"])
	}
}

func TestLogger_SetGetLevel(t *testing.T) {
	logger, err := New(DefaultConfig())
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}

	tests := []LogLevel{LevelDebug, LevelInfo, LevelWarn, LevelError}

	for _, level := range tests {
		t.Run(string(level), func(t *testing.T) {
			err := logger.SetLevel(level)
			if err != nil {
				t.Errorf("Failed to set level: %v", err)
			}

			if logger.GetLevel() != level {
				t.Errorf("Expected level %s, got %s", level, logger.GetLevel())
			}
		})
	}

	// Test invalid level
	err = logger.SetLevel("INVALID")
	if err == nil {
		t.Error("Expected error for invalid level")
	}
}

func TestLogger_GRPCLogging(t *testing.T) {
	var buf bytes.Buffer

	loggerInstance := logrus.New()
	loggerInstance.SetOutput(&buf)
	loggerInstance.SetFormatter(&logrus.JSONFormatter{})
	// Requests and responses log at DEBUG (middleware_test.go covers the levels).
	loggerInstance.SetLevel(logrus.DebugLevel)

	logger := &Logger{
		logger:    loggerInstance,
		component: "test",
	}

	ctx := context.WithValue(context.Background(), TraceIDKey, "trace-123")

	t.Run("LogGRPCRequest", func(t *testing.T) {
		buf.Reset()
		logger.LogGRPCRequest(ctx, "/test.Service/Method", map[string]string{"key": "value"})

		var logEntry map[string]interface{}
		if err := json.Unmarshal(buf.Bytes(), &logEntry); err != nil {
			t.Fatalf("Failed to parse JSON log: %v", err)
		}

		if logEntry["grpc.method"] != "/test.Service/Method" {
			t.Errorf("Expected method /test.Service/Method, got %v", logEntry["grpc.method"])
		}

		if logEntry["grpc.type"] != "request" {
			t.Errorf("Expected type request, got %v", logEntry["grpc.type"])
		}
	})

	t.Run("LogGRPCResponse", func(t *testing.T) {
		buf.Reset()
		duration := time.Millisecond * 100
		logger.LogGRPCResponse(ctx, "/test.Service/Method", "response", duration)

		var logEntry map[string]interface{}
		if err := json.Unmarshal(buf.Bytes(), &logEntry); err != nil {
			t.Fatalf("Failed to parse JSON log: %v", err)
		}

		if logEntry["grpc.duration"] != duration.String() {
			t.Errorf("Expected duration %s, got %v", duration.String(), logEntry["grpc.duration"])
		}
	})

	t.Run("LogGRPCError", func(t *testing.T) {
		buf.Reset()
		err := errors.New("test error")
		duration := time.Millisecond * 50
		logger.LogGRPCError(ctx, "/test.Service/Method", err, duration)

		var logEntry map[string]interface{}
		if err := json.Unmarshal(buf.Bytes(), &logEntry); err != nil {
			t.Fatalf("Failed to parse JSON log: %v", err)
		}

		if logEntry["grpc.type"] != "error" {
			t.Errorf("Expected type error, got %v", logEntry["grpc.type"])
		}

		if logEntry["error"] != "test error" {
			t.Errorf("Expected error 'test error', got %v", logEntry["error"])
		}
	})
}

func TestLogger_KubernetesAPILogging(t *testing.T) {
	var buf bytes.Buffer

	loggerInstance := logrus.New()
	loggerInstance.SetOutput(&buf)
	loggerInstance.SetFormatter(&logrus.JSONFormatter{})

	logger := &Logger{
		logger:    loggerInstance,
		component: "test",
	}

	ctx := context.WithValue(context.Background(), TraceIDKey, "trace-123")

	t.Run("Successful API call", func(t *testing.T) {
		buf.Reset()
		duration := time.Millisecond * 200
		logger.LogKubernetesAPI(ctx, "GET", "pods", "default", "test-pod", duration, nil)

		var logEntry map[string]interface{}
		if err := json.Unmarshal(buf.Bytes(), &logEntry); err != nil {
			t.Fatalf("Failed to parse JSON log: %v", err)
		}

		if logEntry["k8s.operation"] != "GET" {
			t.Errorf("Expected operation GET, got %v", logEntry["k8s.operation"])
		}

		if logEntry["k8s.resource"] != "pods" {
			t.Errorf("Expected resource pods, got %v", logEntry["k8s.resource"])
		}

		if logEntry["level"] != "info" {
			t.Errorf("Expected level info, got %v", logEntry["level"])
		}
	})

	t.Run("Failed API call", func(t *testing.T) {
		buf.Reset()
		duration := time.Millisecond * 100
		err := errors.New("API error")
		logger.LogKubernetesAPI(ctx, "GET", "pods", "default", "test-pod", duration, err)

		var logEntry map[string]interface{}
		if err := json.Unmarshal(buf.Bytes(), &logEntry); err != nil {
			t.Fatalf("Failed to parse JSON log: %v", err)
		}

		if logEntry["level"] != "error" {
			t.Errorf("Expected level error, got %v", logEntry["level"])
		}

		if logEntry["error"] != "API error" {
			t.Errorf("Expected error 'API error', got %v", logEntry["error"])
		}
	})
}

func TestParseOutput(t *testing.T) {
	tests := []struct {
		name        string
		output      string
		expectError bool
	}{
		{"stdout", "stdout", false},
		{"stderr", "stderr", false},
		{"invalid file path", "/invalid/path/that/does/not/exist", true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			writer, err := parseOutput(tt.output)

			if tt.expectError {
				if err == nil {
					t.Error("Expected error but got none")
				}
				if writer != nil && tt.output != "stdout" && tt.output != "stderr" {
					t.Error("Expected nil writer for error case")
				}
			} else {
				if err != nil {
					t.Errorf("Unexpected error: %v", err)
				}
				if writer == nil {
					t.Error("Expected non-nil writer")
				}

				// Check that the writer is correct
				switch tt.output {
				case "stdout":
					if writer != os.Stdout {
						t.Error("Expected stdout writer")
					}
				case "stderr":
					if writer != os.Stderr {
						t.Error("Expected stderr writer")
					}
				}
			}
		})
	}
}

func TestLogger_Close(t *testing.T) {
	logger, err := New(DefaultConfig())
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}

	// Close must not return an error for stdout/stderr
	err = logger.Close()
	if err != nil {
		t.Errorf("Unexpected error on close: %v", err)
	}
}

func TestLogger_GetRawLogger(t *testing.T) {
	logger, err := New(DefaultConfig())
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}

	rawLogger := logger.GetRawLogger()
	if rawLogger == nil {
		t.Error("Expected non-nil raw logger")
	}

	if rawLogger != logger.logger {
		t.Error("Raw logger should be the same as internal logger")
	}
}
