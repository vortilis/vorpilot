// scout.go — the Desktop's embedded Scout: its configuration, its start over
// buffconn and the gRPC clients the Wails bindings call.
package backend

import (
	"context"
	"fmt"
	"log"
	"os"
	"runtime"
	"runtime/debug"
	"sync"
	"sync/atomic"
	"time"

	wailsRuntime "github.com/wailsapp/wails/v2/pkg/runtime"
	"google.golang.org/grpc"
	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/pkg/embedded"
)

// ScoutBackend provides Wails bindings for Scout functionality
// Uses embedded Scout server with buffconn (in-memory gRPC)
type ScoutBackend struct {
	// Context separation: wailsCtx for EventsEmit, serverCtx for Scout lifecycle
	wailsCtx     context.Context    // Set by Wails via SetContext(), used for EventsEmit
	serverCtx    context.Context    // For Scout server lifecycle
	serverCancel context.CancelFunc // To cancel Scout server on shutdown

	scoutApp            *embedded.App
	conn                *grpc.ClientConn
	clusterClient       scoutv1.ClusterServiceClient
	watchClient         scoutv1.WatchServiceClient
	observabilityClient scoutv1.ObservabilityServiceClient
	discoveryClient     scoutv1.DiscoveryServiceClient
	actionClient        scoutv1.ActionServiceClient
	authClient          scoutv1.AuthServiceClient
	sessionClient       scoutv1.SessionServiceClient
	apiClient           scoutv1.ApiServiceClient
	statsClient         scoutv1.StatsServiceClient
	helmClient          scoutv1.HelmServiceClient
	upgradeClient       scoutv1.UpgradeServiceClient

	shutdownOnce sync.Once

	// subs — subscription registry. Sole source of truth for active
	// subscriptions (it replaced the legacy replaceWatcher trio).
	subs *subscriptionRegistry

	// transfers — the file browser's downloads and uploads in flight, by ID,
	// for CancelDownload / CancelUpload (file_transfers.go).
	transfers *transferTable

	// Local shell management (desktop only)
	shellManager *ShellManager

	// cloud — the add-from-cloud wizard (cloud_service.go).
	cloud *cloudService

	// Embedded mode optimizations (set during NewScoutBackend)
	localDownloadEnabled bool // AllowLocalTargetPath — Scout writes to disk, the app gets progress only

	// Guard against duplicate RestartApp invocations. On slow machines
	// the user can click Restart / Reload multiple times in the window
	// between `exec.Command.Start` and `wailsRuntime.Quit` landing,
	// spawning one extra process per click. CompareAndSwap ensures only
	// the first click spawns a new process; subsequent calls return an
	// error and the frontend re-shows the same "Restarting…" state.
	// Never reset once set — the current process is about to die anyway.
	restartInProgress atomic.Bool
}

