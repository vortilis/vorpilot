// self_test.go pins how Scout recognises the release it runs from: the
// Deployment from the pod name, and the namespace, manifest and pod checks.
package helm

import (
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	kubefake "k8s.io/client-go/kubernetes/fake"
)

func TestSelfOf(t *testing.T) {
	if got := selfOf("vp", "scout-77dd967db5-45cf2"); got.Deployment != "scout" || got.Pod != "scout-77dd967db5-45cf2" {
		t.Fatalf("%+v", got)
	}
	if got := selfOf("vp", "my-hub-scout-77dd967db5-45cf2"); got.Deployment != "my-hub-scout" {
		t.Fatalf("%+v", got)
	}
	if got := selfOf("", "scout-1-2"); got != (Self{}) {
		t.Fatalf("no namespace: %+v", got)
	}
	if got := selfOf("vp", "laptop"); got != (Self{}) {
		t.Fatalf("not a pod name: %+v", got)
	}
}

func TestHostsSelf(t *testing.T) {
	manifest := "apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: scout\n"
	fixtures := []fixture{{namespace: "vp", name: "hub", status: "deployed", revision: 1, record: recordFor(t, "hub", "1.0.0", "deployed", manifest, 1)}}
	self := Self{Namespace: "vp", Pod: "scout-77dd967db5-45cf2", Deployment: "scout"}

	r, _ := newTestReader(t, fixtures)
	release, err := r.Latest(t.Context(), "vp", "hub")
	if err != nil {
		t.Fatal(err)
	}
	if r.HostsSelf(t.Context(), self, "vp", release) {
		t.Fatal("pod absent")
	}
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: self.Pod, Namespace: "vp"}}
	if _, err := r.core.(*kubefake.Clientset).CoreV1().Pods("vp").Create(t.Context(), pod, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if !r.HostsSelf(t.Context(), self, "vp", release) {
		t.Fatal("pod present")
	}
	if r.HostsSelf(t.Context(), self, "other", release) {
		t.Fatal("another namespace")
	}
	if r.HostsSelf(t.Context(), Self{}, "vp", release) {
		t.Fatal("outside a cluster")
	}
}
