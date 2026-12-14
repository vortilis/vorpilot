// Package k8sstatus maps the error of a request served against a Kubernetes
// cluster to the gRPC code a client acts on: Kubernetes API status errors,
// what an extension's classifiers recognise, and context ends.
// Service entry points use it instead of a blanket
// codes.Internal, so a client can tell an unreachable cluster (Unavailable)
// from a denied request (PermissionDenied). A cluster visibility policy that is
// not loaded yet is Unavailable; a cluster hidden by it carries the
// missing-context sentinel and maps as an absent context (NotFound).
//
// A cluster that rejects Scout's own credentials (HTTP 401) never becomes
// codes.Unauthenticated: that code means the caller's session is invalid, and
// the VorP web client signs the user out on it. Nor is it PermissionDenied,
// which clients read as missing RBAC (a namespace view hides such kinds). On a
// direct cluster the kubeconfig credential needs a new sign-in
// (FailedPrecondition, as for a cluster that is not ready); an extension's
// remote cluster, whose credential rotates, answers its own 401 through a
// classifier (Unavailable). The same holds for an Unauthenticated gRPC status
// found in the error chain: it describes one of Scout's own credentials, never
// the caller's session. A client that must tell that FailedPrecondition from a
// cluster not ready yet reads ClusterCredentialsRejected in the text.
//
// The package knows no access provider: it reads the clusteraccess
// categories — among them a visibility policy not loaded yet, Unavailable
// — and the parts that know more (an extension's remote clusters and their
// credentials) are plugged in as Classifiers (SetClassifiers) by the
// application at start-up.
package k8sstatus

import (
	"context"
	"errors"
	"net"
	"net/url"
	"sync/atomic"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	apierrors "k8s.io/apimachinery/pkg/api/errors"

	"vortilis.com/vorpilot/internal/clusteraccess"
	"vortilis.com/vorpilot/internal/kubernetes"
)

// Classifier maps an error it recognises to a gRPC code, reporting false for
// any other error. clusterID is the cluster the request was served against
// ("" when none): an extension that serves remote clusters answers their 401
// itself (UnauthorizedCode). It must be cheap and safe for concurrent use.
type Classifier func(err error, clusterID string) (codes.Code, bool)

// classifiers holds the plugged-in classifiers, replaced whole by
// SetClassifiers and read lock-free by every mapping.
var classifiers atomic.Pointer[[]Classifier]

// SetClassifiers replaces the plugged-in classifiers; they run in order right
// after the core's sentinels (cancellation and the clusteraccess categories)
// and before any status, API or transport rule. The application calls it once
// at start-up, before serving; calling it again (another App in the same
// process, tests) replaces the set instead of adding to it.
func SetClassifiers(cs ...Classifier) {
	set := append([]Classifier(nil), cs...)
	classifiers.Store(&set)
}

// Errorf returns a status error whose code is Code(err, clusterID,
// codes.Internal) and whose message is the formatted text.
func Errorf(err error, clusterID string, format string, args ...any) error {
	return status.Errorf(Code(err, clusterID, codes.Internal), format, args...)
}

// Code returns the gRPC code for err, or fallback when err carries no
// recognizable meaning. clusterID only selects the code of a 401 (see
// UnauthorizedCode). An error that already carries a gRPC status keeps its
// code, unless a Scout sentinel in the same chain says more or the code is
// Unauthenticated.
func Code(err error, clusterID string, fallback codes.Code) codes.Code {
	if err == nil {
		return codes.OK
	}
	if code, ok := Known(err, clusterID); ok {
		return code
	}
	return fallback
}

// Known returns the code for err and true when err carries a recognizable
// meaning, or false where Code would use its fallback. Mappers that also match
// error text call it before their text rules, so a Scout sentinel or a
// transport failure is never classified by its words: "credential was
// invalidated" is not an invalid argument.
func Known(err error, clusterID string) (codes.Code, bool) {
	if err == nil {
		return codes.OK, false
	}
	// Order matters: Scout's own sentinels first, then an explicit status, the
	// API server's answer, and only then the absence of any answer. A sentinel
	// outranks a status because the status may be the answer to Scout's own
	// call for a credential: an unavailable credential joined with the
	// PermissionDenied of that call is an unreachable cluster, not missing RBAC.
	// A failed type resolution comes last, after the cause it wraps.
	for _, classify := range []func(error, string) (codes.Code, bool){sentinelCode, statusCode, apiStatusCode, transportCode, resolutionCode} {
		if code, ok := classify(err, clusterID); ok {
			return code, true
		}
	}
	return codes.OK, false
}

// statusCode keeps the code of an error that already carries a gRPC status.
// Unauthenticated becomes the cluster 401 code: it would sign the VorP user
// out, and in a cluster request's chain it is a rejected Scout credential.
func statusCode(err error, clusterID string) (codes.Code, bool) {
	var grpcErr interface{ GRPCStatus() *status.Status }
	if !errors.As(err, &grpcErr) {
		return codes.OK, false
	}
	switch code := grpcErr.GRPCStatus().Code(); code {
	case codes.OK, codes.Unknown:
		return codes.OK, false
	case codes.Unauthenticated:
		return UnauthorizedCode(clusterID), true
	default:
		return code, true
	}
}

