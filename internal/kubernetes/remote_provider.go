// remote_provider.go defines the explicit rest.Config source boundary for
// remote clusters — clusters an extension serves outside the kubeconfig —
// without changing direct kubeconfig context identity. The provider also owns
// the shape of their keys (OwnsRemoteCluster): the core knows no key format, so
// a process without a provider has no remote cluster at all, and a provider
// that is installed answers for every key it serves wherever the core asks.
package kubernetes

import (
	"context"

	"k8s.io/client-go/rest"
)

// RemoteRestConfigProfile describes only the lifetime of the client that will
// be built from the returned config. Authentication policy remains caller-owned.
type RemoteRestConfigProfile uint8

const (
	RemoteRestConfigProfileRequest RemoteRestConfigProfile = iota
	RemoteRestConfigProfileLongLived
)

// RemoteRestConfigProvider resolves remote cluster IDs. handled=false lets
// ClusterManager preserve the existing not-found result for unknown direct
// contexts. Implementations must return a caller-owned config when
// handled=true.
type RemoteRestConfigProvider interface {
	// OwnsRemoteCluster reports whether clusterID has the shape of a key this
	// provider serves — syntactic only: it says nothing about whether such a
	// cluster exists now, so a hidden or revoked one answers like any other.
	// Cheap, no I/O, safe for concurrent use; a kubeconfig context of the same
	// name still wins (ClusterManager.IsRemoteCluster). It is also the
	// membership the visibility gate decides by, so ClusterManager offers
	// ResolveRemoteRestConfig only keys the provider owns: a config is never
	// served for a key the gate was not asked about.
	OwnsRemoteCluster(clusterID string) bool
	ResolveRemoteRestConfig(context.Context, string, RemoteRestConfigProfile) (*rest.Config, bool, error)
}

// remoteProviderBox lets the interface value live behind an atomic.Pointer, as
// accessGateBox does; a box published once is never mutated.
type remoteProviderBox struct {
	provider RemoteRestConfigProvider
}

// SetRemoteRestConfigProvider installs the provider before application startup
// (nil removes it). Existing kubeconfig/embedded contexts always take
// precedence at resolve time.
func (cm *ClusterManager) SetRemoteRestConfigProvider(provider RemoteRestConfigProvider) {
	if provider == nil {
		cm.remoteProviderBox.Store(nil)
		return
	}
	cm.remoteProviderBox.Store(&remoteProviderBox{provider: provider})
}

// remoteProvider is the installed provider, nil without one. Lock-free.
func (cm *ClusterManager) remoteProvider() RemoteRestConfigProvider {
	if cm == nil {
		return nil
	}
	if box := cm.remoteProviderBox.Load(); box != nil {
		return box.provider
	}
	return nil
}

// IsRemoteClusterKey reports whether clusterID has the shape of a key the
// installed provider serves, whether or not a kubeconfig context has that name.
// False without a provider. Nil-safe.
func (cm *ClusterManager) IsRemoteClusterKey(clusterID string) bool {
	provider := cm.remoteProvider()
	return provider != nil && provider.OwnsRemoteCluster(clusterID)
}

// IsRemoteCluster reports whether clusterID addresses a remote cluster served
// through the provider: a key it owns that no kubeconfig/embedded context has
// — execRestConfig's exact-name priority, so a direct context of any name
// keeps its direct semantics. Without a provider nothing is remote. No cluster
// list is consulted: an unknown or revoked id of the provider's shape still
// resolves through it, never through kubeconfig. Nil-safe and cheap.
func (cm *ClusterManager) IsRemoteCluster(clusterID string) bool {
	return cm.IsRemoteClusterKey(clusterID) && !cm.clusterExists(clusterID)
}

// resolveRemoteRestConfig offers clusterID to the provider only when the
// provider owns it — the membership the visibility gate decided by
// (AccessKey) — so a provider that would answer any key still serves nothing
// the gate did not see. handled=false otherwise.
func (cm *ClusterManager) resolveRemoteRestConfig(ctx context.Context, clusterID string, profile transportProfile) (*rest.Config, bool, error) {
	provider := cm.remoteProvider()
	if provider == nil || !provider.OwnsRemoteCluster(clusterID) {
		return nil, false, nil
	}
	remoteProfile := RemoteRestConfigProfileRequest
	if profile == profileLongLived {
		remoteProfile = RemoteRestConfigProfileLongLived
	}
	return provider.ResolveRemoteRestConfig(ctx, clusterID, remoteProfile)
}
