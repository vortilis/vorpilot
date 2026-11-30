// pod_owner_test.go — who runs a pod, as the pod table's icon needs it.
package extractors

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func ownedPod(labels map[string]any, refs ...any) map[string]any {
	metadata := map[string]any{"name": "p", "namespace": "ns"}
	if labels != nil {
		metadata["labels"] = labels
	}
	if refs != nil {
		metadata["ownerReferences"] = refs
	}
	return map[string]any{"metadata": metadata}
}

func ownerRef(apiVersion, kind, name string, controller bool) map[string]any {
	return map[string]any{"apiVersion": apiVersion, "kind": kind, "name": name, "controller": controller}
}

func TestPodOwner(t *testing.T) {
	hash := map[string]any{"pod-template-hash": "5d8f"}
	for name, test := range map[string]struct {
		pod  map[string]any
		want map[string]any
	}{
		"no owner": {ownedPod(nil), map[string]any{}},
		"deployment through its replicaset": {
			ownedPod(hash, ownerRef("apps/v1", "ReplicaSet", "web-5d8f", true)),
			map[string]any{"kind": "Deployment", "name": "web"},
		},
		"a replicaset of its own": {
			ownedPod(nil, ownerRef("apps/v1", "ReplicaSet", "web", true)),
			map[string]any{"kind": "ReplicaSet", "name": "web"},
		},
		"a replicaset whose name lacks the hash": {
			ownedPod(hash, ownerRef("apps/v1", "ReplicaSet", "web", true)),
			map[string]any{"kind": "ReplicaSet", "name": "web"},
		},
		"daemonset": {
			ownedPod(nil, ownerRef("apps/v1", "DaemonSet", "node-exporter", true)),
			map[string]any{"kind": "DaemonSet", "name": "node-exporter"},
		},
		"statefulset": {
			ownedPod(nil, ownerRef("apps/v1", "StatefulSet", "db", true)),
			map[string]any{"kind": "StatefulSet", "name": "db"},
		},
		"job": {
			ownedPod(nil, ownerRef("batch/v1", "Job", "migrate", true)),
			map[string]any{"kind": "Job", "name": "migrate"},
		},
		"static pod": {
			ownedPod(nil, ownerRef("v1", "Node", "node-1", true)),
			map[string]any{"kind": "Node", "name": "node-1"},
		},
		"an operator's resource": {
			ownedPod(nil, ownerRef("postgresql.cnpg.io/v1", "Cluster", "main", true)),
			map[string]any{"kind": "Cluster", "name": "main", "custom": true},
		},
		"a custom resource named like a built-in": {
			ownedPod(hash, ownerRef("batch.volcano.sh/v1alpha1", "Job", "train", true)),
			map[string]any{"kind": "Job", "name": "train", "custom": true},
		},
		"the controller, not the first owner": {
			ownedPod(nil, ownerRef("v1", "ConfigMap", "cm", false), ownerRef("apps/v1", "DaemonSet", "node-exporter", true)),
			map[string]any{"kind": "DaemonSet", "name": "node-exporter"},
		},
		"the first owner when none is the controller": {
			ownedPod(nil, ownerRef("apps/v1", "StatefulSet", "db", false)),
			map[string]any{"kind": "StatefulSet", "name": "db"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, test.want, podOwner(test.pod))
		})
	}
}

func TestPodExtractor_StructuredDataCarriesTheOwner(t *testing.T) {
	result := NewPodExtractor().Extract(ownedPod(nil, ownerRef("apps/v1", "DaemonSet", "node-exporter", true)))
	assert.Equal(t, map[string]any{"kind": "DaemonSet", "name": "node-exporter"}, result.StructuredData["owner"])
}