// sentinelCode classifies cancellation, the clusteraccess categories, the
// plugged-in classifiers and a missing cluster context, in that order.
//
// A visibility policy not loaded yet is transient, so it is
// Unavailable — never a missing cluster, and never classified by whatever wraps
// it (a discovery failure, a status), which is why it is a sentinel here.
func sentinelCode(err error, clusterID string) (codes.Code, bool) {
	switch {
	case errors.Is(err, context.Canceled):
		return codes.Canceled, true
	case errors.Is(err, clusteraccess.ErrRevoked):
		return codes.PermissionDenied, true
	case errors.Is(err, clusteraccess.ErrUnavailable):
		return codes.Unavailable, true
	case errors.Is(err, clusteraccess.ErrExhausted):
		return codes.ResourceExhausted, true
	case errors.Is(err, clusteraccess.ErrVisibilityNotLoaded):
		return codes.Unavailable, true
	}
	if code, ok := pluggedCode(err, clusterID); ok {
		return code, true
	}
	if errors.Is(err, kubernetes.ErrClusterContextNotFound) {
		return codes.NotFound, true
	}
	return codes.OK, false
}

// resolutionCode classifies a failed resource-type resolution. It runs
// last: the cause inside a discovery failure — a direct cluster's 401 that
// asks for a new sign-in, a revoked credential, a timeout — keeps its own
// code. A cause nothing recognises (an empty answer, a partial one without the
// type, a stopped resolver) becomes Unavailable, and a type the cluster does
// not serve NotFound — both used to end as Internal.
func resolutionCode(err error, _ string) (codes.Code, bool) {
	switch {
	case errors.Is(err, kubernetes.ErrResourceTypeNotFound):
		return codes.NotFound, true
	case errors.Is(err, kubernetes.ErrDiscoveryUnavailable):
		return codes.Unavailable, true
	}
	return codes.OK, false
}

// apiStatusCode classifies a Kubernetes API server status error.
func apiStatusCode(err error, clusterID string) (codes.Code, bool) {
	switch {
	case apierrors.IsForbidden(err):
		return codes.PermissionDenied, true
	case apierrors.IsUnauthorized(err):
		return UnauthorizedCode(clusterID), true
	case apierrors.IsNotFound(err):
		return codes.NotFound, true
	case apierrors.IsConflict(err):
		return codes.Aborted, true
	case apierrors.IsAlreadyExists(err):
		return codes.AlreadyExists, true
	case apierrors.IsInvalid(err), apierrors.IsBadRequest(err):
		return codes.InvalidArgument, true
	case apierrors.IsServiceUnavailable(err), apierrors.IsTooManyRequests(err),
		apierrors.IsTimeout(err), apierrors.IsServerTimeout(err):
		return codes.Unavailable, true
	}
	return codes.OK, false
}

// transportCode classifies a request that got no HTTP response at all: a
// deadline, or a dial, tunnel, TLS or connection failure.
func transportCode(err error, _ string) (codes.Code, bool) {
	var urlErr *url.Error
	var netErr net.Error
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		// Checked before net.Error: context.DeadlineExceeded implements it.
		return codes.DeadlineExceeded, true
	case errors.As(err, &urlErr), errors.As(err, &netErr):
		return codes.Unavailable, true
	}
	return codes.OK, false
}

// pluggedCode runs the plugged-in classifiers in order; the first that
// recognises err answers.
func pluggedCode(err error, clusterID string) (codes.Code, bool) {
	if set := classifiers.Load(); set != nil {
		for _, classify := range *set {
			if code, ok := classify(err, clusterID); ok {
				return code, true
			}
		}
	}
	return codes.OK, false
}

// canonicalUnauthorized is the 401 UnauthorizedCode asks the classifiers
// about.
var canonicalUnauthorized = apierrors.NewUnauthorized("the cluster rejected Scout's credentials")

// ClusterCredentialsRejected is the text a status carries when the cluster
// rejected Scout's credentials and Code made that FailedPrecondition
// (CredentialsRejected): the code alone is also a cluster not ready yet, which
// a client retries, while a rejected credential needs a new sign-in first. The
// VorP client matches this text (CLUSTER_CREDENTIALS_REJECTED in
// frontend/src/services/adapters/logStreamErrors.ts); keep the two the same.
const ClusterCredentialsRejected = "the cluster rejected its credentials"

// CredentialsRejected reports whether err is the cluster's refusal of Scout's
// own credentials (HTTP 401, or an Unauthenticated status in the chain) that
// Code answers with FailedPrecondition: a direct cluster's kubeconfig
// credential that needs a new sign-in. A remote cluster's 401, which a
// classifier makes Unavailable (its credential rotates), is not.
func CredentialsRejected(err error, clusterID string) bool {
	if Code(err, clusterID, codes.Internal) != codes.FailedPrecondition {
		return false
	}
	if apierrors.IsUnauthorized(err) {
		return true
	}
	var grpcErr interface{ GRPCStatus() *status.Status }
	return errors.As(err, &grpcErr) && grpcErr.GRPCStatus().Code() == codes.Unauthenticated
}

// UnauthorizedCode is the code for a cluster that rejected Scout's own
// credentials (HTTP 401): FailedPrecondition — the kubeconfig credential needs
// a new sign-in — unless a plugged-in classifier answers a 401 of clusterID
// itself (an extension's remote cluster, whose credential rotates:
// Unavailable). Never Unauthenticated: the caller stays signed in.
func UnauthorizedCode(clusterID string) codes.Code {
	if code, ok := pluggedCode(canonicalUnauthorized, clusterID); ok {
		return code
	}
	return codes.FailedPrecondition
}
