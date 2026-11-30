// Package kubernetes - cluster_diff.go
//
// ClusterChange type and diffing logic used by the kubeconfig file watcher
// to detect added/modified/removed clusters across reloads.
//
//   - ClusterChange + String: typed change record with human-readable printer
//   - diffClusters: map comparison → []ClusterChange
//   - detectChangeType: classifies MODIFIED into CONFIGURATION / METADATA /
//     STATUS_ONLY (determines whether cache invalidation is required)
//   - isCriticalChange: predicate for invalidation-worthy changes
package kubernetes

import (
	"fmt"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

// ClusterChange describes a change to a cluster.
type ClusterChange struct {
	ClusterID  string                        // Cluster ID (context name)
	Action     pbv1.ClusterUpdate_Action     // ADDED, MODIFIED, REMOVED
	ChangeType pbv1.ClusterUpdate_ChangeType // Change type for MODIFIED
	Old        *Cluster                      // Old state (nil for ADDED)
	New        *Cluster                      // New state (nil for REMOVED)
}

// String returns a readable representation of ClusterChange.
func (cc *ClusterChange) String() string {
	action := "UNKNOWN"
	switch cc.Action {
	case pbv1.ClusterUpdate_ADDED:
		action = "ADDED"
	case pbv1.ClusterUpdate_MODIFIED:
		action = "MODIFIED"
	case pbv1.ClusterUpdate_REMOVED:
		action = "REMOVED"
	}

	if cc.Action == pbv1.ClusterUpdate_MODIFIED {
		changeType := "UNSPECIFIED"
		switch cc.ChangeType {
		case pbv1.ClusterUpdate_CHANGE_TYPE_STATUS_ONLY:
			changeType = "STATUS_ONLY"
		case pbv1.ClusterUpdate_CHANGE_TYPE_METADATA:
			changeType = "METADATA"
		case pbv1.ClusterUpdate_CHANGE_TYPE_CONFIGURATION:
			changeType = "CONFIGURATION"
		}
		return fmt.Sprintf("%s %s (change_type=%s)", action, cc.ClusterID, changeType)
	}

	return fmt.Sprintf("%s %s", action, cc.ClusterID)
}

// diffClusters compares two sets of clusters and returns the changes.
//
// Parameters:
//   - old: the old set of clusters (by context name)
//   - new: the new set of clusters (by context name)
//
// It returns the list of changes:
//   - ADDED: the cluster is in new but not in old
//   - REMOVED: the cluster is in old but not in new
//   - MODIFIED: the cluster is in both, but its parameters changed
//
// Used by the file watcher to find out what changed in kubeconfig.
func diffClusters(old, new map[string]*Cluster) []ClusterChange {
	changes := make([]ClusterChange, 0)

	// Find ADDED and MODIFIED
	for contextName, newCluster := range new {
		oldCluster, existsInOld := old[contextName]

		if !existsInOld {
			// A new cluster
			changes = append(changes, ClusterChange{
				ClusterID:  contextName,
				Action:     pbv1.ClusterUpdate_ADDED,
				ChangeType: pbv1.ClusterUpdate_CHANGE_TYPE_UNSPECIFIED,
				Old:        nil,
				New:        newCluster,
			})
		} else {
			// The cluster exists, check for changes
			changeType := detectChangeType(oldCluster, newCluster)
			if changeType != pbv1.ClusterUpdate_CHANGE_TYPE_UNSPECIFIED {
				changes = append(changes, ClusterChange{
					ClusterID:  contextName,
					Action:     pbv1.ClusterUpdate_MODIFIED,
					ChangeType: changeType,
					Old:        oldCluster,
					New:        newCluster,
				})
			}
		}
	}

	// Find REMOVED
	for contextName, oldCluster := range old {
		if _, existsInNew := new[contextName]; !existsInNew {
			changes = append(changes, ClusterChange{
				ClusterID:  contextName,
				Action:     pbv1.ClusterUpdate_REMOVED,
				ChangeType: pbv1.ClusterUpdate_CHANGE_TYPE_UNSPECIFIED,
				Old:        oldCluster,
				New:        nil,
			})
		}
	}

	return changes
}

// detectChangeType determines the type of change between two states of a cluster.
//
// It returns:
//   - CHANGE_TYPE_CONFIGURATION: the endpoint or certificates changed (critical!)
//   - CHANGE_TYPE_METADATA: name, namespace, username or token changed (not critical, but triggers invalidation)
//   - CHANGE_TYPE_STATUS_ONLY: only the status changed
//   - CHANGE_TYPE_UNSPECIFIED: no changes
//
// Critical changes (CONFIGURATION and METADATA) require:
//   - Cache invalidation (clients, informers, aggregators)
//   - Closing active sessions
//   - Reconnecting clients
func detectChangeType(old, new *Cluster) pbv1.ClusterUpdate_ChangeType {
	// Check for critical changes (endpoint/server)
	if old.Server != new.Server {
		return pbv1.ClusterUpdate_CHANGE_TYPE_CONFIGURATION
	}

	// Check for metadata changes (including credentials)
	// An AuthFingerprint change triggers METADATA because:
	// - It covers ALL credential types: bearer token, OIDC (refresh/id token),
	//   exec plugins, client certificates, impersonation, TLS config
	// - Any credential change needs cache invalidation
	//   so that new clients are created with the updated credentials
	if old.Name != new.Name || old.Namespace != new.Namespace || old.Username != new.Username || old.AuthFingerprint != new.AuthFingerprint {
		return pbv1.ClusterUpdate_CHANGE_TYPE_METADATA
	}

	// Check for a status change
	if old.Status != new.Status {
		return pbv1.ClusterUpdate_CHANGE_TYPE_STATUS_ONLY
	}

	// No changes
	return pbv1.ClusterUpdate_CHANGE_TYPE_UNSPECIFIED
}

// isCriticalChange reports whether a change is critical.
//
// Critical changes require cache invalidation.
// It returns true for CHANGE_TYPE_CONFIGURATION and CHANGE_TYPE_METADATA.
//
// CHANGE_TYPE_METADATA includes username changes, which may mean
// a credentials change (for example, after a ServiceAccount is recreated with a new token).
func isCriticalChange(changeType pbv1.ClusterUpdate_ChangeType) bool {
	return changeType == pbv1.ClusterUpdate_CHANGE_TYPE_CONFIGURATION ||
		changeType == pbv1.ClusterUpdate_CHANGE_TYPE_METADATA
}
