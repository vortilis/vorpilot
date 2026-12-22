// engine_launch_priority.go — lower scheduling priority for background exec-plugin
// launches.
//
// Why: on a desktop the plugin storm competes with the app's own window for the
// CPU. A gke-gcloud-auth-plugin launch starts gcloud, a Python interpreter, and a
// burst of them at start-up left the WebView renderer a sliver of the machine.
// The launch cap (engine_launch_slots.go) bounds how many run at once; this makes
// the ones that do run yield to the user's foreground work.
//
// Only a non-interactive launch (InteractiveMode Never) of a Silent-class plugin
// is lowered — gcloud, aws, azure kubelogin's non-interactive modes, doctl: the
// plugins that make up the storm and never prompt. Anything that may open a
// browser or a sign-in window is left alone, because a process started by a
// lowered plugin inherits its priority (Windows starts the browser under the
// plugin; Linux xdg-open spawns it) and the user's whole browser would crawl.
// That excludes interactive launches and every Unknown-class plugin, which a
// background launch with a dead session can still bring to a browser.
//
// How, per platform (engine_launch_priority_{unix,windows}.go):
//   - Windows: BELOW_NORMAL_PRIORITY_CLASS as a creation flag, set in the launch
//     factory; the plugin's helpers (cmd.exe for a .cmd shim, python) inherit it.
//   - Unix: there is no creation flag. The fork's post-start hook (execfork P13)
//     hands over the pid and the engine renices the plugin's process group (the
//     plugin leads its own group, Setpgid). A failure is logged at Debug and the
//     launch goes on at normal priority — priority is a courtesy, never a gate.
package execauth

import (
	"vortilis.com/vorpilot/internal/kubernetes/execfork"
	"vortilis.com/vorpilot/pkg/logger"
)

// WithLowPriorityLaunches lowers the scheduling priority of non-interactive
// launches of Silent-class plugins. Off by default; the desktop host turns it on.
func WithLowPriorityLaunches(on bool) EngineOption {
	return func(e *Engine) { e.lowPriorityLaunches = on }
}

// lowPriorityFor reports whether launches of an Authenticator built for
// reqInteractive and a plugin of the given class run at lowered priority. Both
// inputs are fixed for one cached Authenticator — the fork keys its cache by the
// effective ExecConfig, which carries the InteractiveMode reqInteractive selects
// and the command and args the class is computed from — so the set-if-nil
// launch plumbing may capture the answer, as it does the cooldown TTL.
func (e *Engine) lowPriorityFor(reqInteractive, silentClass bool) bool {
	return e.lowPriorityLaunches && !reqInteractive && silentClass
}

// installLaunchPriority installs the post-start hook that lowers a started
// plugin on platforms that can only do so after start. Called at the install
// site, where a.mu is not held (SetOnStarted takes it).
func (e *Engine) installLaunchPriority(a *execfork.Authenticator, contextName string, lowPriority bool) {
	if !lowPriority || !lowersPriorityAfterStart {
		return
	}
	a.SetOnStarted(func(pid int) {
		// Runs under the fork's a.mu: one syscall, no locks, no waiting.
		if err := lowerStartedPriority(pid); err != nil {
			e.log.TypedDebugf(logger.LogTypeAuth,
				"execauth: plugin priority not lowered (cluster=%s, pid=%d): %v", contextName, pid, err)
		}
	})
}
