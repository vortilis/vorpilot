// Package kubernetes contains request-aware Kubernetes authentication failure
// classification and global health projection; a remote cluster's
// (IsRemoteCluster) base-credential failure stays out of the interactive
// sign-in / soft-hold machinery — its credential rotates, it never signs in.
package kubernetes

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/rest"
)

// AuthRequestInfo is an immutable snapshot of the authentication identity on the
// rest.Config that actually built a Kubernetes request client. It deliberately
// contains no context, deployment-mode, or cache-key information: those are not
// evidence that client-go sent impersonation headers.
type AuthRequestInfo struct {
	impersonated bool
	// userName is the impersonated user ("" when none): a caller's own client
	// must read as that caller (access.ReviewBackend.CallerClient).
	userName string
}

// AuthRequestInfoFromConfig snapshots client-go's complete impersonation
// predicate. Any populated field causes client-go to install its impersonating
// transport wrapper, including configurations that set only UID, Groups, or Extra.
func AuthRequestInfoFromConfig(cfg *rest.Config) AuthRequestInfo {
	if cfg == nil {
		return AuthRequestInfo{}
	}
	impersonate := cfg.Impersonate
	return AuthRequestInfo{impersonated: impersonate.UserName != "" ||
		impersonate.UID != "" ||
		len(impersonate.Groups) != 0 ||
		len(impersonate.Extra) != 0,
		userName: impersonate.UserName}
}

// IsImpersonated reports the construction-time impersonation characteristic.
func (i AuthRequestInfo) IsImpersonated() bool { return i.impersonated }

// ImpersonatedUser is the user the client impersonates ("" when none).
func (i AuthRequestInfo) ImpersonatedUser() string { return i.userName }

// AuthFailureKind describes the global projection, if any, appropriate for a
// Kubernetes request failure.
type AuthFailureKind uint8

const (
	AuthFailureNone AuthFailureKind = iota
	AuthFailureSignInExpired
	AuthFailureBaseCredentials
	AuthFailureRequestForbidden
)

// AuthFailureResult keeps the typed Kubernetes cause together with its projection
// kind. Service-specific wrappers are reduced to their StatusError when available;
// sign-in errors retain both the sentinel and original error tree via errors.Join.
type AuthFailureResult struct {
	Kind AuthFailureKind
	Err  error
}

// ClassifyAuthFailure applies the shared request-aware auth contract. requestInfo
// must be captured from the rest.Config used to build the failing client. Remote
// clusters (IsRemoteCluster) take classifyRemoteAuthFailure and never classify as
// sign-in expired; kubeconfig and embedded clusters keep the credential contract.
func (cm *ClusterManager) ClassifyAuthFailure(
	err error,
	clusterID string,
	requestInfo AuthRequestInfo,
) AuthFailureResult {
	result := AuthFailureResult{Err: err}
	if err == nil || cm == nil {
		return result
	}

	// Remote clusters have no interactive sign-in to expire: their base credential
	// is the provider's, which rotates it. This check must precede the sign-in
	// and timeout-kill branches below, otherwise an unimpersonated background 403
	// would soft-hold every informer of the cluster.
	if cm.IsRemoteCluster(clusterID) {
		return classifyRemoteAuthFailure(err, clusterID)
	}

	// Explicit sign-in identity wins even when the same error tree also contains
	// a typed Forbidden. This preserves the exec no-acquire and timeout contracts.
	if IsSignInExpired(err) {
		result.Kind = AuthFailureSignInExpired
		result.Err = cm.joinSignInExpired(err, clusterID)
		return result
	}

	unauthorized := apierrors.IsUnauthorized(err)
	forbidden := apierrors.IsForbidden(err)
	if forbidden && (requestInfo.IsImpersonated() || isAuthenticatedDenial(err)) {
		// A bare 403 from a client that actually sent impersonation is scoped to
		// that request identity. So is an authorization denial that names the
		// authenticated user: the credentials were accepted — an
		// expired or rejected one gets 401 — and only RBAC refused this request,
		// e.g. a kubeconfig with rights in some namespaces listing cluster-wide.
		// Drain a stale timeout marker so it cannot relabel a later unrelated
		// error after this conclusive authorization response.
		cm.drainTimeoutKill(clusterID)
		result.Kind = AuthFailureRequestForbidden
		result.Err = typedAuthCause(err)
		return result
	}

	if unauthorized || forbidden {
		if cm.isStaticCredCluster(clusterID) {
			// The backend credentials were rejected. Preserve the real Kubernetes
			// error for UNHEALTHY/UNSPECIFIED projection and keep retries enabled.
			cm.drainTimeoutKill(clusterID)
			result.Kind = AuthFailureBaseCredentials
			result.Err = typedAuthCause(err)
			return result
		}
		result.Kind = AuthFailureSignInExpired
		result.Err = cm.joinSignInExpired(err, clusterID)
		return result
	}

	// Connectivity remains authoritative over the ambiguous timeout-kill marker.
	if isConnectivityError(err) {
		cm.drainTimeoutKill(clusterID)
		return result
	}

	if cm.execAuthEngine != nil && cm.execAuthEngine.LastKillWasTimeout(clusterID) {
		result.Kind = AuthFailureSignInExpired
		result.Err = cm.joinSignInExpired(err, clusterID)
	}
	return result
}

