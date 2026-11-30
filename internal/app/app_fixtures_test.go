// app_fixtures_test.go holds the logger and ClusterManager fixtures shared by
// the App tests.
package app

import (
	"bytes"
	"testing"

	"vortilis.com/vorpilot/internal/config"
	"vortilis.com/vorpilot/internal/kubernetes"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// newTestLogger returns a logger that writes nothing (test isolation).
func newTestLogger(t *testing.T) *logpkg.Logger {
	t.Helper()
	log, err := logpkg.New(&logpkg.Config{
		Level:  logpkg.LevelError,
		Format: "text",
		Output: "/dev/null",
	})
	if err != nil {
		t.Fatalf("create logger: %v", err)
	}
	return log
}

// newTestClusterManager returns a minimal ClusterManager, not started.
func newTestClusterManager(t *testing.T, log *logpkg.Logger, cfg *config.Config) *kubernetes.ClusterManager {
	t.Helper()
	cm, err := kubernetes.NewClusterManager(&cfg.Lifecycle.ClusterManager, log)
	if err != nil {
		t.Fatalf("create cluster manager: %v", err)
	}
	return cm
}

// newIsolatedClusterManager returns a ClusterManager over the test config
// with its own silent logger, stopped and closed when the test ends.
func newIsolatedClusterManager(t *testing.T) *kubernetes.ClusterManager {
	t.Helper()
	log := newTestLogger(t)
	t.Cleanup(func() { _ = log.Close() })
	cm := newTestClusterManager(t, log, loadTestConfig(t))
	t.Cleanup(func() { _ = cm.Stop() })
	return cm
}

// newCapturingLogger returns (buf, log) where buf captures ALL log output from
// log. Wires buf into the underlying logrus instance via GetRawLogger().SetOutput.
//
// pkg/logger.Logger does NOT expose SetOutput directly; GetRawLogger() is the
// canonical API for log capture from outside the package — same pattern as
// pkg/logger/logger_test.go.
func newCapturingLogger(t *testing.T) (*bytes.Buffer, *logpkg.Logger) {
	t.Helper()
	buf := &bytes.Buffer{}
	log, err := logpkg.New(&logpkg.Config{
		Level:  logpkg.LevelInfo,
		Format: "text",
		Output: "stdout", // placeholder — overridden immediately below
	})
	if err != nil {
		t.Fatalf("create logger: %v", err)
	}
	log.GetRawLogger().SetOutput(buf)

	// Smoke assertion: confirm the buffer is wired before tests rely on it.
	log.TypedInfo(logpkg.LogTypeSystem, "newCapturingLogger smoke")
	if buf.Len() == 0 {
		t.Fatalf("newCapturingLogger: log buffer wiring failed (buf.Len()==0 after smoke write)")
	}
	buf.Reset() // discard smoke entry — test reads start clean

	return buf, log
}
