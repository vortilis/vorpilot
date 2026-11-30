// Package debug - server_pprof.go
//
// pprof profiling endpoints mirroring net/http/pprof but registered on the
// DebugServer's gorilla/mux router (not DefaultServeMux):
//
//	/debug/pprof/             — HTML index with links
//	/debug/pprof/cmdline      — command line invocation
//	/debug/pprof/profile      — CPU profile (seconds= query, default 30)
//	/debug/pprof/symbol       — symbol lookup stub
//	/debug/pprof/trace        — execution trace (seconds= query, default 1)
//	/debug/pprof/goroutine    — goroutine profile (debug= query)
//	/debug/pprof/heap         — heap profile
//	/debug/pprof/threadcreate — thread creation profile
//	/debug/pprof/block        — blocking profile
//	/debug/pprof/mutex        — mutex contention profile
//
// handlePprofProfile is serialized via cpuProfileMutex (held in DebugServer)
// — concurrent requests receive 409 Conflict rather than crashing the
// runtime's single-profiler invariant.
package debug

import (
	"fmt"
	"net/http"
	"runtime"
	"runtime/pprof"
	"runtime/trace"
	"strconv"
	"time"
)

// handlePprofIndex handles the pprof index page.
func (ds *DebugServer) handlePprofIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/debug/pprof/" {
		http.NotFound(w, r)
		return
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = fmt.Fprintf(w, `<html>
<head>
<title>Scout pprof</title>
</head>
<body>
<h1>Scout Profiling</h1>
<p>Profiles:</p>
<table>
<tr><td><a href="goroutine?debug=1">goroutine</a></td><td>%d</td></tr>
<tr><td><a href="heap?debug=1">heap</a></td><td>%d</td></tr>
<tr><td><a href="threadcreate?debug=1">threadcreate</a></td><td>%d</td></tr>
<tr><td><a href="block?debug=1">block</a></td><td>%d</td></tr>
<tr><td><a href="mutex?debug=1">mutex</a></td><td>%d</td></tr>
</table>
<p>Debug:</p>
<table>
<tr><td><a href="profile">profile</a></td><td>CPU profile (30s default)</td></tr>
<tr><td><a href="trace?seconds=5">trace</a></td><td>execution trace (5s default)</td></tr>
<tr><td><a href="cmdline">cmdline</a></td><td>command line invocation</td></tr>
</table>
</body>
</html>
`,
		runtime.NumGoroutine(),
		runtime.MemProfileRate,
		runtime.GOMAXPROCS(0),
		runtime.GOMAXPROCS(0),
		runtime.GOMAXPROCS(0),
	)
}

// handlePprofCmdline handles /debug/pprof/cmdline.
func (ds *DebugServer) handlePprofCmdline(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = fmt.Fprintf(w, "scout\x00")
}

// handlePprofProfile handles /debug/pprof/profile.
func (ds *DebugServer) handlePprofProfile(w http.ResponseWriter, r *http.Request) {
	sec, err := strconv.ParseInt(r.FormValue("seconds"), 10, 64)
	if sec <= 0 || err != nil {
		sec = 30
	}

	// Use the mutex to prevent concurrent profiling
	if !ds.cpuProfileMutex.TryLock() {
		http.Error(w, "CPU profiling is currently in use by another request. Please try again later.", http.StatusConflict)
		return
	}
	defer ds.cpuProfileMutex.Unlock()

	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", `attachment; filename="profile"`)
	w.Header().Set("X-Content-Type-Options", "nosniff")

	// It is now safe to start profiling
	if err := pprof.StartCPUProfile(w); err != nil {
		http.Error(w, fmt.Sprintf("Could not enable CPU profiling: %s", err), http.StatusInternalServerError)
		return
	}

	// Profile for the requested time
	time.Sleep(time.Duration(sec) * time.Second)
	pprof.StopCPUProfile()
}

// handlePprofSymbol handles /debug/pprof/symbol.
func (ds *DebugServer) handlePprofSymbol(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	// Basic implementation - return an empty answer
	_, _ = fmt.Fprintf(w, "num_symbols: 0\n")
}

// handlePprofTrace handles /debug/pprof/trace.
func (ds *DebugServer) handlePprofTrace(w http.ResponseWriter, r *http.Request) {
	sec, err := strconv.ParseFloat(r.FormValue("seconds"), 64)
	if sec <= 0 || err != nil {
		sec = 1
	}

	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", `attachment; filename="trace"`)

	if err := trace.Start(w); err != nil {
		http.Error(w, fmt.Sprintf("Could not enable tracing: %s", err), http.StatusInternalServerError)
		return
	}
	time.Sleep(time.Duration(sec * float64(time.Second)))
	trace.Stop()
}

// handlePprofGoroutine handles /debug/pprof/goroutine.
func (ds *DebugServer) handlePprofGoroutine(w http.ResponseWriter, r *http.Request) {
	debug, _ := strconv.Atoi(r.FormValue("debug"))
	p := pprof.Lookup("goroutine")
	if p == nil {
		http.Error(w, "Unknown profile", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_ = p.WriteTo(w, debug)
}

// handlePprofHeap handles /debug/pprof/heap.
func (ds *DebugServer) handlePprofHeap(w http.ResponseWriter, r *http.Request) {
	debug, _ := strconv.Atoi(r.FormValue("debug"))
	p := pprof.Lookup("heap")
	if p == nil {
		http.Error(w, "Unknown profile", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_ = p.WriteTo(w, debug)
}

// handlePprofThreadCreate handles /debug/pprof/threadcreate.
func (ds *DebugServer) handlePprofThreadCreate(w http.ResponseWriter, r *http.Request) {
	debug, _ := strconv.Atoi(r.FormValue("debug"))
	p := pprof.Lookup("threadcreate")
	if p == nil {
		http.Error(w, "Unknown profile", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_ = p.WriteTo(w, debug)
}

// handlePprofBlock handles /debug/pprof/block.
func (ds *DebugServer) handlePprofBlock(w http.ResponseWriter, r *http.Request) {
	debug, _ := strconv.Atoi(r.FormValue("debug"))
	p := pprof.Lookup("block")
	if p == nil {
		http.Error(w, "Unknown profile", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_ = p.WriteTo(w, debug)
}

// handlePprofMutex handles /debug/pprof/mutex.
func (ds *DebugServer) handlePprofMutex(w http.ResponseWriter, r *http.Request) {
	debug, _ := strconv.Atoi(r.FormValue("debug"))
	p := pprof.Lookup("mutex")
	if p == nil {
		http.Error(w, "Unknown profile", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_ = p.WriteTo(w, debug)
}
