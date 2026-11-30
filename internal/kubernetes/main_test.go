// main_test.go — package-level goleak gate for the kubernetes package. Proves the eager exec-auth resolver + Scout 401-RT + token injector do
// NOT spawn leaked goroutines (the eager path must reuse the engine's ctx-killable
// launch plumbing + the fork connTracker, not start new long-lived goroutines).
//
// IgnoreCurrent snapshots goroutines already running at startup (test framework /
// package init). Known long-lived background goroutines started by ClusterManager
// lifecycle tests and third-party libs are ignored by top-function so a sibling
// test's intentionally-backgrounded worker does not fail the eager-resolver leak gate.
package kubernetes

import (
	"testing"

	"go.uber.org/goleak"
)

func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m,
		goleak.IgnoreCurrent(),
		// klog / glog flush daemon (started lazily by client-go logging).
		goleak.IgnoreTopFunction("k8s.io/klog/v2.(*loggingT).flushDaemon"),
		goleak.IgnoreTopFunction("k8s.io/klog/v2.(*flushDaemon).run"),
		// fsnotify inotify reader (kubeconfig file watcher in CM lifecycle tests).
		goleak.IgnoreTopFunction("github.com/fsnotify/fsnotify.(*Watcher).readEvents"),
		// The abandoned-plugin OS-reaper's daily ticker goroutine, started
		// at NewClusterManager. It is a CM-lifecycle background goroutine (same class
		// as fsnotify above) that CM.Stop() tears down deterministically — its own
		// Stop()/goleak contract is proven by execauth.TestReaper_StopExitsGoroutine.
		// CM-construction tests here that never call Stop() leave it running; ignore by
		// top-function so it does not fail the eager-resolver leak gate.
		goleak.IgnoreTopFunction("vortilis.com/vorpilot/internal/kubernetes/execauth.(*ExecReaper).Start.func1"),
		// net/http idle-conn reaper + transport readLoop/writeLoop from any
		// transport built during a test (bounded; reaped on idle timeout).
		goleak.IgnoreTopFunction("net/http.(*persistConn).readLoop"),
		goleak.IgnoreTopFunction("net/http.(*persistConn).writeLoop"),
		goleak.IgnoreTopFunction("internal/poll.runtime_pollWait"),
	)
}