// anonymousUser is the name the apiserver gives a request whose credentials were
// absent or not accepted by any authenticator (anonymous auth enabled). Its 403
// says nothing about the user's RBAC, so it keeps the credential contract.
const anonymousUser = "system:anonymous"

// authorizationDenialPattern matches the apiserver authorizer's denial text,
// `<resource> is forbidden: User "<name>" cannot <verb> …` or, for a
// non-resource path, `forbidden: User "<name>" cannot <verb> path …`
// (k8s.io/apiserver endpoints/handlers/responsewriters forbiddenMessage, the
// name quoted with %q). Admission refusals (quota, PodSecurity, a missing
// ServiceAccount) carry no such clause and do not match.
var authorizationDenialPattern = regexp.MustCompile(`forbidden: User ("(?:[^"\\]|\\.)*") cannot `)

// authorizationDenialUser returns the user named by a 403 Status from the
// apiserver authorizer, and whether the error is such a denial at all.
func authorizationDenialUser(err error) (string, bool) {
	var statusErr *apierrors.StatusError
	if !errors.As(err, &statusErr) || statusErr.ErrStatus.Reason != metav1.StatusReasonForbidden {
		return "", false
	}
	match := authorizationDenialPattern.FindStringSubmatch(statusErr.ErrStatus.Message)
	if match == nil {
		return "", false
	}
	user, unquoteErr := strconv.Unquote(match[1])
	if unquoteErr != nil {
		return "", false
	}
	return user, true
}

// isAuthenticatedDenial reports whether err is an authorization denial for a
// named, authenticated user — proof that the request's credentials were valid.
// An anonymous or nameless denial is not: it may come from credentials that were
// never accepted.
func isAuthenticatedDenial(err error) bool {
	user, ok := authorizationDenialUser(err)
	return ok && user != "" && user != anonymousUser
}

// typedAuthCause unwraps service-specific classified errors, such as
// KubeletStatsError, to the Kubernetes StatusError whose diagnostic should be
// stored in cluster health. A direct StatusError is returned unchanged.
func typedAuthCause(err error) error {
	var statusErr *apierrors.StatusError
	if errors.As(err, &statusErr) {
		return statusErr
	}
	return err
}

