// caller_credential_test.go pins the core's half of acting as a caller: when
// the extension's CallerCredential is asked (standalone deployment, a user in
// the context), that it gets a private copy made after the eager disarm and
// inject, and that a config not acting as the caller of the request is
// refused. How an extension acts as the caller is tested where it is built;
// the doubles here stamp Impersonate the way it does.
package kubernetes

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"k8s.io/client-go/rest"

	"vortilis.com/vorpilot/internal/config"
	"vortilis.com/vorpilot/internal/identity"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// stampingCredential acts as every caller of the context with its groups
// prefixed — the shape an extension's caller credential takes. For tests only.
type stampingCredential struct{ prefix string }

func (c stampingCredential) ForCaller(ctx context.Context, cfg *rest.Config) string {
	var groups []string
	for _, group := range identity.GroupsFromContext(ctx) {
		groups = append(groups, c.prefix+group)
	}
	cfg.Impersonate = rest.ImpersonationConfig{UserName: identity.UserFromContext(ctx), Groups: groups}
	return c.CallerKey(ctx)
}

func (stampingCredential) CallerKey(ctx context.Context) string {
	// Never empty, not even without groups: "" means the credential does not act.
	return "groups:" + strings.Join(identity.GroupsFromContext(ctx), "\x00")
}

// decliningCredential acts as nobody, as an extension without an active
// license.
type decliningCredential struct{}

func (decliningCredential) ForCaller(context.Context, *rest.Config) string { return "" }
func (decliningCredential) CallerKey(context.Context) string               { return "" }

// misactingCredential breaks the contract: with a key it impersonates someone
// else; without one it still changes Impersonate.
type misactingCredential struct{ withKey bool }

func (c misactingCredential) ForCaller(_ context.Context, cfg *rest.Config) string {
	cfg.Impersonate = rest.ImpersonationConfig{UserName: "mallory@example.com"}
	if c.withKey {
		return "k"
	}
	return ""
}
func (c misactingCredential) CallerKey(context.Context) string { return "k" }

// newCallerTestManager is a minimal standalone ClusterManager with credential
// installed (nil: none).
func newCallerTestManager(t *testing.T, credential CallerCredential) *ClusterManager {
	t.Helper()
	logger, err := logpkg.New(logpkg.DefaultConfig())
	if err != nil {
		t.Fatalf("failed to create logger: %v", err)
	}
	cm := &ClusterManager{logger: logger, appConfig: &config.Config{}}
	if credential != nil {
		cm.SetCallerCredential(credential)
	}
	return cm
}

func alice() context.Context {
	return identity.ContextWithIdentity(context.Background(), "alice@example.com", []string{"admins", "developers"})
}

// TestApplyCallerCredential_NotAsked: without a credential, when it declines,
// in an embedded or unknown deployment and without a user, the config comes
// back as it was (the same pointer) and CallerKey is empty.
func TestApplyCallerCredential_NotAsked(t *testing.T) {
	cases := map[string]struct {
		credential CallerCredential
		appConfig  *config.Config
		ctx        context.Context
	}{
		"no credential":      {nil, &config.Config{}, alice()},
		"declines":           {decliningCredential{}, &config.Config{}, alice()},
		"embedded (Desktop)": {stampingCredential{}, &config.Config{Embedded: true}, alice()},
		"unknown deployment": {stampingCredential{}, nil, alice()},
		"no user":            {stampingCredential{}, &config.Config{}, context.Background()},
		// A misacting credential is not asked either where the core never asks.
		"no user, misacting": {misactingCredential{withKey: true}, &config.Config{}, context.Background()},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			cm := newCallerTestManager(t, tc.credential)
			cm.appConfig = tc.appConfig
			cfg := &rest.Config{Host: "https://k8s.example.com"}
			got, err := applyTo(cm, tc.ctx, cfg)
			if err != nil || got != cfg || got.Impersonate.UserName != "" {
				t.Fatalf("applyCallerCredential = %+v, %v; want the same config, untouched", got, err)
			}
			if key := cm.CallerKey(tc.ctx); key != "" {
				t.Fatalf("CallerKey = %q, want none", key)
			}
		})
	}
}

