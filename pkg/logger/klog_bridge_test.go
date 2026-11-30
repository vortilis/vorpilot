package logger

import (
	"bytes"
	"errors"
	"os"
	"testing"

	"github.com/go-logr/logr"
	"github.com/sirupsen/logrus"
	"k8s.io/klog/v2"
)

func TestInitKlogBridge(t *testing.T) {
	log := createTestLogger(t)

	// Should not panic
	InitKlogBridge(log)

	// Verify klog now uses our bridge (no direct way to assert,
	// but if SetLogger panicked we'd know)
}

func TestKlogBridgeSinkInfo(t *testing.T) {
	log := createTestLogger(t)
	sink := &klogBridgeSink{logger: log}
	lr := logr.New(sink)

	// Should not panic — routes to Debug level
	lr.Info("test info message")
	lr.Info("message with kv", "key1", "val1", "key2", 42)
}

// captureStderr runs fn and returns what it wrote to os.Stderr.
func captureStderr(t *testing.T, fn func()) string {
	t.Helper()
	oldStderr := os.Stderr
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stderr = w
	fn()
	_ = w.Close()
	os.Stderr = oldStderr
	var buf bytes.Buffer
	_, _ = buf.ReadFrom(r)
	return buf.String()
}

func TestKlogBridgeSinkErrorGoesToTheLoggerOnly(t *testing.T) {
	log, buf := bufferLogger(logrus.InfoLevel)
	lr := logr.New(&klogBridgeSink{logger: log})

	stderr := captureStderr(t, func() {
		lr.Error(errors.New("test error"), "something failed", "url", "https://api:6443")
	})

	if stderr != "" {
		t.Errorf("expected no raw copy on stderr (a collector would see a duplicate without a level), got %q", stderr)
	}
	lines := logLines(t, buf)
	if len(lines) != 1 {
		t.Fatalf("expected one log line, got %q", buf.String())
	}
	entry := lines[0]
	if entry["level"] != "error" || entry["msg"] != "something failed" {
		t.Errorf("expected an error entry 'something failed', got %v", entry)
	}
	if entry["error"] != "test error" || entry["url"] != "https://api:6443" {
		t.Errorf("expected the error and the key/value pairs as fields, got %v", entry)
	}
}

func TestKlogBridgeSinkErrorNilErr(t *testing.T) {
	log, buf := bufferLogger(logrus.InfoLevel)
	logr.New(&klogBridgeSink{logger: log}).Error(nil, "error without cause")

	lines := logLines(t, buf)
	if len(lines) != 1 || lines[0]["msg"] != "error without cause" {
		t.Fatalf("expected one entry 'error without cause', got %q", buf.String())
	}
	if _, ok := lines[0]["error"]; ok {
		t.Errorf("expected no error field for a nil error, got %v", lines[0])
	}
}

func TestKlogBridgeSinkWithName(t *testing.T) {
	log, buf := bufferLogger(logrus.InfoLevel)
	named := logr.New(&klogBridgeSink{logger: log}).WithName("transport").WithName("http2")

	named.Error(errors.New("conn reset"), "connection failed")

	lines := logLines(t, buf)
	if len(lines) != 1 || lines[0]["msg"] != "transport/http2: connection failed" {
		t.Errorf("expected the name hierarchy in the message, got %q", buf.String())
	}
}

func TestKlogBridgeSinkEnabled(t *testing.T) {
	log := createTestLogger(t)
	sink := &klogBridgeSink{logger: log}

	// All levels should be enabled (filtering by Scout logger)
	if !sink.Enabled(0) {
		t.Error("Expected Enabled(0) = true")
	}
	if !sink.Enabled(10) {
		t.Error("Expected Enabled(10) = true")
	}
}

func TestKlogBridgeSinkWithValues(t *testing.T) {
	log := createTestLogger(t)
	sink := &klogBridgeSink{logger: log}

	// WithValues returns self (no-op) — should not panic
	result := sink.WithValues("key", "val")
	if result != sink {
		t.Error("Expected WithValues to return self")
	}
}

func TestKlogIntegration(t *testing.T) {
	log := createTestLogger(t)
	InitKlogBridge(log)

	// Without the bridge klog writes its errors to stderr itself; through it
	// they reach the Scout logger only.
	stderr := captureStderr(t, func() { klog.Error("klog error test") })
	if stderr != "" {
		t.Errorf("expected klog errors to go through the bridge, not to stderr, got %q", stderr)
	}
}

func TestKvToFields(t *testing.T) {
	fields := kvToFields([]any{"key1", "val1", "key2", 42})
	if fields["key1"] != "val1" {
		t.Errorf("Expected key1=val1, got %v", fields["key1"])
	}
	if fields["key2"] != 42 {
		t.Errorf("Expected key2=42, got %v", fields["key2"])
	}
}

func TestKvToFieldsOddLength(t *testing.T) {
	// Odd number of args — last key has no value, should be skipped
	fields := kvToFields([]any{"key1", "val1", "orphan"})
	if len(fields) != 1 {
		t.Errorf("Expected 1 field, got %d", len(fields))
	}
}

func TestKvToFieldsNonStringKey(t *testing.T) {
	fields := kvToFields([]any{123, "val1"})
	if _, ok := fields["123"]; !ok {
		t.Errorf("Expected non-string key to be converted, got: %v", fields)
	}
}

func TestFormatKlogMessage(t *testing.T) {
	if msg := formatKlogMessage(nil, "test"); msg != "test" {
		t.Errorf("Expected 'test', got '%s'", msg)
	}
	if msg := formatKlogMessage([]string{"a", "b"}, "test"); msg != "a/b: test" {
		t.Errorf("Expected 'a/b: test', got '%s'", msg)
	}
}

// createTestLogger creates a Logger for testing (writes to discard).
func createTestLogger(t *testing.T) *Logger {
	t.Helper()
	cfg := &Config{
		Level:  LevelDebug,
		Format: "text",
		Output: "stdout",
	}
	log, err := New(cfg)
	if err != nil {
		t.Fatalf("Failed to create test logger: %v", err)
	}
	return log
}
