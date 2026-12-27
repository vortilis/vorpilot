package main

import (
	"context"
	_ "embed"
	"log"
	"runtime"

	"vortilis.com/vorpilot/desktop/backend"
	"vortilis.com/vorpilot/desktop/backend/updater"
	"vortilis.com/vorpilot/frontend"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/options/linux"
	"github.com/wailsapp/wails/v2/pkg/options/mac"
	wailsRuntime "github.com/wailsapp/wails/v2/pkg/runtime"

	// OIDC auth provider for Kubernetes.
	// Without this import the app fails when working with OIDC clusters:
	// "no Auth Provider found for name \"oidc\""
	_ "k8s.io/client-go/plugin/pkg/client/auth/oidc"
)

// updateRepo is the GitHub release repository the updater polls, stamped via
// -ldflags "-X main.updateRepo=owner/repo" (the Makefile's UPDATE_REPO) by the
// official release build. The repository is public and the updater reads it
// anonymously (no token is embedded); only releases signed with the embedded
// release key install. Empty (the default: any build from source) means updates
// are off, so a build of your own is never replaced by an official one.
var updateRepo = ""

// appIcon is the PNG source the window manager uses for the Linux
// titlebar / taskbar / Alt-Tab switcher. darwin and windows embed
// their icons through the packaging layer (Info.plist bundle resource
// on macOS, rc .ico on Windows); Linux needs it passed as bytes to
// wails via linux.Options{Icon: ...}. Without this, GTK falls back to
// a generic window-wireframe placeholder.
//
//go:embed build/appicon.png
var appIcon []byte

// debugBuild is set via -ldflags "-X main.debugBuild=true" (`make desktop-debug`).
// When "true", file logging is enabled (stdout/stderr redirected to log files).
var debugBuild string

// releaseBuild is set via -ldflags "-X main.releaseBuild=true" by every release
// build (desktop/build/ldflags.sh BUILD_MODE=release: `make desktop` and any
// container build of another platform). When "true", stdout/stderr are
// redirected to /dev/null at both Go-level and OS-level (fd dup2/dup3 on
// unix, SetStdHandle on Windows) and Scout's embedded logger is set to
// ERROR/dev-null. Prevents leakage of kubeconfig content, tokens, cluster
// IPs, and namespace names to terminals, macOS Console.app, or journald.
var releaseBuild string

// version is stamped via -ldflags "-X main.version=$(VERSION)" by the
// Makefile, from the vX.Y.Z git tag. Default "dev" applies when running `wails build` without ldflags
// or during `wails dev` hot-reload.
var version = "dev"

