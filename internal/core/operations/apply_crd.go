// Package operations — apply_crd.go: objects of a CustomResourceDefinition
// applied earlier in the same manifest.
//
// A document's resource type comes from discovery (ResolveKindContext). A CRD
// created a moment ago in the same request is not there yet — discovery lags
// behind the CRD, and `kubectl apply` refuses the same manifest for that reason
// ("ensure CRDs are installed first"). The removed plural guess sometimes won
// that race. Here the CRD document itself names the type exactly: its group,
// spec.names.kind and spec.names.plural. An object of that Kind later in the
// manifest takes the plural from the CRD and waits until the CRD is Established
// (SCOUT_APPLY_CRD_ESTABLISH_TIMEOUT), polling every
// SCOUT_APPLY_CRD_ESTABLISH_POLL_INTERVAL.
//
// The outcome of the wait is kept per CRD, so a manifest waits at most once per
// CRD: later objects of an established CRD go straight on, those of a CRD that
// never became Established fail at once with the same error. A caller who may
// not read the CRD (Forbidden / Unauthorized) gets the discovery path instead,
// as before the CRD was recorded.
//
// Only for real applies: a dry-run creates no CRD, so its objects resolve
// through discovery as before (and fail, as with kubectl; the client treats
// that refusal as expected).
package operations

