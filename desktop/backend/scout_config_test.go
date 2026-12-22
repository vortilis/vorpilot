// scout_config_test.go — the embedded Scout's configuration on Desktop: a
// kubeconfig that does not load must not keep the app from opening, so the
// Desktop lets its cluster manager start without one (Scout's default is to
// fail, which a server keeps); exec-plugin launches are capped at one per
// logical CPU and run below normal priority in the background (Scout's default
// leaves both off for a server).
package backend

import (
	"runtime"
	"testing"

	"vortilis.com/vorpilot/internal/config"
)

func TestDesktopScoutConfigExecLaunches(t *testing.T) {
	cm := desktopScoutConfig().Lifecycle.ClusterManager
	if cm.MaxConcurrentExecLaunches != runtime.NumCPU() {
		t.Errorf("Desktop caps exec launches at %d, want one per logical CPU (%d)",
			cm.MaxConcurrentExecLaunches, runtime.NumCPU())
	}
	if !cm.LowPriorityExecLaunches {
		t.Error("Desktop must run background exec-plugin launches below normal priority")
	}
	defaults := config.DefaultLifecycleConfig().ClusterManager
	if defaults.MaxConcurrentExecLaunches != 0 || defaults.LowPriorityExecLaunches {
		t.Error("Scout's defaults must leave a server's launches unlimited and at normal priority")
	}
}

func TestDesktopScoutConfigStartsWithUnloadableKubeconfig(t *testing.T) {
	if !desktopScoutConfig().Lifecycle.ClusterManager.StartWithUnloadableKubeconfig {
		t.Error("Desktop's Scout would not start with a kubeconfig that does not load")
	}
	if config.DefaultLifecycleConfig().ClusterManager.StartWithUnloadableKubeconfig {
		t.Error("Scout's default starts with a kubeconfig that does not load; a server must fail")
	}
}
