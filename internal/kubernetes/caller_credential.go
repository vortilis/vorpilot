// caller_credential.go — how ClusterManager acts as the caller on a cluster.
// Whether Scout acts as a caller, and how, is an extension's (CallerCredential);
// without one Scout acts with its own credential for everyone. The core asks
// it only in a standalone deployment and only for a context
// that carries a user, applies it at the three places every per-caller
// rest.Config converges on (exec_resolve.go), strictly after the exec-auth
// disarm and inject, and refuses a config that does not act as the caller in
// the context. The same decision keys the informer pool (CallerKey), so nobody
// the extension acts as shares Scout's key-less informers.
package kubernetes

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"time"

	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	"vortilis.com/vorpilot/internal/config"
	"vortilis.com/vorpilot/internal/identity"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// CallerCredential is an extension's way of acting as the caller of a request
// on a cluster. Both methods run on every per-caller rest.Config build and
// informer acquire, so they must be cheap and non-blocking. The core calls them
// only in a standalone deployment and for a context with a user
// (identity.UserFromContext).
type CallerCredential interface {
	// ForCaller acts as the caller in ctx on cfg — a shallow copy private to
	// this call — only by replacing cfg.Impersonate as a whole: no other field,
	// no write into a slice or map cfg shares. It returns the key it acted
	// with, "" when it left cfg as it was (Scout's own credential). Acting
	// means impersonating the user of ctx: the core refuses a config that
	// names anyone else.
	ForCaller(ctx context.Context, cfg *rest.Config) (key string)
	// CallerKey is the key ForCaller would return for ctx, without a config
	// (the informer pool): non-empty exactly when ForCaller acts. It names
	// what the request reads as (a set of groups), not a person: two users may
	// share it, so nothing personal may be keyed by it.
	CallerKey(ctx context.Context) string
}

// errCallerCredentialMismatch: the extension returned a config that does not
// act as the caller of the request (or changed it while saying it did not) —
// a bug in it; the request is refused rather than sent with another identity.
var errCallerCredentialMismatch = errors.New("caller credential does not act as the caller of the request")

// SetCallerCredential installs the extension's caller credential. nil, the
// default, keeps Scout's own credential for everyone. Must be called before
// ClusterManager serves.
func (cm *ClusterManager) SetCallerCredential(credential CallerCredential) {
	cm.callerCredential = credential
}

// SetAppConfig wires the top-level scout config for deployment-mode checks
// (an embedded Scout never acts as a caller). Called post-construction in
// app_init.go. A nil config is an unknown deployment and fails safe: Scout
// acts as nobody.
func (cm *ClusterManager) SetAppConfig(cfg *config.Config) {
	cm.appConfig = cfg
}

// callerCredentialFor returns the extension's credential when the core may ask
// it for ctx: one is installed, the deployment is standalone (appConfig nil —
// unknown — and Embedded fail safe: acting as someone else under an unknown
// deployment is worse than not), and ctx carries a user (background callers
// never reach the extension). Order matters: nil checks first.
func (cm *ClusterManager) callerCredentialFor(ctx context.Context) (CallerCredential, bool) {
	if cm == nil || cm.callerCredential == nil {
		return nil, false
	}
	if cm.appConfig == nil || cm.appConfig.Embedded {
		return nil, false
	}
	if identity.UserFromContext(ctx) == "" {
		return nil, false
	}
	return cm.callerCredential, true
}

// CallerKey is the informer-pool decision for the caller in ctx: non-empty
// exactly when the extension acts as the caller, "" when Scout reads with its
// own credential (no extension, embedded, no user, the extension declines).
// Nil-safe.
func (cm *ClusterManager) CallerKey(ctx context.Context) string {
	credential, ok := cm.callerCredentialFor(ctx)
	if !ok {
		return ""
	}
	return credential.CallerKey(ctx)
}

// applyCallerCredential lets the extension act as the caller in ctx on cfg. It
// returns cfg itself when the extension does not act, and otherwise a shallow
// copy the extension adapted; the caller's config is never touched.
//
// Invariant — the copy is made AFTER the eager disarm and inject. On the eager
// path *cfg arrives from execRestConfig (exec_resolve.go), which has already
// disarmed ExecProvider (so NewForConfig will not re-wire the unkillable
// built-in) and injected the credential into native fields:
//   - cfg.ExecProvider    is nil
//   - cfg.TLSClientConfig is intact (token mode) or carries CertData/KeyData
//     (cert mode)
//   - cfg.WrapTransport   is Scout's token injector with its class-aware 401
//     round tripper (token mode)
//
// The shallow copy keeps them by value — the WrapTransport func value too, so
// the injector survives — and the extension replaces only Impersonate.
// NewForConfig then layers the identity headers OUTER via
// HTTPWrappersForConfig: credential inner, caller outer, the same for both
// tiers. Copying before the disarm (or losing the injector on the copy) would
// re-arm the unkillable built-in or drop the caller on the certificate tier.
// The disarm→inject order is execRestConfig's; this copy runs strictly after
// it. Pinned by caller_credential_test.go.
//
// The postcondition is checked, not trusted: a key means the copy impersonates
// the user of ctx and no group in Kubernetes' reserved system: namespace (an
// IdP group must never become system:masters, whatever the extension's
// mapping); no key means Impersonate is as it was. Otherwise the request is
// refused (errCallerCredentialMismatch) and the extension's bug logged.
func (cm *ClusterManager) applyCallerCredential(ctx context.Context, contextName string, cfg *rest.Config) (*rest.Config, error) {
	credential, ok := cm.callerCredentialFor(ctx)
	if !ok {
		return cfg, nil
	}
	adapted := *cfg
	key := credential.ForCaller(ctx, &adapted)
	if problem := callerCredentialProblem(ctx, key, cfg.Impersonate, adapted.Impersonate); problem != "" {
		cm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster": contextName, "user": identity.UserFromContext(ctx), "problem": problem,
		}).Error("Caller credential refused: the request does not act as its caller")
		return nil, errCallerCredentialMismatch
	}
	if key == "" {
		return cfg, nil
	}
	return &adapted, nil
}