// TestApplyCallerCredential_ActsOnACopy: the credential acts on a copy; the
// caller's config and its slices stay as they were, a kubeconfig `as:` included.
func TestApplyCallerCredential_ActsOnACopy(t *testing.T) {
	cm := newCallerTestManager(t, stampingCredential{prefix: "vp:"})
	original := &rest.Config{
		Host:        "https://k8s.example.com",
		Impersonate: rest.ImpersonationConfig{UserName: "kubeconfig-as", Groups: []string{"kubeconfig-group"}},
	}
	got, err := applyTo(cm, alice(), original)
	if err != nil {
		t.Fatal(err)
	}
	if got == original {
		t.Fatal("expected a copy, got the input pointer")
	}
	if original.Impersonate.UserName != "kubeconfig-as" || len(original.Impersonate.Groups) != 1 ||
		original.Impersonate.Groups[0] != "kubeconfig-group" {
		t.Fatalf("original mutated: %+v", original.Impersonate)
	}
	if got.Impersonate.UserName != "alice@example.com" || len(got.Impersonate.Groups) != 2 ||
		got.Impersonate.Groups[0] != "vp:admins" || got.Host != original.Host {
		t.Fatalf("copy = %+v, want alice with the mapped groups and the same host", got)
	}
	if key := cm.CallerKey(alice()); key == "" {
		t.Fatal("CallerKey empty for a caller the credential acts as")
	}
}

// TestApplyCallerCredential_UserWithoutGroups: a user without groups is acted
// as too, with a key.
func TestApplyCallerCredential_UserWithoutGroups(t *testing.T) {
	cm := newCallerTestManager(t, stampingCredential{})
	ctx := identity.ContextWithIdentity(context.Background(), "bob@example.com", nil)
	got, err := applyTo(cm, ctx, &rest.Config{})
	if err != nil || got.Impersonate.UserName != "bob@example.com" || got.Impersonate.Groups != nil {
		t.Fatalf("applyCallerCredential = %+v, %v; want bob without groups", got, err)
	}
	if cm.CallerKey(ctx) == "" {
		t.Fatal("CallerKey empty for a user without groups")
	}
}

// TestApplyCallerCredential_RefusesAConfigNotActingAsTheCaller: a key with
// another user, or a changed Impersonate without a key, never leaves.
func TestApplyCallerCredential_RefusesAConfigNotActingAsTheCaller(t *testing.T) {
	for name, credential := range map[string]CallerCredential{
		"another user":              misactingCredential{withKey: true},
		"changed without saying so": misactingCredential{withKey: false},
	} {
		t.Run(name, func(t *testing.T) {
			cm := newCallerTestManager(t, credential)
			got, err := applyTo(cm, alice(), &rest.Config{Host: "https://k8s.example.com"})
			if !errors.Is(err, errCallerCredentialMismatch) || got != nil {
				t.Fatalf("applyCallerCredential = %+v, %v; want errCallerCredentialMismatch", got, err)
			}
		})
	}
}