func main() {

	//debug.SetMemoryLimit(100 * 1024 * 1024)

	// Startup trace reference point. MUST be the first statement:
	// everything below is measured as an offset from it, and the OS-reported
	// creation time captured here is the only way to see the interval BEFORE
	// this line (loader, antivirus scan, Go runtime bring-up, package init()).
	// Buffered until FlushStartupProbes() below — see backend/startuptrace.go.
	backend.MarkStartupT0()

	// Release-mode stdio mute must run before any output. Goes first so
	// even file-logging init failures (below) cannot leak through stderr
	// in a release build. We deliberately ignore NukeStdio's error: at
	// this point stderr may already be torn down, and there is no UI to
	// surface the failure to.
	if releaseBuild == "true" {
		backend.SetReleaseMode(true)
		_ = backend.NukeStdio()
	}

	// File logging must init before ANY output (captures all stdout/stderr).
	// Mutually exclusive with releaseBuild — debug builds are for diagnostics,
	// release builds are for end users. ldflags.sh enforces single-mode at
	// build time, so both being "true" simultaneously is impossible.
	if debugBuild == "true" {
		if err := backend.InitFileLogging(true); err != nil {
			// Fall back to stderr (not yet redirected on error)
			log.Printf("Warning: file logging init failed: %v", err)
		}
	}

	// B1 — first moment anything can be written durably. The flush releases the
	// buffered A-group probes in order; from here probes go straight out.
	backend.StartupProbe("B1", "logging-ready")
	backend.FlushStartupProbes()

	// The user's login-shell environment: PATH in the terminal's order, so exec
	// plugins and tools in /opt/homebrew, ~/.local/bin, the gcloud SDK, asdf or
	// mise shims are found by an app opened from the Finder or the Dock, and
	// the cloud variables of the add-from-cloud wizard. Before Scout is built:
	// Scout looks plugins up in this process's PATH. Waits at most 5 s for an
	// interactive shell, then 2 s for a login one; a later answer is taken in
	// the background. See backend/shellenv.go.
	backend.ReadShellEnv()
	// B2 — spawning a login shell is a macOS/Linux cost; on Windows this returns
	// immediately (shellenv.go). The probe is what proves that rather than
	// assuming it.
	backend.StartupProbe("B2", "after-shell-env")

	// Load persistent app configuration and apply kubeconfig override (if any).
	// Must run before NewScoutBackend() so Scout picks up the correct $KUBECONFIG.
	cfg := backend.LoadAppConfig()
	backend.ApplyKubeconfig(cfg.KubeconfigPaths)
	backend.ApplyHelmAppSources()
	// B3 — config read + $KUBECONFIG applied. Both touch the filesystem, which
	// is the kind of cost that hides on a cold or scanned disk.
	backend.StartupProbe("B3", "after-config")

	// Create Scout backend (embedded mode with buffconn)
	// B4a/B4b are inside NewScoutBackend, around embedded.NewWithConfig.
	scoutBackend, err := backend.NewScoutBackend()
	if err != nil {
		log.Fatalf("Failed to create Scout backend: %v", err)
	}
	// B5 — includes the fixed 100ms sleep and GetClientConn inside
	// NewScoutBackend, so B5 − B4b is the cost of everything after Scout's
	// construction rather than of Scout itself.
	backend.StartupProbe("B5", "after-scout-backend")
	// Note: No defer Shutdown() - see OnShutdown comment below

	// Auto-update backend — polls this build's public release repo (updateRepo)
	// anonymously, or is off when no repo is stamped. Frontend asks Enabled()
	// and drives the check/install via Wails bindings exposed through
	// updaterBinding.
	updaterBinding := updater.NewBinding(updater.NewForApp(updateRepo, version), version)

	// The updater replaces only the .exe; Windows' list of installed apps gets
	// the new version here, at the first start after it.
	updater.RefreshInstalledVersion(version)

	// B6 — last Go statement before control leaves for Wails. Everything after
	// this is window creation and WebView2 bring-up, which is where Windows
	// differs from mac and Linux; C1 − B6 is that interval.
	backend.StartupProbe("B6", "before-wails-run")

	// Create Wails application
	err = wails.Run(&options.App{
		Title: "VorPilot",
		// Width/Height is the "restore" size when the user un-maximises.
		// MinWidth/MinHeight caps what the user can shrink the window to
		// before the UI grid starts breaking.
		Width:     1280,
		Height:    800,
		MinWidth:  900,
		MinHeight: 600,
		// Start maximised so first-launch on laptops with screens smaller
		// than 1280x800 (1366x768 is still common on the cheaper end)
		// doesn't overflow the desktop — title bar and footer used to
		// clip off-screen on such displays. Maximised respects the OS
		// taskbar / dock so everything stays visible.
		WindowStartState: options.Maximised,
		// We decide when the window appears, not wails. Left to itself wails
		// shows it from navigationCompleted — i.e. only once the document has
		// finished loading — and on Windows that costs the user seventeen
		// seconds of nothing: a hidden window means a backgrounded renderer,
		// a backgrounded renderer loses every core to whatever else is running,
		// and the document it is trying to finish is the very thing gating the
		// window. OnStartup below breaks the loop by showing the window as soon
		// as the webview exists.
		//
		// StartHidden also suppresses the show branch inside
		// navigationCompleted (the `if StartHidden { return }` sits right before
		// it), which is the point: that branch calls ShowWindowMaximised, and
		// SW_MAXIMIZE ACTIVATES the window. Without this the app would grab
		// focus a second time, ten seconds after the user already had it — and
		// possibly after they had moved on to another application.
		//
		// Not on Linux: there it left the window hidden for good. Wails' Linux
		// Run() queues Hide on the GTK main loop (g_idle_add) when StartHidden
		// is set, and it starts the OnStartup goroutine just before Run(). Our
		// WindowShow below queues Show the same way and usually gets in first,
		// so the loop ran Show, then Hide: the app started, its window stayed
		// unmapped, and a launch looked like a hang (Linux builds since 0.4.19).
		// Linux shows the window at creation without StartHidden, as it did
		// before, and WindowShow is then a no-op there. mac keeps StartHidden:
		// its show at creation only moves by milliseconds, and it works there.
		StartHidden: runtime.GOOS != "linux",
		AssetServer: &assetserver.Options{
			Assets: frontend.Dist,
			// C3 — per-asset timing. Pure pass-through; it exists because the
			// interval between the window being created and the document
			// finishing its navigation used to contain no log output at all.
			Middleware: backend.StartupAssetMiddleware(),
		},
		BackgroundColour: &options.RGBA{R: 30, G: 30, B: 30, A: 1},
		// C1 — WebView2 is embedded and the window exists by the time wails
		// calls this (setupChromium runs before the OnStartup goroutine), so
		// C1 − B6 is the cost of bringing up the webview, and this is the
		// earliest moment there is anything to show. Earlier would need a hook
		// between NewWindow and setupChromium, which wails does not offer.
		OnStartup: func(ctx context.Context) {
			backend.StartupProbe("C1", "wails-onstartup")
			scoutBackend.SetContext(ctx)

			// Paired with StartHidden above (Windows and mac; on Linux the window
			// is already shown and this is a no-op). ShowWindow honours
			// WindowStartState itself, so the window still comes up maximised,
			// and it guards on its own hasBeenShown flag — the later call from
			// navigationCompleted, if it ever runs, is a no-op.
			//
			// The probe records the REQUEST, not the paint: ShowWindow posts to
			// the UI thread's message queue and returns. The queue is drained
			// as soon as the main loop starts, which is the statement after the
			// one that spawned this goroutine, so the gap is negligible — but
			// it is not zero, and the log should not claim otherwise.
			wailsRuntime.WindowShow(ctx)
			backend.StartupProbe("C1b", "window-show-requested")
		},
		// C2 — fired from navigationCompleted, which is also where wails makes
		// the window visible (chromium.Show + ShowWindowMaximised, a few lines
		// below the callback). On Windows this probe IS the moment the user
		// sees the app, which makes C2 − A1 the start-up time they notice.
		OnDomReady: func(_ context.Context) {
			backend.StartupProbe("C2", "wails-ondomready")
		},
		// Desktop app: skip graceful Scout shutdown for instant exit.
		// Scout's Shutdown() has 30s timeouts that cause perceived "hang" on close.
		// OS will reclaim all resources when process terminates.
		// TODO: Consider adding ForceShutdown() to Scout embedded API for explicit fast cleanup.
		// CloseFileLogging only closes file handles (sub-millisecond), safe here.
		OnShutdown: func(ctx context.Context) {
			backend.StopCloudCommands(scoutBackend) // the wizard's CLIs must not outlive the app
			backend.StopShellEnv()                  // nor a login shell still awaited
			backend.CloseFileLogging()
		},
		Bind: []interface{}{
			scoutBackend,
			updaterBinding,
		},
		// =================================================================
		// Mac-specific WebKit optimization
		// Reduces compositor layer overhead and GPU memory usage
		// =================================================================
		Mac: &mac.Options{
			// Disable transparency to reduce compositing overhead
			WebviewIsTransparent: false,
			// Disable window shadow for cleaner rendering
			WindowIsTranslucent: false,
		},
		Linux: &linux.Options{
			Icon: appIcon,
		},
	})

	if err != nil {
		log.Fatalf("Error: %v", err)
	}
}