import (
	"context"
	"fmt"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/dynamic"

	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// Defaults when the handler is built without configuration (tests); the
// running Scout gets SCOUT_APPLY_CRD_ESTABLISH_TIMEOUT / _POLL_INTERVAL from
// config.Config, whose defaults are the same values.
const (
	DefaultCRDEstablishTimeout      = 10 * time.Second
	DefaultCRDEstablishPollInterval = 200 * time.Millisecond
)

var crdGVR = schema.GroupVersionResource{Group: "apiextensions.k8s.io", Version: "v1", Resource: "customresourcedefinitions"}

// crdWait is the outcome of waiting for one CRD.
type crdWait int

const (
	crdNotWaited crdWait = iota
	crdReady
	crdNotReady   // never Established within the timeout: later objects fail at once
	crdUnreadable // the caller may not read the CRD: later objects use discovery
)

// declaredKind is a type a CRD of this request defines, and how waiting for
// that CRD ended.
type declaredKind struct {
	plural  string
	crdName string
	wait    crdWait
	waitErr error // with crdNotReady
}

// declaredKinds maps "{group}/{Kind}" to the CRD that defines it. Written and
// read by one request's sequential document loop only (applyManifestResources),
// so it needs no lock.
type declaredKinds map[string]*declaredKind

type declaredKindsKey struct{}

// withDeclaredKinds carries the request's declared kinds to applyResource
// through the document loop's context, so the per-document call chain (and its
// tests) keep their signatures.
func withDeclaredKinds(ctx context.Context, kinds declaredKinds) context.Context {
	return context.WithValue(ctx, declaredKindsKey{}, kinds)
}

func declaredKindsFrom(ctx context.Context) declaredKinds {
	kinds, _ := ctx.Value(declaredKindsKey{}).(declaredKinds)
	return kinds
}

// SetCRDEstablishWait sets the wait for a CRD applied earlier in the same
// manifest: its bound and how often the CRD is read. Zero or less keeps the
// default. Call once at wiring, before the handler serves requests.
func (h *OperationHandler) SetCRDEstablishWait(timeout, pollInterval time.Duration) {
	h.crdEstablishTimeout = timeout
	h.crdEstablishPollInterval = pollInterval
}

func (h *OperationHandler) crdWaitTimeout() time.Duration {
	if h.crdEstablishTimeout > 0 {
		return h.crdEstablishTimeout
	}
	return DefaultCRDEstablishTimeout
}

func (h *OperationHandler) crdPollInterval() time.Duration {
	if h.crdEstablishPollInterval > 0 {
		return h.crdEstablishPollInterval
	}
	return DefaultCRDEstablishPollInterval
}

// recordDeclaredKind notes the type a successfully applied CRD document
// defines. Other documents, incomplete CRDs and a CRD whose name is not
// "<plural>.<group>" (the API server refuses those anyway) are ignored.
func recordDeclaredKind(kinds declaredKinds, resource *unstructured.Unstructured) {
	if kinds == nil || resource.GetKind() != "CustomResourceDefinition" {
		return
	}
	gv, err := schema.ParseGroupVersion(resource.GetAPIVersion())
	if err != nil || gv.Group != crdGVR.Group {
		return
	}
	group, _, _ := unstructured.NestedString(resource.Object, "spec", "group")
	kind, _, _ := unstructured.NestedString(resource.Object, "spec", "names", "kind")
	plural, _, _ := unstructured.NestedString(resource.Object, "spec", "names", "plural")
	if group == "" || kind == "" || plural == "" || resource.GetName() != plural+"."+group {
		return
	}
	kinds[group+"/"+kind] = &declaredKind{plural: plural, crdName: resource.GetName()}
}

// documentGVR resolves a document's GVR: from a CRD applied earlier in this
// request when it defines the document's Kind (once that CRD is Established),
// otherwise through discovery (getGVRFromResource).
func (h *OperationHandler) documentGVR(
	ctx context.Context,
	clusterID string,
	client dynamic.Interface,
	resource *unstructured.Unstructured,
) (schema.GroupVersionResource, error) {
	gv, err := schema.ParseGroupVersion(resource.GetAPIVersion())
	if err != nil {
		return schema.GroupVersionResource{}, fmt.Errorf("invalid apiVersion %s: %w", resource.GetAPIVersion(), err)
	}
	declared := declaredKindsFrom(ctx)[gv.Group+"/"+resource.GetKind()]
	if declared == nil {
		return h.getGVRFromResource(ctx, clusterID, resource)
	}
	if declared.wait == crdNotWaited {
		if err := h.waitCRDEstablished(ctx, client, declared); err != nil {
			return schema.GroupVersionResource{}, err
		}
	}
	switch declared.wait {
	case crdReady:
		return gv.WithResource(declared.plural), nil
	case crdNotReady:
		return schema.GroupVersionResource{}, declared.waitErr
	default: // crdUnreadable
		return h.getGVRFromResource(ctx, clusterID, resource)
	}
}

// waitCRDEstablished polls the CRD until it is Established under the names the
// manifest gave it, within crdWaitTimeout and the request context, and records
// the outcome on declared. A canceled request is returned (and not recorded);
// the other outcomes are recorded and leave the error to documentGVR.
func (h *OperationHandler) waitCRDEstablished(ctx context.Context, client dynamic.Interface, declared *declaredKind) error {
	timeout := h.crdWaitTimeout()
	var lastProblem string
	err := wait.PollUntilContextTimeout(ctx, h.crdPollInterval(), timeout, true,
		func(ctx context.Context) (bool, error) {
			crd, err := client.Resource(crdGVR).Get(ctx, declared.crdName, metav1.GetOptions{})
			if apierrors.IsForbidden(err) || apierrors.IsUnauthorized(err) {
				return false, err // stop: reading the CRD is not allowed
			}
			if err != nil {
				lastProblem = err.Error()
				return false, nil // not visible yet, or a transient error: poll again
			}
			ready, problem := crdEstablishedAs(crd, declared)
			lastProblem = problem
			return ready, nil
		})
	switch {
	case err == nil:
		declared.wait = crdReady
		h.logger.TypedDebugf(logpkg.LogTypeKubernetes, "CustomResourceDefinition %s established", declared.crdName)
	case apierrors.IsForbidden(err) || apierrors.IsUnauthorized(err):
		declared.wait = crdUnreadable
	case ctx.Err() != nil:
		return ctx.Err()
	default:
		declared.wait = crdNotReady
		declared.waitErr = fmt.Errorf("CustomResourceDefinition %s was not established within %s: %s",
			declared.crdName, timeout, lastProblem)
		h.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"crd":   declared.crdName,
			"error": declared.waitErr.Error(),
		}).Warn("CustomResourceDefinition of the manifest not established")
	}
	return nil
}

// crdEstablishedAs reports whether the CRD is Established and the API server
// accepted the names the manifest declared; otherwise why not, for the error.
func crdEstablishedAs(crd *unstructured.Unstructured, declared *declaredKind) (bool, string) {
	conditions, _, _ := unstructured.NestedSlice(crd.Object, "status", "conditions")
	established, problem := false, "condition Established not reported yet"
	for _, item := range conditions {
		condition, ok := item.(map[string]any)
		if !ok {
			continue
		}
		switch {
		case condition["type"] == "Established" && condition["status"] == "True":
			established = true
		case condition["type"] == "NamesAccepted" && condition["status"] == "False":
			return false, fmt.Sprintf("names not accepted: %v", condition["message"])
		case condition["type"] == "Established":
			problem = fmt.Sprintf("Established %v: %v", condition["status"], condition["message"])
		}
	}
	if !established {
		return false, problem
	}
	plural, _, _ := unstructured.NestedString(crd.Object, "status", "acceptedNames", "plural")
	if plural != "" && plural != declared.plural {
		return false, fmt.Sprintf("accepted plural %q differs from %q", plural, declared.plural)
	}
	return true, ""
}
