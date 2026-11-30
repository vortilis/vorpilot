// object_informer.go — informers on one object: a detail
// page's subscription (metadata.name=<name>) gets an entry whose LIST and WATCH
// carry that field selector, so the API server sends only the object and the
// hub caches only it, instead of the whole namespace. Built-in types and CRDs
// serve the selector; an aggregated API may not, so a non-built-in type is
// probed once per cluster/GVR and, when refused, the caller keeps the
// namespace informer (ErrObjectSelectorUnsupported). Object entries leave after
// a short idle TTL (objectTTL): each holds an API connection of its own. They
// keep the whole object: a list entry's trim (list_trim.go) skips them.
package informer

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/fields"
	"vortilis.com/vorpilot/internal/identity"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// ErrObjectSelectorUnsupported: the resource's API server does not serve a
// metadata.name field selector (an aggregated API); use GetOrCreate.
var ErrObjectSelectorUnsupported = errors.New("metadata.name field selector not supported")

// objectProbeTimeout bounds the one probe LIST per non-built-in cluster/GVR.
const objectProbeTimeout = 10 * time.Second

// GetOrCreateObject is GetOrCreate for one object: the entry's LIST and WATCH
// carry metadata.name=name and the name is part of the key. Access gate,
// identity, refCount, revive and credential swap are GetOrCreate's; the idle
// TTL is objectTTL. ErrObjectSelectorUnsupported when the server refuses the
// selector for this resource. Reads with Scout's own credential. No production
// path opens a Scout-credential object entry today (detail pages go through
// GetOrCreateObjectAs); kept for this package's tests.
func (p *InformerPool) GetOrCreateObject(ctx context.Context, clusterName, resourceType, namespace, name string) (*ManagedInformer, error) {
	return p.getOrCreateObject(ctx, clusterName, resourceType, namespace, name, nil)
}

// GetOrCreateObjectAs is GetOrCreateObject with the identity the caller has
// chosen, as GetOrCreateAs: ctx answers the visibility gate, id
// keys the entry, reads it and probes the selector.
func (p *InformerPool) GetOrCreateObjectAs(ctx context.Context, clusterName, resourceType, namespace, name string, id Identity) (*ManagedInformer, error) {
	return p.getOrCreateObject(ctx, clusterName, resourceType, namespace, name, &id)
}

func (p *InformerPool) getOrCreateObject(
	ctx context.Context,
	clusterName, resourceType, namespace, name string,
	identity *Identity,
) (*ManagedInformer, error) {
	p.metrics.GetOrCreateCalls.Inc()
	if strings.Contains(resourceType, projectionSeparator) || name == "" {
		return nil, fmt.Errorf("invalid object informer %q/%q", resourceType, name)
	}
	if err := p.clusterManager.CheckAccess(ctx, clusterName); err != nil {
		return nil, restConfigError(clusterName, err)
	}
	probeCtx, identityKey := ctx, ""
	if identity != nil {
		if err := p.checkChosenIdentity(ctx, clusterName, *identity); err != nil {
			return nil, err
		}
		probeCtx, identityKey = identity.Context(ctx), identity.Key()
	}
	selector := fields.OneTermEqualSelector("metadata.name", name).String()
	supported, err := p.objectSelectorSupported(probeCtx, clusterName, resourceType, namespace, identityKey, selector)
	if err != nil {
		return nil, err
	}
	if !supported {
		return nil, ErrObjectSelectorUnsupported
	}
	key := InformerKey{
		ClusterName: clusterName, ResourceType: resourceType, Namespace: namespace, IdentityKey: identityKey, Name: name,
	}.String()
	return p.getOrCreate(ctx, clusterName, resourceType, namespace, identityKey, key,
		entryOptions{fieldSelector: selector, identity: identity})
}

// objectSelectorSupported: built-in types always; any other group is probed
// once per cluster/GVR with a one-item LIST carrying the selector, as the
// informer itself would read (same identity). Only a 400 (the server refused
// the selector) caches "unsupported"; any other error is left to the informer
// to report as it always did, and is not cached.
func (p *InformerPool) objectSelectorSupported(ctx context.Context, clusterName, resourceType, namespace, identityKey, selector string) (bool, error) {
	gvr, err := p.clusterManager.ParseGVRContext(ctx, clusterName, resourceType)
	if err != nil {
		return false, fmt.Errorf("failed to parse resource type %q: %w", resourceType, err)
	}
	if protobufBuiltIn(gvr.GroupVersion()) {
		return true, nil
	}
	cacheKey := clusterName + "|" + gvr.String()
	if known, ok := p.objectSelectorChecked.Load(cacheKey); ok {
		return known.(bool), nil
	}
	if identityKey == "" {
		ctx = identity.ContextWithoutIdentity(ctx)
	}
	// Not judged by checkIdentityActed: the probe reads one item only to learn
	// whether the selector is served, and only a 400 or a success is cached —
	// what a client that does not act as the identity could read never reaches
	// anyone. The informer's own build is judged.
	clients, closeIdle, _, err := p.informerDynamicClient(ctx, clusterName)
	if err != nil {
		return false, err
	}
	if closeIdle != nil {
		defer closeIdle()
	}
	resource := clients.dynamic.Resource(gvr)
	probeCtx, cancel := context.WithTimeout(ctx, objectProbeTimeout)
	defer cancel()
	if namespace != "" {
		_, err = resource.Namespace(namespace).List(probeCtx, metav1.ListOptions{FieldSelector: selector, Limit: 1})
	} else {
		_, err = resource.List(probeCtx, metav1.ListOptions{FieldSelector: selector, Limit: 1})
	}
	supported, known := objectProbeVerdict(err)
	if known {
		p.objectSelectorChecked.Store(cacheKey, supported)
	}
	if !supported {
		p.logger.TypedWithFields(logpkg.LogTypeInformer, map[string]any{
			"cluster": clusterName, "resource": gvr.String(), "error": err.Error(),
		}).Info("metadata.name field selector refused: detail pages of this resource read the namespace informer")
	}
	return supported, nil
}

// objectProbeVerdict reads the probe LIST's answer: success — supported; a 400
// — refused; both are answers about the format and get cached (known). Any
// other error says nothing about it: supported, not cached.
func objectProbeVerdict(err error) (supported, known bool) {
	switch {
	case err == nil:
		return true, true
	case apierrors.IsBadRequest(err):
		return false, true
	}
	return true, false
}
