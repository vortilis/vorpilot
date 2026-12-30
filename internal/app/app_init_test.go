// app_init_test.go covers what buildActionHandlers gives a deployment.
package app

import (
	"os"
	"testing"

	"vortilis.com/vorpilot/internal/kubernetes"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// Upload sessions keep a client's file on Scout's own disk: Desktop has them,
// a hub does not and creates no directory for them either.
func TestBuildActionHandlers_UploadSessionsOnDesktopOnly(t *testing.T) {
	log, err := logpkg.New(&logpkg.Config{Level: "ERROR", Format: "text", Output: "stdout"})
	if err != nil {
		t.Fatal(err)
	}
	for name, embedded := range map[string]bool{"desktop": true, "hub": false} {
		t.Run(name, func(t *testing.T) {
			cfg := loadTestConfig(t)
			cfg.Embedded = embedded
			cfg.Lifecycle.Upload.TempDir = t.TempDir()
			clusters, err := kubernetes.NewClusterManager(&cfg.Lifecycle.ClusterManager, log)
			if err != nil {
				t.Fatal(err)
			}
			handlers, err := buildActionHandlers(cfg, nil, clusters, nil, log)
			if err != nil {
				t.Fatal(err)
			}
			if handlers.uploadSession != nil {
				defer handlers.uploadSession.Stop()
			}
			entries, err := os.ReadDir(cfg.Lifecycle.Upload.TempDir)
			if err != nil {
				t.Fatal(err)
			}
			if has := handlers.uploadSession != nil; has != embedded || (len(entries) > 0) != embedded {
				t.Errorf("upload sessions = %v with %d directories, want %v", has, len(entries), embedded)
			}
		})
	}
}
