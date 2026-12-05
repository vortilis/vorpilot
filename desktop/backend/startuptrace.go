// startuptrace.go — one-shot timestamp probes along the application startup
// path, from process creation to the first frame the user can see.
//
// Why this exists: on Windows the app takes ~10s from double-click to a visible
// window, and every candidate explanation was archaeology over second-grained
// log timestamps. The path from `main()` to the first painted frame crosses four
// layers (OS loader → Go runtime → WebView2 → the Vue bundle) and three of them
// emitted nothing at all. These probes give each layer a boundary you can grep.
//
// Output is one flat line per probe, all sharing the [STARTUP] prefix:
//
//	[STARTUP] B6 before-wails-run +842.113ms abs=2026-08-22T23:12:15.842113+02:00
//
// Deliberately NOT structured logging: this is read by eye and by
// `grep '\[STARTUP\]'`, and it has to interleave with scout's slog output and
// with the frontend's own probes in vorpilot-frontend.log.
//
// BUFFERING IS LOAD-BEARING. Group A fires before InitFileLogging, and a
// GUI-subsystem Windows binary owns no console — its std handles are NULL and
// every write to them is discarded (see the tolerantMultiWriter comment in
// logging.go). Probes are therefore recorded into memory and emitted by
// FlushStartupProbes() once the log file exists. Without that, the two probes
// the whole exercise is about would be the two that never land.
//
// Cost: ~20 probes, once per launch, a timestamp and a string each. There is no
// enable flag on purpose — the absence of this instrumentation is what made the
// original diagnosis guesswork, and a flag that is off by default is the same
// absence with extra steps. In release builds stdio is muted and the lines are
// simply invisible.

package backend

import (
	"fmt"
	"net/http"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
)

const startupTracePrefix = "[STARTUP]"

// startupAssetProbeLimit caps how many asset requests get a line. The boot needs
// a couple of dozen (document, entry chunk, CSS, fonts); everything after that is
// lazy chunks loaded on user navigation, which is not what this file measures.
// The cap is announced when hit — a silent truncation reads as "that was all the
// requests", which is exactly the wrong conclusion to hand the next reader.
const startupAssetProbeLimit = 64

// startupProbe is one recorded moment. `raw` overrides the standard rendering for
// the one probe (A1) whose line has a different shape.
type startupProbe struct {
	id    string
	label string
	at    time.Time
	extra string // appended verbatim after abs=
	raw   string // when set, the entire line after the prefix
}

var startupState struct {
	mu sync.Mutex

	// t0 is the reference for every offset: the first statement of main().
	// Carries a monotonic reading, so offsets are immune to wall-clock
	// granularity (~1-16ms on Windows) and to clock adjustments mid-boot.
	t0 time.Time

	pending    []startupProbe
	live       bool // true once the log destination is usable
	assetCount int
}

// MarkStartupT0 records the reference moment and the two probes that bracket
// everything happening before it. Must be the first statement of main(): package
// init() functions run BEFORE main, so t0 alone cannot see them — that is what
// the OS-reported creation time in A1 is for.
func MarkStartupT0() {
	t0 := time.Now()

	startupState.mu.Lock()
	defer startupState.mu.Unlock()
	startupState.t0 = t0

	created, kernel, user, ok := processTimes()
	if ok {
		// The CPU numbers are the discriminator between the two candidate
		// explanations for a long load: a process that burned CPU was doing
		// work (package init, relocations), a process that burned none was
		// waiting on something else (antivirus scan, cold disk, code signing
		// checks). Without them the interval is just a number.
		startupState.pending = append(startupState.pending, startupProbe{
			raw: fmt.Sprintf("A1 process-created abs=%s (t0 - A1 = %s; cpu-at-t0 kernel=%s user=%s)",
				created.Format(time.RFC3339Nano),
				formatOffset(t0.Sub(created)),
				formatOffset(kernel),
				formatOffset(user)),
		})
	} else {
		startupState.pending = append(startupState.pending, startupProbe{
			raw: "A1 process-created unavailable-on-this-platform",
		})
	}

	startupState.pending = append(startupState.pending, startupProbe{
		id: "A2", label: "main-entered", at: t0,
	})
}

// StartupProbe records one moment on the startup path. Safe to call before the
// log destination exists — see the buffering note in the file header.
func StartupProbe(id, label string) {
	startupProbeExtra(id, label, "")
}

func startupProbeExtra(id, label, extra string) {
	p := startupProbe{id: id, label: label, at: time.Now(), extra: extra}

	startupState.mu.Lock()
	defer startupState.mu.Unlock()
	if startupState.live {
		emitStartupProbe(p, startupState.t0)
		return
	}
	startupState.pending = append(startupState.pending, p)
}

