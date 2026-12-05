// scout_config_test.go — the embedded Scout's configuration on Desktop: a
// kubeconfig that does not load must not keep the app from opening, so the
// Desktop lets its cluster manager start without one (Scout's default is to
// fail, which a server keeps).
package backend

import (
	"testing"

	"vortilis.com/vorpilot/internal/config"
)

func TestDesktopScoutConfigStartsWithUnloadableKubeconfig(t *testing.T) {
	if !desktopScoutConfig().Lifecycle.ClusterManager.StartWithUnloadableKubeconfig {
		t.Error("Desktop's Scout would not start with a kubeconfig that does not load")
	}
	if config.DefaultLifecycleConfig().ClusterManager.StartWithUnloadableKubeconfig {
		t.Error("Scout's default starts with a kubeconfig that does not load; a server must fail")
	}
}