// NewScoutBackend creates embedded Scout server with buffconn
func NewScoutBackend() (*ScoutBackend, error) {
	cfg := desktopScoutConfig()

	// B4a/B4b — Scout's constructor is the single largest piece of work in
	// main() before Wails takes over. The existing evidence puts it inside one
	// second, but that is an inference from second-grained log timestamps
	// rather than a measurement.
	StartupProbe("B4a", "before-scout-new")
	// The kubeconfig files Scout is about to watch: the wizard's write needs
	// a restart for any other (cloud_selection.go).
	recordWatchedKubeconfigs()
	scoutApp, err := embedded.NewWithConfig(cfg)
	if err != nil {
		return nil, err
	}
	StartupProbe("B4b", "after-scout-new")

	fmt.Printf("[Backend] Scout embedded started with config:\n")
	fmt.Printf("  - Debug server: disabled\n")
	fmt.Printf("  - Informer TTL: %v\n", cfg.Lifecycle.InformerPool.TTL)
	fmt.Printf("  - Aggregator TTL: %v\n", cfg.Lifecycle.AggregatorPool.TTL)

	// Create context for Scout server (separate from Wails context)
	serverCtx, serverCancel := context.WithCancel(context.Background())

	go runEmbeddedScout(serverCtx, scoutApp)

	// Wait for server to start
	time.Sleep(100 * time.Millisecond)

	// Get gRPC connection (in-memory, < 0.1ms latency)
	conn, err := scoutApp.GetClientConn(serverCtx)
	if err != nil {
		serverCancel()
		if shutdownErr := scoutApp.Shutdown(); shutdownErr != nil {
			fmt.Printf("[Backend] embedded Scout shutdown: %v\n", shutdownErr)
		}
		return nil, err
	}

	backend := &ScoutBackend{
		serverCtx:            serverCtx,
		serverCancel:         serverCancel,
		scoutApp:             scoutApp,
		conn:                 conn,
		clusterClient:        scoutv1.NewClusterServiceClient(conn),
		watchClient:          scoutv1.NewWatchServiceClient(conn),
		observabilityClient:  scoutv1.NewObservabilityServiceClient(conn),
		discoveryClient:      scoutv1.NewDiscoveryServiceClient(conn),
		actionClient:         scoutv1.NewActionServiceClient(conn),
		authClient:           scoutv1.NewAuthServiceClient(conn),
		sessionClient:        scoutv1.NewSessionServiceClient(conn),
		apiClient:            scoutv1.NewApiServiceClient(conn),
		statsClient:          scoutv1.NewStatsServiceClient(conn),
		helmClient:           scoutv1.NewHelmServiceClient(conn),
		upgradeClient:        scoutv1.NewUpgradeServiceClient(conn),
		subs:                 newSubscriptionRegistry(),
		transfers:            newTransferTable(),
		shellManager:         NewShellManager(),
		localDownloadEnabled: cfg.Lifecycle.Download.AllowLocalTargetPath,
	}

	backend.cloud = newCloudService(cloudProviders(), kubeconfigEdits, backend.emitEvent)

	// Layer 3: start TTL reaper bound to serverCtx. Exits cleanly
	// on Shutdown when serverCancel fires.
	backend.subs.StartReaper(serverCtx, DefaultReaperTick, DefaultReaperTTL)

	return backend, nil
}

