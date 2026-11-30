// app_run_test.go covers drainBeforeShutdown: the extension's handover runs
// first, then the process keeps serving for SCOUT_SHUTDOWN_DELAY, and a second
// signal or the context ends that wait early; and the whole run, where only a
// signal (not the embedded context) leads to the handover.
package app

import (
	"context"
	"net"
	"os"
	"slices"
	"syscall"
	"testing"
	"time"

	"vortilis.com/vorpilot/internal/config"
)

func drainTestApp(t *testing.T, delay time.Duration) (*App, *recordingRuntime) {
	t.Helper()
	runtime := &recordingRuntime{}
	cfg := &config.Config{Server: config.ServerConfig{ShutdownDelay: delay}}
	return &App{config: cfg, logger: newTestLogger(t), extension: runtime}, runtime
}

func TestDrainBeforeShutdown_HandsOverThenServesForTheDelay(t *testing.T) {
	application, runtime := drainTestApp(t, 150*time.Millisecond)
	started := time.Now()
	application.drainBeforeShutdown(context.Background(), make(chan os.Signal))
	if elapsed := time.Since(started); elapsed < 150*time.Millisecond {
		t.Fatalf("returned after %v, before the 150ms shutdown delay", elapsed)
	}
	if !slices.Equal(runtime.calls, []string{"begin-shutdown"}) {
		t.Fatalf("extension calls = %v, want [begin-shutdown]", runtime.calls)
	}
}

func TestDrainBeforeShutdown_WithoutDelayReturnsAtOnce(t *testing.T) {
	application, runtime := drainTestApp(t, 0)
	started := time.Now()
	application.drainBeforeShutdown(context.Background(), make(chan os.Signal))
	if elapsed := time.Since(started); elapsed > time.Second {
		t.Fatalf("returned after %v with no shutdown delay", elapsed)
	}
	if !slices.Equal(runtime.calls, []string{"begin-shutdown"}) {
		t.Fatalf("extension calls = %v, want [begin-shutdown]", runtime.calls)
	}
}

func TestDrainBeforeShutdown_SecondSignalOrContextEndsTheWait(t *testing.T) {
	t.Run("second signal", func(t *testing.T) {
		application, _ := drainTestApp(t, time.Hour)
		signals := make(chan os.Signal, 1)
		signals <- syscall.SIGTERM
		assertReturnsSoon(t, func() { application.drainBeforeShutdown(context.Background(), signals) })
	})
	t.Run("context", func(t *testing.T) {
		application, _ := drainTestApp(t, time.Hour)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		assertReturnsSoon(t, func() { application.drainBeforeShutdown(ctx, make(chan os.Signal)) })
	})
}

func TestDrainBeforeShutdown_FreeCoreWithoutExtension(t *testing.T) {
	application := &App{config: &config.Config{}, logger: newTestLogger(t)}
	assertReturnsSoon(t, func() { application.drainBeforeShutdown(context.Background(), make(chan os.Signal)) })
}

// The whole run: on a shutdown signal the extension hands over while the
// caller's context still lives, and Run returns only after the delay; the
// context-driven run (embedded) never hands over.
func TestRunWithSignals_HandsOverOnTheSignalOnly(t *testing.T) {
	t.Run("signal", func(t *testing.T) {
		application, runtime := runTestApp(t, 200*time.Millisecond)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		signals := make(chan os.Signal, 1)
		runDone := make(chan error, 1)
		go func() { runDone <- application.runWithSignals(ctx, signals) }()
		waitForListener(t, application.config.Server.Address())

		signals <- syscall.SIGTERM
		sent := time.Now()
		waitRun(t, runDone)
		if elapsed := time.Since(sent); elapsed < 200*time.Millisecond {
			t.Fatalf("Run returned %v after the signal, before the 200ms shutdown delay", elapsed)
		}
		if ctx.Err() != nil {
			t.Fatal("the caller's context ended before Run returned")
		}
		if !slices.Equal(runtime.calls, []string{"start", "begin-shutdown"}) {
			t.Fatalf("extension calls = %v, want [start begin-shutdown]", runtime.calls)
		}
	})
	t.Run("context", func(t *testing.T) {
		application, runtime := runTestApp(t, time.Hour)
		ctx, cancel := context.WithCancel(context.Background())
		runDone := make(chan error, 1)
		go func() { runDone <- application.RunWithContext(ctx) }()
		waitForListener(t, application.config.Server.Address())

		cancel()
		waitRun(t, runDone)
		if !slices.Equal(runtime.calls, []string{"start"}) {
			t.Fatalf("extension calls = %v, want [start] (no handover without a signal)", runtime.calls)
		}
	})
}

// runTestApp is a standalone App with a recording extension (it starts
// ClusterManager itself, so no cluster is needed) on a free local port.
func runTestApp(t *testing.T, delay time.Duration) (*App, *recordingRuntime) {
	t.Helper()
	runtime := &recordingRuntime{}
	ext := &recordingExtension{instance: &recordingInstance{runtime: runtime, startsCluster: true}}
	cfg := loadTestConfig(t)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	cfg.Server.Host, cfg.Server.Port = "127.0.0.1", listener.Addr().(*net.TCPAddr).Port
	_ = listener.Close()
	cfg.Server.ShutdownDelay = delay
	application, err := NewWithConfigAndExtension(cfg, newIsolatedClusterManager(t), ext)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = application.Shutdown() })
	return application, runtime
}

func waitForListener(t *testing.T, address string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		conn, err := net.DialTimeout("tcp", address, 100*time.Millisecond)
		if err == nil {
			_ = conn.Close()
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the gRPC server never listened on %s: %v", address, err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func waitRun(t *testing.T, runDone <-chan error) {
	t.Helper()
	select {
	case err := <-runDone:
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not return")
	}
}

func assertReturnsSoon(t *testing.T, fn func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		fn()
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("drainBeforeShutdown did not return")
	}
}