// TestApplyCallerCredential_CopyAfterInject_KillableTransportInvariant checks
// the copy-order rule at the unit layer, for the eager field state: on the
// EAGER path *cfg arrives from GetExecRestConfig, which disarmed ExecProvider
// FIRST and injected the credential into NATIVE fields, so at copy time
// ExecProvider is nil, TLSClientConfig is intact (token) or carries CertData
// (cert), WrapTransport is the injector (token, carried by VALUE on the copy)
// and Transport is not the fork-baked round tripper.
//
// A refactor that copies BEFORE ExecProvider is disarmed, or loses the
// injector on the copy, must FAIL this test. Runs for BOTH tiers: the caller
// is acted as identically.
func TestApplyCallerCredential_CopyAfterInject_KillableTransportInvariant(t *testing.T) {
	cm := newCallerTestManager(t, stampingCredential{})
	ctx := identity.ContextWithIdentity(context.Background(), "test-user", []string{"group-a", "group-b"})

	t.Run("token tier — TLS intact + WrapTransport injector survives the copy", func(t *testing.T) {
		var sentinelCalled bool
		injector := func(rt http.RoundTripper) http.RoundTripper {
			sentinelCalled = true
			return rt
		}
		cfg := &rest.Config{
			Host:            "https://example.invalid",
			TLSClientConfig: rest.TLSClientConfig{CAData: []byte("--- intact server CA ---")},
			WrapTransport:   injector,
		}
		out, err := applyTo(cm, ctx, cfg)
		if err != nil || out == nil || out == cfg {
			t.Fatalf("applyCallerCredential = %v, %v; want a copy", out, err)
		}
		if out.ExecProvider != nil {
			t.Errorf("ExecProvider must remain nil (disarm-first); got %v", out.ExecProvider)
		}
		if len(out.TLSClientConfig.CAData) == 0 {
			t.Error("TLSClientConfig must be INTACT on the eager path (CAData carried by the copy)")
		}
		if out.WrapTransport == nil {
			t.Fatal("WrapTransport injector must survive the shallow copy")
		}
		_ = out.WrapTransport(nil) // the SAME injector survived
		if !sentinelCalled {
			t.Error("the carried WrapTransport must be the SAME sentinel injector")
		}
		if out.Transport != nil {
			t.Errorf("Transport must NOT be the fork-baked RT on the eager path; got %T", out.Transport)
		}
		assertActsAsTestUser(t, out)
	})

	t.Run("cert tier — CertData intact, the caller acted as identically", func(t *testing.T) {
		cfg := &rest.Config{
			Host: "https://example.invalid",
			TLSClientConfig: rest.TLSClientConfig{
				CAData:   []byte("--- intact server CA ---"),
				CertData: []byte("--- client cert PEM ---"),
				KeyData:  []byte("--- client key PEM ---"),
			},
		}
		out, err := applyTo(cm, ctx, cfg)
		if err != nil || out == nil || out == cfg {
			t.Fatalf("applyCallerCredential = %v, %v; want a copy", out, err)
		}
		if out.ExecProvider != nil {
			t.Errorf("ExecProvider must remain nil; got %v", out.ExecProvider)
		}
		if len(out.TLSClientConfig.CertData) == 0 || len(out.TLSClientConfig.KeyData) == 0 {
			t.Error("cert tier: CertData/KeyData must survive the copy")
		}
		assertActsAsTestUser(t, out)
	})
}

// assertActsAsTestUser checks the copy acts as test-user with its groups.
func assertActsAsTestUser(t *testing.T, out *rest.Config) {
	t.Helper()
	if out.Impersonate.UserName != "test-user" {
		t.Errorf("Impersonate.UserName = %q, want %q", out.Impersonate.UserName, "test-user")
	}
	if len(out.Impersonate.Groups) != 2 || out.Impersonate.Groups[0] != "group-a" || out.Impersonate.Groups[1] != "group-b" {
		t.Errorf("Impersonate.Groups = %v, want [group-a group-b]", out.Impersonate.Groups)
	}
}

// applyTo is applyCallerCredential for the "direct" context.
func applyTo(cm *ClusterManager, ctx context.Context, cfg *rest.Config) (*rest.Config, error) {
	return cm.applyCallerCredential(ctx, "direct", cfg)
}

// reservedGroupCredential maps a group into Kubernetes' reserved namespace.
type reservedGroupCredential struct{ group string }

func (c reservedGroupCredential) ForCaller(ctx context.Context, cfg *rest.Config) string {
	cfg.Impersonate = rest.ImpersonationConfig{UserName: identity.UserFromContext(ctx), Groups: []string{c.group}}
	return "k"
}
func (reservedGroupCredential) CallerKey(context.Context) string { return "k" }