// callerCredentialProblem is what is wrong with the impersonation the
// extension left (after) for the caller in ctx, given the key it returned and
// what the config carried (before); "" when nothing is.
func callerCredentialProblem(ctx context.Context, key string, before, after rest.ImpersonationConfig) string {
	if key == "" {
		if !reflect.DeepEqual(after, before) {
			return "changed without acting"
		}
		return ""
	}
	if after.UserName != identity.UserFromContext(ctx) {
		return "another user"
	}
	for _, group := range after.Groups {
		// HTTP/1.1 sends a header value without the spaces around it.
		if strings.HasPrefix(strings.TrimSpace(group), identity.KubernetesReservedPrefix) {
			return "a reserved group"
		}
	}
	return ""
}

// GetCallerRestConfig returns the rest.Config acting as the caller in ctx. It
// sources the config via the eager GetExecRestConfig (Background intent),
// which disarms ExecProvider and injects native credentials for exec configs,
// then applies the caller credential for both exec and non-exec configs
// (exec_resolve.go). This is the central seam of the services, sessions, logs
// and stats that never start an interactive sign-in, so Background (no
// browser) is correct for them.
func (cm *ClusterManager) GetCallerRestConfig(ctx context.Context, contextName string) (*rest.Config, error) {
	return cm.GetExecRestConfig(ctx, contextName, ExecIntentBackground)
}

// GetCallerClient returns a Kubernetes clientset acting as the caller in ctx.
// Builds rest.Config via GetCallerRestConfig, then creates clientset.
func (cm *ClusterManager) GetCallerClient(ctx context.Context, contextName string) (*kubernetes.Clientset, error) {
	cfg, err := cm.GetCallerRestConfig(ctx, contextName)
	if err != nil {
		return nil, err
	}

	cfg.Timeout = 10 * time.Second

	clientset, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return nil, fmt.Errorf("failed to create caller clientset for context %q: %w", contextName, err)
	}
	return clientset, nil
}

// GetCallerClientWithTimeout returns a Kubernetes clientset acting as the caller
// with a custom timeout. timeout=0 means no timeout.
func (cm *ClusterManager) GetCallerClientWithTimeout(ctx context.Context, contextName string, timeout time.Duration) (*kubernetes.Clientset, error) {
	clientset, _, err := cm.GetCallerClientWithTimeoutAndRequestInfo(ctx, contextName, timeout)
	return clientset, err
}

// GetCallerClientWithTimeoutAndRequestInfo builds a bounded request client
// and returns the immutable authentication snapshot from the exact rest.Config
// passed to client-go. Downstream error handling therefore does not reconstruct
// the identity from request context or deployment mode after a request fails.
func (cm *ClusterManager) GetCallerClientWithTimeoutAndRequestInfo(
	ctx context.Context,
	contextName string,
	timeout time.Duration,
) (*kubernetes.Clientset, AuthRequestInfo, error) {
	cfg, err := cm.GetCallerRestConfig(ctx, contextName)
	if err != nil {
		return nil, AuthRequestInfo{}, err
	}

	if timeout > 0 {
		cfg.Timeout = timeout
	}
	requestInfo := AuthRequestInfoFromConfig(cfg)

	clientset, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return nil, AuthRequestInfo{}, fmt.Errorf("failed to create caller clientset for context %q: %w", contextName, err)
	}
	return clientset, requestInfo, nil
}

// callerRestConfigLongLived is GetCallerRestConfig for consumers whose client
// OUTLIVES the call. It differs from GetCallerRestConfig in exactly one
// respect — the transport profile — and deliberately does NOT replace it: the
// bounded consumers (GetCallerClient, GetCallerClientWithTimeout with a
// non-zero timeout) must stay on the tick profile so their transports remain
// cacheable.
//
// Unexported on purpose. It exists as a named seam so the package's own tests
// can assert the long-lived half of the two-site inventory behaviorally — the
// public GetCallerClientNoTimeout returns a *kubernetes.Clientset, which no
// longer exposes the rest.Config the assertion needs.
func (cm *ClusterManager) callerRestConfigLongLived(ctx context.Context, contextName string) (*rest.Config, error) {
	return cm.GetExecRestConfigLongLived(ctx, contextName, ExecIntentBackground)
}

// GetCallerClientNoTimeout returns a Kubernetes clientset acting as the caller
// with no request timeout. Used for long-running operations (log streaming,
// events).
//
// LONG-LIVED consumer 2 of 2. Its production consumers include pod and
// controller logs plus event watches. The caller may reacquire a new client on
// each stream/watch retry after a remote cluster's credential change. Each client
// still uses explicit TCP keepalive and file-based cert rotation. It does not
// delegate to GetCallerClientWithTimeout: that helper also serves BOUNDED
// callers, which must stay on the tick profile.
func (cm *ClusterManager) GetCallerClientNoTimeout(ctx context.Context, contextName string) (*kubernetes.Clientset, error) {
	cfg, err := cm.callerRestConfigLongLived(ctx, contextName)
	if err != nil {
		return nil, err
	}

	clientset, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return nil, fmt.Errorf("failed to create caller clientset for context %q: %w", contextName, err)
	}
	return clientset, nil
}
