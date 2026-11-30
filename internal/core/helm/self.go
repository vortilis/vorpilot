// self.go recognises the release this Scout runs from, so that no one rolls
// it back or uninstalls it from the very server that would go down with it.
//
// Scout does not know which cluster of its list is its own (a server lists
// its cluster like any other), so the check asks the target cluster: the
// release is ours when it lives in our namespace, its manifest holds the
// Deployment our pod belongs to, and our pod is there. Pod names carry a
// random suffix, so the same name in another cluster is not a real risk.
// When the caller may not read the pod, the first two facts decide: refusing
// a look-alike release is the safe mistake.
package helm

import (
	"context"
	"os"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Self is where this Scout runs; the zero value outside a cluster (Desktop).
type Self struct {
	Namespace  string
	Pod        string
	Deployment string
}

// serviceAccountNamespace is the file every pod gets with its namespace.
const serviceAccountNamespace = "/var/run/secrets/kubernetes.io/serviceaccount/namespace"

// DetectSelf reads the pod's namespace and name (HOSTNAME is the pod name
// unless the pod sets its own hostname, which Scout's charts do not).
func DetectSelf() Self {
	data, err := os.ReadFile(serviceAccountNamespace)
	if err != nil {
		return Self{}
	}
	return selfOf(strings.TrimSpace(string(data)), os.Getenv("HOSTNAME"))
}

// selfOf derives the Deployment from a pod name <deployment>-<rs hash>-<id>.
func selfOf(namespace, pod string) Self {
	parts := strings.Split(pod, "-")
	if namespace == "" || len(parts) < 3 {
		return Self{}
	}
	return Self{Namespace: namespace, Pod: pod, Deployment: strings.Join(parts[:len(parts)-2], "-")}
}

// Latest returns the latest revision's record of release name.
func (r *Reader) Latest(ctx context.Context, namespace, name string) (*Release, error) {
	_, release, err := r.record(ctx, namespace, name, 0)
	return release, err
}

// HostsSelf reports whether release (its latest record) in namespace is the
// one self runs from.
func (r *Reader) HostsSelf(ctx context.Context, self Self, namespace string, release *Release) bool {
	if self.Deployment == "" || namespace != self.Namespace || release == nil {
		return false
	}
	holds := false
	for _, object := range SplitManifest(release.Manifest) {
		if object.Kind == "Deployment" && object.Name == self.Deployment && (object.Namespace == "" || object.Namespace == namespace) {
			holds = true
			break
		}
	}
	if !holds {
		return false
	}
	_, err := r.core.CoreV1().Pods(namespace).Get(ctx, self.Pod, metav1.GetOptions{})
	return !apierrors.IsNotFound(err)
}