// TestApplyCallerCredential_RefusesAReservedGroup: whatever the extension's
// mapping, no system: group leaves.
func TestApplyCallerCredential_RefusesAReservedGroup(t *testing.T) {
	for _, group := range []string{"system:masters", " system:masters"} {
		cm := newCallerTestManager(t, reservedGroupCredential{group})
		if got, err := applyTo(cm, alice(), &rest.Config{}); !errors.Is(err, errCallerCredentialMismatch) || got != nil {
			t.Fatalf("%q: applyCallerCredential = %+v, %v; want errCallerCredentialMismatch", group, got, err)
		}
	}
}

// TestGetExecRestConfig_ExecPathActsAsTheCaller: on an exec-plugin cluster the
// caller credential acts after the disarm and inject, and a misacting one
// refuses the config.
func TestGetExecRestConfig_ExecPathActsAsTheCaller(t *testing.T) {
	cm := writeExecKubeconfig(t, "exec-ctx", tokenPluginScript("tok-exec"))
	cm.SetAppConfig(&config.Config{})
	cm.SetCallerCredential(stampingCredential{prefix: "vp:"})
	cfg, err := cm.GetExecRestConfig(alice(), "exec-ctx", ExecIntentBackground)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Impersonate.UserName != "alice@example.com" || cfg.ExecProvider != nil || cfg.WrapTransport == nil {
		t.Fatalf("exec config: Impersonate %+v, ExecProvider %v, injector %v; want alice over the disarmed, injected config",
			cfg.Impersonate, cfg.ExecProvider, cfg.WrapTransport != nil)
	}
	cm.SetCallerCredential(misactingCredential{withKey: true})
	if got, err := cm.GetExecRestConfig(alice(), "exec-ctx", ExecIntentBackground); !errors.Is(err, errCallerCredentialMismatch) || got != nil {
		t.Fatalf("misacting credential: %v, %v; want errCallerCredentialMismatch", got, err)
	}
}

// TestGetCallerRestConfig_RemoteClusterActsAsTheCaller: a remote cluster's
// config acts as the caller too (otherwise its requests would carry the
// provider's own rights); a misacting credential refuses it without falling back to
// the kubeconfig, and the provider's own config is never touched.
func TestGetCallerRestConfig_RemoteClusterActsAsTheCaller(t *testing.T) {
	const remote = "remote-3f2b9c1e-0000-4000-8000-000000000001"
	cm := serverClusterManager(t, "https://127.0.0.1:1", stampingCredential{prefix: "vp:"})
	provider := &fakeRemoteRestConfigProvider{config: &rest.Config{Host: "https://route.remote.test:443"}, handled: true}
	cm.SetRemoteRestConfigProvider(provider)
	cfg, err := cm.GetCallerRestConfig(alice(), remote)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Impersonate.UserName != "alice@example.com" || cfg.Host != "https://route.remote.test:443" {
		t.Fatalf("remote config = %s as %+v, want the route acting as alice", cfg.Host, cfg.Impersonate)
	}
	if provider.config.Impersonate.UserName != "" {
		t.Fatal("the provider's config was changed")
	}
	cm.SetCallerCredential(misactingCredential{withKey: true})
	calls := len(provider.calls)
	if got, err := cm.GetCallerRestConfig(alice(), remote); !errors.Is(err, errCallerCredentialMismatch) || got != nil {
		t.Fatalf("misacting credential: %v, %v; want errCallerCredentialMismatch", got, err)
	}
	if len(provider.calls) != calls+1 {
		t.Fatalf("provider asked %d more times, want once (no fallback)", len(provider.calls)-calls)
	}
}

// TestCallerKey_NilManager: a pool without a ClusterManager keys nobody.
func TestCallerKey_NilManager(t *testing.T) {
	var cm *ClusterManager
	if key := cm.CallerKey(alice()); key != "" {
		t.Fatalf("nil manager CallerKey = %q, want none", key)
	}
}
