// exec_reaper.go — daily OS-reaper for ABANDONED Scout exec-plugin processes.
// A backstop, NOT the in-flight kill path: the engine's 300s
// deadline handles a slow-but-live interactive login; this janitor sweeps
// HOURS-OLD orphans (a plugin whose user abandoned the login, or an orphan left
// by a Scout restart — found via the durable env marker SCOUT_EXEC_REAPER_MARKER,
// since the in-memory liveLaunches registry is lost across a restart).
//
// Desktop/embedded-only effect: on a server
// (pod-SA / Silent class) no interactive plugin orphans exist, so the
// marker-keyed scan finds nothing and the sweep is a no-op. The reaper does NOT
// design any server behaviour.
//
// Boundary (N4): the reaper kills strictly the plugin process-SUBTREE
// (process-group on Unix, ppid-tree on Windows) rooted at the marked plugin pid —
// NEVER the user's detached browser (open/xdg-open detaches into a new session,
// outside the subtree). Threshold floor > 300s: a young marked process (an
// in-flight login) MUST survive.
//
// Per-OS enumeration + tree-kill live in the build-tagged siblings
// (exec_reaper_unix.go, exec_reaper_windows.go); this file is OS-agnostic
// orchestration only, so the core is unit-testable with a fake clock.
package execauth

import (
	"context"
	"strconv"
	"time"

	"vortilis.com/vorpilot/pkg/logger"
)

// reaperClock is the injectable clock seam (real time vs a fake clock in tests).
type reaperClock interface {
	Now() time.Time
}

type realClock struct{}

func (realClock) Now() time.Time { return time.Now() }

// markedProc is the OS-agnostic shape the per-OS enumerators return: a live
// process carrying SCOUT_EXEC_REAPER_MARKER, with its start time (for the age
// threshold comparison).
type markedProc struct {
	pid     int
	started time.Time
}

// ExecReaper periodically kills marked exec-plugin process-subtrees older than the
// configured threshold. One per Engine. Lifecycle: newExecReaper → Start(ctx) →
// Stop(). All durations come from the env knobs, never hardcoded.
type ExecReaper struct {
	interval  time.Duration
	threshold time.Duration
	marker    string // the SCOUT_EXEC_REAPER_MARKER value this instance tags launches with
	clock     reaperClock
	log       TypedLogger

	cancel context.CancelFunc
	done   chan struct{}
}

// newExecReaper builds a reaper bound to one engine-instance marker. interval +
// threshold are read ONCE from the env knobs (ReaperInterval / ReaperThreshold).
// log is the engine's TypedLogger (nil falls back to a no-op so a marker-emitting
// path never panics).
func newExecReaper(marker string, log TypedLogger) *ExecReaper {
	if log == nil {
		log = noopLogger{}
	}
	return &ExecReaper{
		interval:  ReaperInterval(),
		threshold: ReaperThreshold(),
		marker:    marker,
		clock:     realClock{},
		log:       log,
		done:      make(chan struct{}),
	}
}

// Start launches the daily ticker goroutine. Cancellation of parent OR Stop()
// terminates it. Safe to call once. The first scan fires after one interval (not
// immediately) — an orphan is hours-old by definition, so there is no urgency at
// startup, and deferring avoids a scan during process warm-up.
func (r *ExecReaper) Start(parent context.Context) {
	if r == nil {
		return
	}
	ctx, cancel := context.WithCancel(parent)
	r.cancel = cancel
	go func() {
		defer close(r.done)
		t := time.NewTicker(r.interval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return // clean exit on teardown — no goroutine leak
			case <-t.C:
				r.sweep(ctx)
			}
		}
	}()
}

// Stop cancels the ticker goroutine and blocks until it exits (goleak-clean).
// Idempotent + nil-safe: a never-Start()ed or already-Stop()ped reaper is a no-op.
func (r *ExecReaper) Stop() {
	if r == nil || r.cancel == nil {
		return
	}
	r.cancel()
	<-r.done
}

// sweep enumerates marked descendants and tree-kills the abandoned ones (older
// than threshold). Enumeration + tree-kill are per-OS (build-tagged); this is pure
// orchestration so the core stays OS-agnostic and testable with a fake clock.
func (r *ExecReaper) sweep(_ context.Context) {
	procs := enumerateMarkedDescendants(r.marker) // per-OS (exec_reaper_{unix,windows}.go)
	now := r.clock.Now()
	killed := 0
	for _, p := range procs {
		if now.Sub(p.started) < r.threshold {
			continue // young (possibly in-flight login) — never reap
		}
		if err := killProcessTree(p.pid); err != nil {
			r.log.TypedError(logger.LogTypeAuth,
				"execauth reaper: failed to kill abandoned plugin tree pid="+strconv.Itoa(p.pid)+": "+err.Error())
			continue
		}
		killed++
		r.log.TypedInfo(logger.LogTypeAuth,
			"execauth reaper: killed abandoned exec-plugin subtree pid="+strconv.Itoa(p.pid)+
				" (age>"+r.threshold.String()+")")
	}
	if killed > 0 {
		r.log.TypedInfo(logger.LogTypeSystem,
			"execauth reaper: swept "+strconv.Itoa(killed)+" abandoned exec-plugin subtree(s)")
	}
}
