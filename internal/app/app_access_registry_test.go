// app_access_registry_test.go — which access registry a
// deployment gets. Desktop: the core's own, decided by cfg.Embedded (a check
// through the ClusterManager's config once left the registry nil on every
// real Desktop, when it learned the config only after initPools). Elsewhere
// only the registry an extension's instance builds (AccessRegistryProvider):
// the free core builds none (Server CE), whatever the licensing.
package app

import (
	"context"
	"errors"
	"testing"

	k8sclient "k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	"vortilis.com/vorpilot/internal/config"
	"vortilis.com/vorpilot/internal/kubernetes"
	"vortilis.com/vorpilot/internal/kubernetes/access"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// registryInstance is an instance that builds a Server registry and records
// what it was given.
type registryInstance struct {
	recordingInstance
	deps  []AccessRegistryDeps
	build bool
}

func (i *registryInstance) AccessRegistry(deps AccessRegistryDeps) *access.Registry {
	i.deps = append(i.deps, deps)
	if !i.build {
		return nil
	}
	return access.NewGrantedRegistry(serverBackendStub{deps.Backend}, nil, deps.Config, deps.Log)
}

// serverBackendStub stands for the server backend an extension wraps around
// the core's adapter (this test only checks which registry the App keeps).
type serverBackendStub struct{ kubernetes.AccessBackend }

func (serverBackendStub) CallerIdentity(context.Context) (string, []string, string, bool) {
	return "", nil, "", false
}
func (serverBackendStub) ReviewClient(context.Context, string, []string) (k8sclient.Interface, error) {
	return nil, errors.New("no reviews in this test")
}
func (serverBackendStub) CallerClient(context.Context, string, string, []string) (k8sclient.Interface, error) {
	return nil, errors.New("no reviews in this test")
}
func (serverBackendStub) SubjectGroups(groups []string) []string { return groups }
func (serverBackendStub) ReviewProblem(error) string             { return "" }
func (serverBackendStub) Synthetic(string) bool                  { return false }

func TestNewAccessRegistry_ByDeploymentAndInstance(t *testing.T) {
	log, err := logpkg.New(&logpkg.Config{Level: "ERROR", Format: "text", Output: "stdout"})
	if err != nil {
		t.Fatal(err)
	}
	cm, err := kubernetes.NewClusterManagerWithConfig(&rest.Config{Host: "https://127.0.0.1:1", BearerToken: "token"}, "direct")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cm.Stop() })

	cfg := func(edit func(*config.Config)) *config.Config {
		c := &config.Config{Lifecycle: *config.DefaultLifecycleConfig(), ProcessRole: config.ProcessRoleDefault}
		c.LicensingRequired = true
		edit(c)
		return c
	}
	builds := &registryInstance{build: true}
	const (
		none       = ""
		ownCreds   = "own credential"
		forCallers = "for callers"
	)
	kind := func(registry *access.Registry) string {
		switch {
		case registry == nil:
			return none
		case registry.ForCallers():
			return forCallers
		default:
			return ownCreds
		}
	}
	cases := []struct {
		name     string
		cfg      *config.Config
		instance Instance
		want     string
	}{
		// The ClusterManager has no app config yet — exactly the state initPools sees.
		{"desktop", cfg(func(c *config.Config) { c.Embedded = true }), nil, ownCreds},
		{"desktop, licensing asked off", cfg(func(c *config.Config) { c.Embedded, c.LicensingRequired = true, false }), nil, ownCreds},
		{"desktop ignores an instance's registry", cfg(func(c *config.Config) { c.Embedded = true }), builds, ownCreds},
		{"licensed standalone, free core", cfg(func(*config.Config) {}), nil, none},
		{"server CE (unlicensed)", cfg(func(c *config.Config) { c.LicensingRequired = false }), nil, none},
		{"an instance without the provider", cfg(func(*config.Config) {}), &recordingInstance{}, none},
		{"an instance that builds none", cfg(func(*config.Config) {}), &registryInstance{}, none},
		{"an instance that builds one", cfg(func(*config.Config) {}), builds, forCallers},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			registry := newAccessRegistry(tc.cfg, cm, nil, tc.instance, log)
			defer registry.Stop()
			if got := kind(registry); got != tc.want {
				t.Fatalf("registry = %q, want %q", got, tc.want)
			}
		})
	}
	// The instance gets the core's access settings, from the deployment's config.
	if len(builds.deps) != 1 {
		t.Fatalf("AccessRegistry called %d times, want once (never on Desktop)", len(builds.deps))
	}
	got, want := builds.deps[0].Config, cfg(func(*config.Config) {}).Lifecycle
	if got.MaxNamespaces != want.AccessScope.MaxNamespaces || got.RefreshTTL != want.AccessScope.RefreshTTL ||
		got.ConcurrencyLimit != want.Auth.ConcurrencyLimit || got.SingleTimeout != want.Auth.SingleTimeout {
		t.Fatalf("registry config = %+v, want the access scope and auth settings", got)
	}
}
