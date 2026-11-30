// logging_test.go — pins the fan-out behaviour that keeps debug builds from
// deadlocking on their own output.
//
// The bug these guard against: io.MultiWriter stops at the first destination
// that errors, so a dead std handle both swallowed the log file and killed the
// io.Copy draining the pipe. Windows GUI binaries own no console, so this was
// every launch from Explorer — the app froze before opening a window, leaving
// only the two startup markers on disk.
//
// Deliberately platform-independent: the deadlock was found on Windows but the
// property is not Windows-specific, and a !windows tag would have hidden it.

package backend

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// TestLogDirFor pins where each platform keeps the debug logs: the platform's
// own place for a user's logs, and the temporary directory when that place
// cannot be named.
func TestLogDirFor(t *testing.T) {
	env := func(vars map[string]string) func(string) string {
		return func(name string) string { return vars[name] }
	}
	const home, tmp = "/home/ada", "/tmp"
	cases := []struct {
		name, goos, home string
		vars             map[string]string
		want             string
	}{
		{"macOS", "darwin", home, nil, filepath.Join(home, "Library", "Logs", "VorPilot")},
		{"macOS without a home", "darwin", "", nil, tmp},
		{"Windows", "windows", home, map[string]string{"LOCALAPPDATA": `C:\Users\ada\AppData\Local`, "APPDATA": `C:\Users\ada\AppData\Roaming`},
			filepath.Join(`C:\Users\ada\AppData\Local`, "VorPilot", "logs")},
		{"Windows without LOCALAPPDATA", "windows", home, map[string]string{"APPDATA": `C:\Users\ada\AppData\Roaming`}, tmp},
		{"Linux default", "linux", home, nil, filepath.Join(home, ".local", "state", "VorPilot", "logs")},
		{"Linux XDG_STATE_HOME", "linux", home, map[string]string{"XDG_STATE_HOME": "/srv/state"}, filepath.Join("/srv/state", "VorPilot", "logs")},
		{"Linux relative XDG_STATE_HOME is ignored", "linux", home, map[string]string{"XDG_STATE_HOME": "state"},
			filepath.Join(home, ".local", "state", "VorPilot", "logs")},
		{"Linux without a home", "linux", "", nil, tmp},
	}
	for _, c := range cases {
		if got := logDirFor(c.goos, c.home, env(c.vars), tmp); got != c.want {
			t.Errorf("%s: logDirFor = %q, want %q", c.name, got, c.want)
		}
	}
}

// errWriter fails every write, standing in for a NULL std handle.
type errWriter struct{}

func (errWriter) Write([]byte) (int, error) { return 0, errors.New("destination is dead") }

// syncBuffer is a bytes.Buffer safe to read while a copy goroutine writes.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.Write(p)
}

func (s *syncBuffer) Len() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.Len()
}

// TestTolerantMultiWriterKeepsWritingPastAFailure is the property io.MultiWriter
// lacks: a broken destination must not shadow the ones behind it.
func TestTolerantMultiWriterKeepsWritingPastAFailure(t *testing.T) {
	var good bytes.Buffer
	w := &tolerantMultiWriter{dests: []io.Writer{errWriter{}, &good}}

	n, err := w.Write([]byte("hello"))
	if err != nil {
		t.Fatalf("Write returned %v, want nil — an error here ends the io.Copy draining the pipe", err)
	}
	if n != 5 {
		t.Errorf("Write returned n=%d, want 5", n)
	}
	if got := good.String(); got != "hello" {
		t.Errorf("destination behind the failing one got %q, want %q", got, "hello")
	}
}

// TestTolerantMultiWriterReportsSuccessWithNoDestinations covers the case where
// every handle was rejected: io.Copy must still drain rather than error out.
func TestTolerantMultiWriterReportsSuccessWithNoDestinations(t *testing.T) {
	w := &tolerantMultiWriter{}
	n, err := w.Write([]byte("into the void"))
	if err != nil || n != len("into the void") {
		t.Fatalf("Write = (%d, %v), want (%d, nil)", n, err, len("into the void"))
	}
}

// TestUsableStdio checks the cheap pre-filter that keeps dead handles out of the
// fan-out. A closed file stands in for the NULL handle Go wraps on Windows.
func TestUsableStdio(t *testing.T) {
	if usableStdio(nil) {
		t.Error("usableStdio(nil) = true, want false")
	}

	live, err := os.CreateTemp(t.TempDir(), "usable")
	if err != nil {
		t.Fatalf("CreateTemp: %v", err)
	}
	if !usableStdio(live) {
		t.Error("usableStdio(open file) = false, want true")
	}

	live.Close()
	if usableStdio(live) {
		t.Error("usableStdio(closed file) = true, want false")
	}
}

// TestFanoutDropsDeadHandle pins the pre-filter: a handle that cannot be
// stat'd never reaches the destination set.
func TestFanoutDropsDeadHandle(t *testing.T) {
	dead, err := os.CreateTemp(t.TempDir(), "dead")
	if err != nil {
		t.Fatalf("CreateTemp: %v", err)
	}
	dead.Close()

	var logFile bytes.Buffer
	if got := len(fanout(dead, &logFile).dests); got != 1 {
		t.Errorf("fanout kept %d destinations, want 1 (the log file alone)", got)
	}
	if got := len(fanout(os.Stdout, &logFile).dests); got != 2 {
		t.Errorf("fanout kept %d destinations, want 2 (a live handle must survive)", got)
	}
}

// TestCopyGoroutineSurvivesDeadHandle is the regression test proper. It
// reproduces the launch shape — pipe in, failing destination plus a log file out
// — and writes far more than any pipe buffer holds. Before the fix the reader
// died on the first write and this blocked forever.
//
// The failing destination is injected directly rather than through fanout: a
// handle that is already dead gets filtered out, so routing it through fanout
// would test the filter and let a reintroduced io.MultiWriter pass unnoticed.
// Destinations also die AFTER the filter has run in real life — a full disk, an
// unplugged volume — and that is the case only the writer itself can survive.
func TestCopyGoroutineSurvivesDeadHandle(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("Pipe: %v", err)
	}
	defer r.Close()

	logFile := &syncBuffer{}
	copyDone := make(chan struct{})
	go func() {
		defer close(copyDone)
		_, _ = io.Copy(&tolerantMultiWriter{dests: []io.Writer{errWriter{}, logFile}}, r)
	}()

	// 1 MiB — orders of magnitude past any platform's pipe buffer, so a dead
	// reader cannot be mistaken for a merely slow one.
	const payload = 1 << 20
	writeDone := make(chan error, 1)
	go func() {
		_, err := w.Write(bytes.Repeat([]byte("x"), payload))
		w.Close()
		writeDone <- err
	}()

	select {
	case err := <-writeDone:
		if err != nil {
			t.Fatalf("write to pipe failed: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("write to the pipe blocked — the copy goroutine died and nothing is draining it")
	}

	select {
	case <-copyDone:
	case <-time.After(10 * time.Second):
		t.Fatal("copy goroutine did not finish after the pipe closed")
	}

	if got := logFile.Len(); got != payload {
		t.Errorf("log file received %d bytes, want %d — output was lost with the handle", got, payload)
	}
}