// desktopScoutConfig is the embedded Scout's configuration on Desktop: its
// defaults with the Desktop's logging, pool lifetimes, subscription and bulk
// action limits, cluster validation and local file transfers.
func desktopScoutConfig() *embedded.Config {
	cfg := embedded.DefaultConfig()

	// === Logging ===
	// Release builds (ldflags.sh BUILD_MODE=release) silence Scout's
	// embedded logger entirely — combined with NukeStdio() in main.go this
	// closes the kubeconfig/token/cluster-IP leak surface.
	// Dev/debug builds keep DEBUG/stdout for live diagnostics.
	if IsReleaseMode() {
		// "none" → scout's parseOutput routes to io.Discard (portable silent
		// sentinel). Do NOT pass a literal "/dev/null": parseOutput opens any
		// non-keyword value as a file path, and "/dev/null" is not a valid path
		// on Windows (the null device is "NUL"). The old literal made the
		// embedded release build fail logger init on Windows → NewScoutBackend
		// error → log.Fatal on already-nuked stdout → silent no-launch.
		cfg.Logger.Output = "none"
		cfg.Logger.Level = "ERROR"
	} else {
		cfg.Logger.Output = "stdout"
		cfg.Logger.Level = "DEBUG"
	}

	// === Debug Server: dev and debug builds only ===
	cfg.Debug.Enabled = !IsReleaseMode()

	// === Lifecycle: Shorter TTLs for desktop (faster memory release) ===
	cfg.Lifecycle.InformerPool.TTL = 10 * time.Minute       // Default: 5m
	cfg.Lifecycle.AggregatorPool.TTL = 5 * time.Minute      // Default: 5m
	cfg.Lifecycle.PollerPool.TTL = 5 * time.Minute          // Default: 5m
	cfg.Lifecycle.ClientPool.MaxIdleTime = 30 * time.Minute // Default: 30m
	cfg.Lifecycle.PollerPool.CleanupInterval = 55 * time.Second
	// === Subscription tuning ===
	// cfg.BuffConn.BufferSize = 30 * 1024 * 1024 // 20MB (Default: 10MB)
	cfg.Lifecycle.Subscription.HeartbeatInterval = 30 * time.Second
	cfg.Lifecycle.Subscription.EventBufferSize = 3000 // Default: 1000 (less memory)
	cfg.Lifecycle.Subscription.BufferSize = 500

	cfg.Lifecycle.BulkSync.ChunkSize = 300
	cfg.Lifecycle.BulkSync.MaxChunks = 500

	// === Bulk actions (scale, restart, image, env, label, delete) ===
	// How many targets of one operation run at once and the API requests per
	// second it may send. Set here, not by SCOUT_BULK_ACTION_*: the embedded
	// Scout reads no environment. 30 per second (burst 60) on 4 workers scales
	// 200 Deployments in about 11 s instead of two minutes at client-go's 5.
	cfg.Lifecycle.BulkAction.Workers = 4
	cfg.Lifecycle.BulkAction.QPS = 30
	cfg.Lifecycle.BulkAction.Burst = 60
	// === Cluster validation ===
	cfg.Lifecycle.ClusterManager.ValidationInterval = 60 * time.Second
	// Cap concurrent exec-plugin launches. Not a worker-pool limit: the
	// cheap reachability checks stay fully parallel, only spawning a process queues.
	//
	// A desktop kubeconfig can hold dozens of exec clusters, and the startup pass
	// launches them all at once. Measured on Windows: 25 gke-gcloud-auth-plugin (a
	// Python gcloud wrapper) + 6 aws kept 24-28 live processes for 25 seconds and left
	// the WebView renderer ~1/26 of the CPU — the app window appeared 14 seconds in.
	//
	// Scout's default is 0 (unlimited) so servers are unaffected; this is the desktop
	// value. It cannot be an env var: SCOUT_CLUSTER_* is only read on the standalone
	// path, never in embedded. A hung plugin does NOT hold its slot for its whole life
	// (scout caps the hold), so a few slow logins cannot block the rest.
	//
	// One launch per logical CPU (a hardware thread, where the CPU has them). The
	// width can follow the machine because the plugins that used to make up a
	// storm no longer launch: a cluster whose server does not answer a TCP
	// handshake (a VPN that is down) gets its verdict without its plugin. What
	// remains is plugins for reachable clusters, whose tokens are actually used.
	cfg.Lifecycle.ClusterManager.MaxConcurrentExecLaunches = runtime.NumCPU()
	// Plugins that never prompt (gcloud, aws, …) launch below normal priority when
	// no one is waiting at a prompt, so the app's own window keeps the CPU it
	// needs; anything that may open a browser keeps normal priority.
	cfg.Lifecycle.ClusterManager.LowPriorityExecLaunches = true
	// We say when the first validation pass runs, instead of scout starting it on its
	// own.
	//
	// The launch cap above is not enough on its own: measured on a 4-core Windows box
	// it cut concurrent plugin processes from 24-28 down to 4-12 and the gcloud median
	// from 27.7s to 9.4s, and the window appeared no sooner — 31 plugin startups are a
	// fixed amount of CPU that saturates four cores whether they arrive as a crowd or
	// a queue. The renderer only gets its share if the storm is not running alongside
	// it, and only we know when it has drawn.
	//
	// ⚠️ REQUIRES the frontend to call ForceRevalidate (all clusters) once it has
	// painted — that call is what starts the pass. Without it scout falls back to its
	// periodic tick, so clusters stay unvalidated for a full minute after launch.
	// Do not ship this flag ahead of that call.
	//
	// The cost lands on cluster status: until the pass runs, clusters come from cache
	// and ListClusters reports ValidationInProgress. Exec clusters are still marked
	// UNVERIFIED at startup, so the UI shows "needs sign-in" rather than nothing.
	cfg.Lifecycle.ClusterManager.InitialValidationOnDemand = true
	// A selected kubeconfig file that does not load (a name defined twice, a
	// folder macOS has not let the app read) must not keep the app from
	// opening: the files are chosen again in Settings, inside the app. Scout
	// starts with no clusters, the home page says why (KubeconfigLoadProblem),
	// and a fixed file is picked up by the watcher.
	cfg.Lifecycle.ClusterManager.StartWithUnloadableKubeconfig = true

	// === Licensing: none ===
	// Desktop is free: the embedded Scout builds no license manager (scout's
	// NewEmbedded switches licensing off), so nothing is configured here and the build
	// stamps no licensing secrets. License files older builds left under the user config
	// dir are no longer read.

	// === Upload: enable local file path for embedded mode ===
	cfg.Lifecycle.Upload.AllowLocalFilePath = true

	// === Download: enable local target path for embedded mode ===
	// Scout writes directly to .tmp path provided by the app (no data over gRPC).
	cfg.Lifecycle.Download.AllowLocalTargetPath = true

	return cfg
}

