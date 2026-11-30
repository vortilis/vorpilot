// printers_shared_object_test.go: a subscription's live decode is
// shared by every subscription of the informer, so no cell extractor may write
// to the object it reads. Every registered extractor, the fallback and a CRD
// extractor read one rich object from several goroutines at once; the object
// carries the fields most extractors walk — metadata maps, containers,
// conditions, ports, selectors, subjects, rules.
package app

import (
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/runtime"

	"vortilis.com/vorpilot/internal/core/printers"
)

func sharedExtractorObject() map[string]any {
	conditions := []any{
		map[string]any{"type": "Ready", "status": "True", "reason": "r", "lastTransitionTime": "2026-01-01T00:00:00Z"},
		map[string]any{"type": "Available", "status": "False", "message": "m"},
	}
	container := map[string]any{
		"name": "app", "image": "app:1",
		"ports":     []any{map[string]any{"name": "http", "containerPort": int64(8080), "protocol": "TCP"}},
		"resources": map[string]any{"requests": map[string]any{"cpu": "100m", "memory": "64Mi"}, "limits": map[string]any{"memory": "128Mi"}},
	}
	labels := map[string]any{"app": "a", "node-role.kubernetes.io/worker": "", "kubernetes.io/service-name": "s"}
	return map[string]any{
		"apiVersion": "v1", "kind": "Thing",
		"metadata": map[string]any{
			"name": "x", "namespace": "default", "uid": "uid-x", "resourceVersion": "5",
			"creationTimestamp": "2026-01-01T00:00:00Z", "labels": labels,
			"annotations":     map[string]any{"note": "x", "b": "c"},
			"ownerReferences": []any{map[string]any{"kind": "ReplicaSet", "name": "rs", "controller": true}},
		},
		"spec": map[string]any{
			"replicas": int64(3), "nodeName": "n", "type": "ClusterIP", "clusterIP": "10.1.0.1",
			"selector":       map[string]any{"app": "a", "matchLabels": map[string]any{"app": "a"}},
			"nodeSelector":   map[string]any{"disk": "ssd", "zone": "a"},
			"containers":     []any{container, container},
			"initContainers": []any{container},
			"template":       map[string]any{"spec": map[string]any{"containers": []any{container}}},
			"ports":          []any{map[string]any{"name": "http", "port": int64(80), "targetPort": int64(8080)}, map[string]any{"port": int64(443)}},
			"rules": []any{map[string]any{"host": "b.example.com"}, map[string]any{"host": "a.example.com",
				"http": map[string]any{"paths": []any{map[string]any{"path": "/"}}}}},
			"taints":      []any{map[string]any{"key": "k", "effect": "NoSchedule"}},
			"podSelector": map[string]any{"matchLabels": map[string]any{"app": "a"}},
			"hard":        map[string]any{"pods": "10", "requests.cpu": "4"},
			"schedule":    "*/5 * * * *",
		},
		"status": map[string]any{
			"phase": "Running", "replicas": int64(3), "readyReplicas": int64(2), "conditions": conditions,
			"containerStatuses": []any{map[string]any{"name": "app", "ready": true, "restartCount": int64(2)}},
			"addresses":         []any{map[string]any{"type": "InternalIP", "address": "192.168.0.1"}},
			"capacity":          map[string]any{"cpu": "4", "pods": "110"},
			"hard":              map[string]any{"pods": "10"}, "used": map[string]any{"pods": "3"},
			"nodeInfo": map[string]any{"kubeletVersion": "v1.35.0"},
		},
		"subsets":        []any{map[string]any{"addresses": []any{map[string]any{"ip": "10.0.0.1"}}, "ports": []any{map[string]any{"port": int64(80)}}}},
		"endpoints":      []any{map[string]any{"addresses": []any{"10.0.0.1"}}},
		"subjects":       []any{map[string]any{"kind": "Group", "name": "devs"}, map[string]any{"kind": "User", "name": "u"}},
		"roleRef":        map[string]any{"kind": "ClusterRole", "name": "view"},
		"data":           map[string]any{"k": "v"},
		"webhooks":       []any{map[string]any{"name": "w"}},
		"rules":          []any{map[string]any{"verbs": []any{"get"}}},
		"involvedObject": map[string]any{"kind": "Pod", "name": "p"},
	}
}

// A write shows twice: as a race under -race, and without it as a difference
// from the snapshot taken before the extractors ran.
func TestPrinters_NoExtractorWritesTheSharedObject(t *testing.T) {
	registry := NewDefaultPrinterRegistry()
	all := map[string]printers.CellExtractor{"fallback": printers.NewFallbackExtractor(true)}
	crd, err := printers.NewCRDExtractor([]printers.CRDColumn{
		{Name: "Phase", Type: "string", JSONPath: ".status.phase"},
		{Name: "Replicas", Type: "integer", JSONPath: ".spec.replicas"},
		{Name: "Ready", Type: "string", JSONPath: ".status.conditions[0].status"},
	})
	require.NoError(t, err)
	all["crd"] = crd
	for _, gvr := range registry.List() {
		all[gvr], _ = registry.Get(gvr)
	}
	for name, extractor := range all {
		object := sharedExtractorObject()
		snapshot := runtime.DeepCopyJSON(object)
		var wg sync.WaitGroup
		for i := 0; i < 4; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				extractor.Extract(object)
			}()
		}
		wg.Wait()
		assert.Equal(t, snapshot, object, "%s wrote to the object it read", name)
	}
}