// FlushStartupProbes releases everything buffered so far and switches subsequent
// probes to direct output. Call once, immediately after logging is initialised.
// Idempotent.
func FlushStartupProbes() {
	startupState.mu.Lock()
	defer startupState.mu.Unlock()

	if startupState.live {
		return
	}
	startupState.live = true
	for _, p := range startupState.pending {
		emitStartupProbe(p, startupState.t0)
	}
	startupState.pending = nil
}

// emitStartupProbe writes one line. Caller holds startupState.mu.
//
// Writes to os.Stdout rather than through the `log` package: log prepends its own
// timestamp, which would compete with the timestampWriter used for stderr and
// with the abs= field this line already carries.
func emitStartupProbe(p startupProbe, t0 time.Time) {
	// Trace lines are best effort: a release build has no usable stdout.
	if p.raw != "" {
		_, _ = fmt.Fprintf(os.Stdout, "%s %s\n", startupTracePrefix, p.raw)
		return
	}

	line := fmt.Sprintf("%s %s %s +%s abs=%s",
		startupTracePrefix, p.id, p.label,
		formatOffset(p.at.Sub(t0)),
		p.at.Format(time.RFC3339Nano))
	if p.extra != "" {
		line += " " + p.extra
	}
	_, _ = fmt.Fprintln(os.Stdout, line)
}

// formatOffset renders a duration as milliseconds with microsecond resolution,
// matching the frontend probes so both halves of the trace sort and diff together.
func formatOffset(d time.Duration) string {
	return fmt.Sprintf("%.3fms", float64(d.Nanoseconds())/1e6)
}

// startupFirstCall reports whether this is the first call guarded by flag, so a
// probe on a method that runs many times (ListClusters retries, revalidation)
// fires only for the one call that belongs to startup.
func startupFirstCall(flag *atomic.Bool) bool {
	return flag.CompareAndSwap(false, true)
}

// StartupAssetMiddleware times every asset the WebView pulls out of the embedded
// FS: when the request arrived, how long the handler took, and how big the body
// was. This is the only visibility into the interval between the window being
// created and the document finishing its navigation — five seconds that
// otherwise contain not one log line.
//
// ⚠️ On Windows the handler duration is NOT the delivery cost. The response is
// written into a bytes.Buffer and handed to WebView2 afterwards, by
// responseWriter.Finish(), which marshals onto the UI thread (PutByteContent
// inside invokeSync). A handler that returns in 0ms can still have its bytes
// arrive much later. What exposes that here is the ARRIVAL time of the following
// requests: the browser cannot ask for the next asset until it has the previous
// one.
//
// Pass-through by construction: it calls next.ServeHTTP with the same request and
// the same writer semantics, and only counts bytes on the way out. It never sees
// /wails/runtime.js or /wails/ipc.js — wails resolves those before the middleware
// chain (see AssetServer.ServeHTTP).
func StartupAssetMiddleware() assetserver.Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			arrived := time.Now()
			rec := &startupAssetRecorder{ResponseWriter: w, status: http.StatusOK}

			next.ServeHTTP(rec, r)

			served := time.Since(arrived)

			startupState.mu.Lock()
			startupState.assetCount++
			count := startupState.assetCount
			startupState.mu.Unlock()

			switch {
			case count < startupAssetProbeLimit:
				startupAssetProbe(r.URL.Path, arrived, served, rec)
			case count == startupAssetProbeLimit:
				startupAssetProbe(r.URL.Path, arrived, served, rec)
				StartupProbe("C3", "asset-probe-limit-reached")
			}
		})
	}
}

// startupAssetProbe emits an asset line stamped with the request's ARRIVAL time
// rather than the moment it finished — the arrival is what pins the request into
// the boot timeline; the duration is carried alongside it.
func startupAssetProbe(path string, arrived time.Time, served time.Duration, rec *startupAssetRecorder) {
	p := startupProbe{
		id:    "C3",
		label: "asset " + path,
		at:    arrived,
		extra: fmt.Sprintf("served=%s bytes=%d status=%d", formatOffset(served), rec.written, rec.status),
	}

	startupState.mu.Lock()
	defer startupState.mu.Unlock()
	if startupState.live {
		emitStartupProbe(p, startupState.t0)
		return
	}
	startupState.pending = append(startupState.pending, p)
}

// startupAssetRecorder counts the response body without altering it. Wails calls
// Finish() on its own writer reference, not on this wrapper, so wrapping is
// invisible to the request lifecycle.
type startupAssetRecorder struct {
	http.ResponseWriter
	written int
	status  int
}

func (r *startupAssetRecorder) Write(b []byte) (int, error) {
	n, err := r.ResponseWriter.Write(b)
	r.written += n
	return n, err
}

func (r *startupAssetRecorder) WriteHeader(status int) {
	r.status = status
	r.ResponseWriter.WriteHeader(status)
}
