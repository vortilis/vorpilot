package logs

import (
	"context"
	"slices"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func TestValidateStreamConfig(t *testing.T) {
	valid := StreamConfig{
		Client: fake.NewSimpleClientset(), ClusterID: "test", Namespace: "default", PodName: "test-pod",
		Context: context.Background(),
	}
	if err := validateStreamConfig(valid); err != nil {
		t.Errorf("a complete request was refused: %v", err)
	}
	for name, drop := range map[string]func(*StreamConfig){
		"client":     func(c *StreamConfig) { c.Client = nil },
		"cluster_id": func(c *StreamConfig) { c.ClusterID = "" },
		"namespace":  func(c *StreamConfig) { c.Namespace = "" },
		"pod_name":   func(c *StreamConfig) { c.PodName = "" },
		"context":    func(c *StreamConfig) { c.Context = nil }, //nolint:staticcheck // the missing context is the case
	} {
		config := valid
		drop(&config)
		if err := validateStreamConfig(config); err == nil {
			t.Errorf("a request without %s was accepted", name)
		}
	}
}

// Without a container name every container is read: init and ephemeral too.
func TestStreamLogsReadsEveryContainer(t *testing.T) {
	pod := logPod("web-1", "a", "app", "sidecar")
	pod.Spec.InitContainers = []corev1.Container{{Name: "init"}}
	pod.Spec.EphemeralContainers = []corev1.EphemeralContainer{
		{EphemeralContainerCommon: corev1.EphemeralContainerCommon{Name: "debug"}},
	}
	k := newFakeKubelet(t, pod)
	for i, name := range []string{"init", "app", "sidecar", "debug"} {
		k.write(k.start("web-1", name), at(i, 0), "from "+name)
	}
	k.exit("web-1", "init", 0)

	lines := watchPod(t, k, fastLogger())
	k.waitRequests(4)
	k.waitQuiet()
	got := lines.messages()
	slices.Sort(got)
	if want := []string{"from app", "from debug", "from init", "from sidecar"}; !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
	// The init container is done; the others go on.
	if n := lines.count(EventTypeClosed); n != 1 {
		t.Errorf("got %d CLOSED events, want 1", n)
	}

	only := watchPod(t, k, fastLogger(), func(c *StreamConfig) { c.Container = "sidecar" })
	only.settled("from sidecar")
}
