// node_test_helpers_test.go contains helpers used only by node unit tests.
package operations

import (
	"context"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8sclient "k8s.io/client-go/kubernetes"
)

func (nh *NodeHandler) validateNodeExists(clientset k8sclient.Interface, name string) error {
	_, err := clientset.CoreV1().Nodes().Get(context.Background(), name, metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("node %s not found: %w", name, err)
	}
	return nil
}

func (nh *NodeHandler) isNodeSchedulable(node *corev1.Node) bool {
	return !node.Spec.Unschedulable
}