// runEmbeddedScout serves the embedded Scout until ctx ends. An error before
// that is logged: the app has no other place to report it, and without it a
// dead embedded Scout leaves no trace (release builds discard stdout, so this
// reaches debug builds only).
func runEmbeddedScout(ctx context.Context, app *embedded.App) {
	if err := app.Run(ctx); err != nil && ctx.Err() == nil {
		fmt.Printf("[Backend] embedded Scout stopped: %v\n", err)
	}
}

// SetContext is called by Wails during startup
func (b *ScoutBackend) SetContext(ctx context.Context) {
	// Wails context is used for EventsEmit only (not for Scout server)
	b.wailsCtx = ctx
	// A late answer of the login shell (shellenv.go) reaches the page's banner.
	// Registered here, after wailsCtx is set: the state's lock orders this write
	// before the late answer's read of it.
	startupShellEnv.setOnChange(func(status ShellEnvStatus) { b.emitEvent(shellEnvChangedEvent, status) })

	// Initialize shell manager with Wails context for event emission
	if b.shellManager != nil {
		b.shellManager.SetContext(ctx)
	}
}

// Shutdown gracefully stops embedded Scout.
// Safe to call multiple times (uses sync.Once).
//
// Cleanup goes through serverCancel: every registered subscription (logs,
// events, discovery, clusters, resources, exec), every file transfer and the
// TTL reaper goroutine run on contexts derived from serverCtx.
func (b *ScoutBackend) Shutdown() {
	b.shutdownOnce.Do(func() {
		// Close all shell sessions first
		if b.shellManager != nil {
			b.shellManager.CloseAll()
		}

		// Cancel Scout server context BEFORE telling Scout to Shutdown — the
		// reaper goroutine bound to serverCtx exits via ctx.Done(), and any
		// in-flight subscription goroutines unwind through their context
		// cancellation paths.
		if b.serverCancel != nil {
			b.serverCancel()
		}

		// Shutdown Scout app
		if b.scoutApp != nil {
			if err := b.scoutApp.Shutdown(); err != nil {
				fmt.Printf("[Backend] embedded Scout shutdown: %v\n", err)
			}
		}
	})
}

// HeartbeatRequest carries the active per-call subscription set from the
// frontend along with the per-app-boot clientSessionId. JS calls this every
// HEARTBEAT_INTERVAL_MS (5min) from useSubscriptionLifecycle.
type HeartbeatRequest struct {
	ClientSessionID string   `json:"clientSessionId"`
	SubscriptionIDs []string `json:"subscriptionIds"`
}

