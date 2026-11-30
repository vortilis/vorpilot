package kubernetes

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// mockRoundTripper is a test double for http.RoundTripper.
type mockRoundTripper struct {
	resp *http.Response
	err  error
}

func (m *mockRoundTripper) RoundTrip(_ *http.Request) (*http.Response, error) {
	return m.resp, m.err
}

func TestContextualTransportSuccess(t *testing.T) {
	log := createTestLogger(t)
	expectedResp := &http.Response{StatusCode: 200}

	transport := NewContextualTransport(
		&mockRoundTripper{resp: expectedResp, err: nil},
		"test-cluster",
		log,
	)

	req, _ := http.NewRequest("GET", "https://api.test:6443/api/v1/pods", nil)
	resp, err := transport.RoundTrip(req)

	if err != nil {
		t.Fatalf("Expected no error, got: %v", err)
	}
	if resp != expectedResp {
		t.Error("Expected response to pass through unchanged")
	}
}

func TestContextualTransportErrorIsLoggedOnceWithItsCluster(t *testing.T) {
	for _, tc := range []struct{ method, cluster, url, err string }{
		{"GET", "prod-01", "https://api.prod-01:6443/api/v1/pods", "connection refused"},
		{"POST", "staging-02", "https://api.staging:6443/api/v1/namespaces", "timeout"},
	} {
		t.Run(tc.method, func(t *testing.T) {
			log, logFile := jsonFileLogger(t)
			expectedErr := errors.New(tc.err)
			transport := NewContextualTransport(&mockRoundTripper{err: expectedErr}, tc.cluster, log)
			req, _ := http.NewRequest(tc.method, tc.url, nil)

			var resp *http.Response
			var err error
			stderr := captureStderr(t, func() { resp, err = transport.RoundTrip(req) })

			if err != expectedErr || resp != nil {
				t.Fatalf("expected the original error and no response, got %v, %v", resp, err)
			}
			if stderr != "" {
				t.Errorf("expected no raw copy on stderr (a collector would see a duplicate without a level), got %q", stderr)
			}
			entries := readEntries(t, logFile)
			if len(entries) != 1 {
				t.Fatalf("expected one log entry, got %d", len(entries))
			}
			entry := entries[0]
			for key, want := range map[string]string{
				"level": "error", "cluster_id": tc.cluster, "method": tc.method, "url": tc.url, "error": tc.err,
			} {
				if entry[key] != want {
					t.Errorf("%s: got %v, want %q", key, entry[key], want)
				}
			}
		})
	}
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

// jsonFileLogger is a JSON logger at DEBUG writing into a temporary file.
func jsonFileLogger(t *testing.T) (*logpkg.Logger, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "scout.log")
	log, err := logpkg.New(&logpkg.Config{Level: logpkg.LevelDebug, Format: "json", Output: path})
	if err != nil {
		t.Fatalf("Failed to create test logger: %v", err)
	}
	t.Cleanup(func() { _ = log.Close() })
	return log, path
}

// readEntries decodes the JSON lines of a log file.
func readEntries(t *testing.T, path string) []map[string]any {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var entries []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if line == "" {
			continue
		}
		var entry map[string]any
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatalf("not a JSON log line: %q: %v", line, err)
		}
		entries = append(entries, entry)
	}
	return entries
}

// createTestLogger creates a Logger for testing.
func createTestLogger(t *testing.T) *logpkg.Logger {
	t.Helper()
	cfg := &logpkg.Config{
		Level:  logpkg.LevelDebug,
		Format: "text",
		Output: "stdout",
	}
	log, err := logpkg.New(cfg)
	if err != nil {
		t.Fatalf("Failed to create test logger: %v", err)
	}
	return log
}
