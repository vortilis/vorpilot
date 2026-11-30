// readiness_test.go pins the readiness judgement per kind.
package helm

import (
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func obj(kind string, spec, status map[string]any, generation int64) *unstructured.Unstructured {
	o := &unstructured.Unstructured{Object: map[string]any{"kind": kind, "metadata": map[string]any{"name": "x"}}}
	if spec != nil {
		o.Object["spec"] = spec
	}
	if status != nil {
		o.Object["status"] = status
	}
	if generation > 0 {
		o.SetGeneration(generation)
	}
	return o
}

func TestJudge(t *testing.T) {
	cases := []struct {
		name   string
		object *unstructured.Unstructured
		state  string
		reason string
	}{
		{"deployment ready", obj("Deployment", map[string]any{"replicas": int64(2)},
			map[string]any{"observedGeneration": int64(1), "updatedReplicas": int64(2), "availableReplicas": int64(2)}, 1), StateReady, ""},
		{"deployment stale", obj("Deployment", map[string]any{"replicas": int64(2)},
			map[string]any{"observedGeneration": int64(1)}, 2), StateNotReady, "Pending"},
		{"deployment deadline", obj("Deployment", map[string]any{"replicas": int64(1)}, map[string]any{
			"observedGeneration": int64(1),
			"conditions":         []any{map[string]any{"type": "Progressing", "status": "False", "reason": "ProgressDeadlineExceeded", "message": "too slow"}},
		}, 1), StateNotReady, "ProgressDeadlineExceeded"},
		{"deployment unavailable", obj("Deployment", nil,
			map[string]any{"updatedReplicas": int64(1), "availableReplicas": int64(0)}, 0), StateNotReady, "Unavailable"},
		{"statefulset updating", obj("StatefulSet", map[string]any{"replicas": int64(1)},
			map[string]any{"readyReplicas": int64(1), "currentRevision": "a", "updateRevision": "b"}, 0), StateNotReady, "Updating"},
		{"daemonset ready", obj("DaemonSet", nil,
			map[string]any{"desiredNumberScheduled": int64(3), "updatedNumberScheduled": int64(3), "numberReady": int64(3)}, 0), StateReady, ""},
		{"job failed", obj("Job", nil, map[string]any{
			"conditions": []any{map[string]any{"type": "Failed", "status": "True", "reason": "BackoffLimitExceeded", "message": "limit"}},
		}, 0), StateNotReady, "BackoffLimitExceeded"},
		{"job complete", obj("Job", nil, map[string]any{
			"conditions": []any{map[string]any{"type": "Complete", "status": "True"}},
		}, 0), StateReady, ""},
		{"job running", obj("Job", nil, map[string]any{"active": int64(1)}, 0), StateNotReady, "Running"},
		{"pod crashloop", obj("Pod", nil, map[string]any{
			"phase":             "Running",
			"containerStatuses": []any{map[string]any{"name": "app", "state": map[string]any{"waiting": map[string]any{"reason": "CrashLoopBackOff"}}}},
		}, 0), StateNotReady, "CrashLoopBackOff"},
		{"pod succeeded", obj("Pod", nil, map[string]any{"phase": "Succeeded"}, 0), StateReady, ""},
		{"pvc pending", obj("PersistentVolumeClaim", nil, map[string]any{"phase": "Pending"}, 0), StateNotReady, "Pending"},
		{"lb without address", obj("Service", map[string]any{"type": "LoadBalancer"}, nil, 0), StateNotReady, "NoAddress"},
		{"cluster ip service", obj("Service", map[string]any{"type": "ClusterIP"}, nil, 0), StateReady, ""},
		{"configmap", obj("ConfigMap", nil, nil, 0), StateReady, ""},
	}
	for _, tc := range cases {
		got := Judge(tc.object)
		if got.State != tc.state || got.Reason != tc.reason {
			t.Errorf("%s: %+v, want %s/%s", tc.name, got, tc.state, tc.reason)
		}
	}
}