// classifyRemoteAuthFailure is the remote-cluster leg of ClassifyAuthFailure. It
// never yields AuthFailureSignInExpired, so no caller can soft-hold the cluster:
//   - 401: the provider's credential was rejected. AuthFailureBaseCredentials
//     keeps retries on; the rotation itself belongs to the provider.
//   - 403, impersonated or not: AuthFailureRequestForbidden. Beyond impersonation
//     the remote credential reads only what the remote side grants it, so an
//     unimpersonated background call outside that is refused by policy, not by
//     a stale credential. RequestForbidden is the existing request-local kind:
//     ProjectDataPathAuthFailure ignores it and the validator marks it so
//     processValidationResult leaves global health alone.
//   - anything else: AuthFailureNone with the cause intact.
//
// The informer's soft-hold trigger inspects the error tree, not just Kind, so the
// result never carries the sign-in sentinel. Status errors are reduced to their
// typed cause; a sentinel with no Kubernetes status (never produced by a remote
// transport, which has no exec plugin) is flattened to its message.
func classifyRemoteAuthFailure(err error, clusterID string) AuthFailureResult {
	switch {
	case apierrors.IsUnauthorized(err):
		return AuthFailureResult{Kind: AuthFailureBaseCredentials, Err: remoteAuthCause(typedAuthCause(err), clusterID)}
	case apierrors.IsForbidden(err):
		return AuthFailureResult{Kind: AuthFailureRequestForbidden, Err: remoteAuthCause(typedAuthCause(err), clusterID)}
	}
	return AuthFailureResult{Err: remoteAuthCause(err, clusterID)}
}

// remoteAuthCause returns err unchanged unless its tree carries the sign-in
// sentinel, in which case only the diagnostic text survives.
func remoteAuthCause(err error, clusterID string) error {
	if !IsSignInExpired(err) {
		return err
	}
	return fmt.Errorf("remote cluster %q: %s", clusterID, err.Error())
}

func (cm *ClusterManager) joinSignInExpired(err error, clusterID string) error {
	return fmt.Errorf("cluster %q sign-in expired: %w", clusterID, errors.Join(errSignInExpired, err))
}

func (cm *ClusterManager) drainTimeoutKill(clusterID string) {
	if cm.execAuthEngine != nil {
		_ = cm.execAuthEngine.LastKillWasTimeout(clusterID)
	}
}

// InspectAuthRequestInfo returns a disarm-safe, certificate-I/O-free snapshot of
// the stored profile. It is an adapter for base/background callers that do not
// retain their construction-time rest.Config; request-aware callers should pass
// AuthRequestInfoFromConfig(actualConfig) directly.
func (cm *ClusterManager) InspectAuthRequestInfo(clusterID string) (AuthRequestInfo, bool) {
	if cm == nil {
		return AuthRequestInfo{}, false
	}
	cfg, err := cm.rawRestConfigForContext(clusterID, profileInspect)
	if err != nil || cfg == nil {
		return AuthRequestInfo{}, false
	}
	return AuthRequestInfoFromConfig(cfg), true
}

// ProjectDataPathAuthFailure applies only the global side effect selected by the
// classification result. Request-local Forbidden and unrelated failures are no-ops.
func (cm *ClusterManager) ProjectDataPathAuthFailure(clusterID string, result AuthFailureResult) {
	if cm == nil || result.Err == nil {
		return
	}
	switch result.Kind {
	case AuthFailureSignInExpired:
		cm.softHoldOnSignInExpired(clusterID, result.Err)
	case AuthFailureBaseCredentials:
		cm.RecordProbeResult(clusterID, result.Err)
	}
}

// requestForbiddenValidationError lets the existing validator worker pipeline
// carry a request-local denial without turning it into a global health verdict.
// Error and Unwrap preserve the original Kubernetes diagnostic and typed cause.
type requestForbiddenValidationError struct{ cause error }

func (e *requestForbiddenValidationError) Error() string { return e.cause.Error() }
func (e *requestForbiddenValidationError) Unwrap() error { return e.cause }

func markRequestForbiddenForValidation(err error) error {
	return &requestForbiddenValidationError{cause: err}
}

func isRequestForbiddenValidationError(err error) bool {
	var target *requestForbiddenValidationError
	return errors.As(err, &target)
}