// Heartbeat — Layer 2 (clientSessionId supersession) + Layer 3
// (subscription TTL refresh). The backend treats this as the authoritative
// liveness signal for the JS-side subscription set; missing heartbeats lead
// to reaper-driven cancellation after DefaultReaperTTL.
//
// Unary IPC by design (no bidirectional gRPC for gRPC-Web parity).
// gRPC-Web deployments do not invoke this method — HTTP/2 owns transport
// lifecycle on that side.
func (b *ScoutBackend) Heartbeat(req HeartbeatRequest) error {
	if req.ClientSessionID == "" {
		return fmt.Errorf("Heartbeat: clientSessionId is required")
	}
	b.subs.OnHeartbeat(req.ClientSessionID, req.SubscriptionIDs)
	return nil
}

// RestartApp spawns a new app process and quits the current one.
// Route is preserved via localStorage on the frontend side.
//
// On Linux AppImage, $APPIMAGE points at the on-disk .AppImage file;
// os.Executable() would resolve to the FUSE mount point
// (/tmp/.mount_vorpilXXXX/AppRun) of the currently-running image. If
// the updater has just swapped the on-disk file with a new version,
// exec'ing the mount path re-runs the OLD binary (the mount is still
// held open). Using $APPIMAGE makes the new process mount + run the
// freshly-installed file. Darwin/Windows don't set $APPIMAGE, so the
// fallback to os.Executable() is a no-op for those.
func (b *ScoutBackend) RestartApp() error {
	// Guard: double-click / racing callers (toast + indicator + Settings
	// page can all point at this binding) must only spawn ONE replacement
	// process. CompareAndSwap returns false on repeat calls; reset only
	// on start-failure paths below, NOT on success (process dying anyway).
	if !b.restartInProgress.CompareAndSwap(false, true) {
		log.Printf("updater/restart: already in progress, ignoring duplicate call")
		return fmt.Errorf("restart already in progress")
	}
	exe, err := restartExecutablePath()
	if err != nil {
		b.restartInProgress.Store(false)
		return fmt.Errorf("failed to resolve executable path: %w", err)
	}
	log.Printf("updater/restart: exec target %s", exe)
	// Platform-specific spawn strategy (see restart_{darwin,linux,
	// windows}.go). macOS routes through `open -n -a <bundle>` so the
	// new NSApplication instance is independent of the parent's
	// LaunchServices/AppKit lifecycle — direct fork+exec on darwin
	// cascade-dies with the parent even with Setsid. Linux direct-
	// execs the AppImage with Setsid; Windows uses
	// CREATE_NEW_PROCESS_GROUP.
	cmd := newRestartCommand(exe, os.Args[1:])
	configureSpawnedProcess(cmd)
	if err := cmd.Start(); err != nil {
		b.restartInProgress.Store(false)
		return fmt.Errorf("failed to start new process: %w", err)
	}
	// Quit sends shutdown signal to Wails event loop; process exits after cleanup
	wailsRuntime.Quit(b.wailsCtx)
	return nil
}

// restartExecutablePath returns the path the restarted process should
// exec. Prefers $APPIMAGE when set (AppImage runtime exports it to the
// absolute path of the .AppImage file on disk); falls back to
// os.Executable() everywhere else. See RestartApp for why this matters
// on Linux.
func restartExecutablePath() (string, error) {
	if runtime.GOOS == "linux" {
		if appimage := os.Getenv("APPIMAGE"); appimage != "" {
			return appimage, nil
		}
	}
	return os.Executable()
}

// MemoryStats returns memory statistics for debugging.
// ActiveWatchers is sourced from the
// subscriptionRegistry; the additional Subscriptions field exposes the
// registry's per-family counters for the Settings → Memory panel.
type MemoryStats struct {
	HeapAllocMB      float64           `json:"heapAllocMB"`
	HeapSysMB        float64           `json:"heapSysMB"`
	HeapObjectsCount uint64            `json:"heapObjectsCount"`
	GoroutineCount   int               `json:"goroutineCount"`
	ActiveWatchers   []string          `json:"activeWatchers"`
	Subscriptions    SubscriptionStats `json:"subscriptions"`
}

// GetMemoryStats returns current memory stats and active subscriptions.
func (b *ScoutBackend) GetMemoryStats() MemoryStats {
	var m runtime.MemStats
	runtime.ReadMemStats(&m)

	subStats := b.subs.Stats()
	// ActiveWatchers is preserved (legacy JSON-stable field name) but now
	// rendered as "{family}:{subId}" strings sourced from the registry — gives
	// a flat list for the existing Settings UI without breaking the JSON shape.
	watcherList := make([]string, 0, subStats.Total)
	b.subs.mu.Lock()
	for subID, info := range b.subs.subs {
		watcherList = append(watcherList, fmt.Sprintf("%s:%s", info.family, subID))
	}
	b.subs.mu.Unlock()

	return MemoryStats{
		HeapAllocMB:      float64(m.HeapAlloc) / 1024 / 1024,
		HeapSysMB:        float64(m.HeapSys) / 1024 / 1024,
		HeapObjectsCount: m.HeapObjects,
		GoroutineCount:   runtime.NumGoroutine(),
		ActiveWatchers:   watcherList,
		Subscriptions:    subStats,
	}
}

// GetSubscriptionStats — observability binding for the
// Settings → Memory panel. Returns the unified registry snapshot.
func (b *ScoutBackend) GetSubscriptionStats() SubscriptionStats {
	return b.subs.Stats()
}

// ForceGC forces garbage collection and returns memory to OS
func (b *ScoutBackend) ForceGC() MemoryStats {
	fmt.Println("[Backend] ForceGC called - running GC and FreeOSMemory")

	// Run GC
	runtime.GC()

	// Return memory to OS
	debug.FreeOSMemory()

	// Return stats after cleanup
	return b.GetMemoryStats()
}

// === Local Shell Methods (Desktop only) ===

// CreateShell creates a new local shell session with kubectl context
func (b *ScoutBackend) CreateShell(req CreateShellRequest) CreateShellResponse {
	if b.shellManager == nil {
		return CreateShellResponse{
			Success: false,
			Error:   "Shell manager not available",
		}
	}
	return b.shellManager.CreateShell(req)
}

// SendShellInput sends input data to shell session
func (b *ScoutBackend) SendShellInput(sessionId string, data []byte) error {
	if b.shellManager == nil {
		return fmt.Errorf("shell manager not available")
	}
	return b.shellManager.SendInput(sessionId, data)
}

// ResizeShell resizes shell terminal
func (b *ScoutBackend) ResizeShell(sessionId string, rows, cols uint16) error {
	if b.shellManager == nil {
		return fmt.Errorf("shell manager not available")
	}
	return b.shellManager.ResizeShell(sessionId, rows, cols)
}

// CloseShell closes shell session and cleans up resources
func (b *ScoutBackend) CloseShell(sessionId string) {
	if b.shellManager != nil {
		b.shellManager.CloseShell(sessionId)
	}
}

// DetectShells returns the local shells available on this machine (resolved paths).
// Desktop/Wails-only binding; the frontend calls it on every OS to populate the
// shell-override selector (it was once Windows-only).
func (b *ScoutBackend) DetectShells() []ShellChoice {
	if b.shellManager == nil {
		return nil
	}
	return b.shellManager.DetectShells()
}

// WriteLog writes a frontend log entry to vorpilot-frontend.log.
// Called by frontend JS console override. No-op when file logging is disabled.
func (b *ScoutBackend) WriteLog(level, message string) {
	WriteFrontendLog(level, message)
}

// GetLogDir returns the log directory path for display in Settings.
// Returns empty string when file logging is disabled.
func (b *ScoutBackend) GetLogDir() string {
	return GetLogDir()
}
