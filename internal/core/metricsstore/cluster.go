// cluster.go — what detection and node resolution read from the cluster's
// own API: Services by label selector, the custom resources of the Prometheus
// and VictoriaMetrics operators, the nodes' addresses; and, for the usage
// history, ReplicaSets and pods (workloads.go). Each read is bounded (a page
// limit, the caller's context) and keeps only the fields it needs.
package metricsstore

import (
	"context"
	"encoding/json"
	"strconv"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/client-go/kubernetes"
)

// nodeListPage is the page size of the node address scan: small pages keep
// a thousand-node scan from holding more than a few full Node objects at once.
const nodeListPage = 50

// customItem is the part of an operator custom resource detection uses.
type customItem struct {
	Namespace   string
	Name        string
	RoutePrefix string // Prometheus spec.routePrefix; "" when unset
}

// Cluster is the cluster-side reader of detection.
type Cluster interface {
	// ListServices lists Services in every namespace matching selector, at
	// most limit of them.
	ListServices(ctx context.Context, selector string, limit int64) ([]corev1.Service, error)
	// GetService returns one Service, nil when it does not exist. Read with a
	// list by name, so list permission on Services is enough.
	GetService(ctx context.Context, namespace, name string) (*corev1.Service, error)
	// ListCustom lists a custom resource collection by its API path (e.g.
	// /apis/monitoring.coreos.com/v1/prometheuses). An API the cluster does
	// not serve is (nil, nil).
	ListCustom(ctx context.Context, path string, limit int64) ([]customItem, error)
	// Nodes lists the cluster's nodes: their names, and every address
	// (InternalIP, ExternalIP, Hostname) mapped to the node's name.
	Nodes(ctx context.Context) (*nodeIndex, error)
	// WorkloadReader finds an object's pods for its history (workloads.go).
	WorkloadReader
	// NodeLabelReader reads the nodes' labels and sizes (node_labels.go).
	NodeLabelReader
}

// kubeCluster reads through one cluster's clientset.
type kubeCluster struct {
	client kubernetes.Interface
}

func newKubeCluster(client kubernetes.Interface) *kubeCluster {
	return &kubeCluster{client: client}
}

func (k *kubeCluster) ListServices(ctx context.Context, selector string, limit int64) ([]corev1.Service, error) {
	list, err := k.client.CoreV1().Services(metav1.NamespaceAll).List(ctx, metav1.ListOptions{LabelSelector: selector, Limit: limit})
	if err != nil {
		return nil, err
	}
	return list.Items, nil
}

func (k *kubeCluster) GetService(ctx context.Context, namespace, name string) (*corev1.Service, error) {
	list, err := k.client.CoreV1().Services(namespace).List(ctx, metav1.ListOptions{
		FieldSelector: fields.OneTermEqualSelector("metadata.name", name).String(),
	})
	if err != nil {
		return nil, err
	}
	if len(list.Items) == 0 {
		return nil, nil
	}
	return &list.Items[0], nil
}

// customList is the part of a custom resource list detection decodes.
type customList struct {
	Items []struct {
		Metadata struct {
			Name      string `json:"name"`
			Namespace string `json:"namespace"`
		} `json:"metadata"`
		Spec struct {
			RoutePrefix string `json:"routePrefix"`
		} `json:"spec"`
	} `json:"items"`
}

func (k *kubeCluster) ListCustom(ctx context.Context, path string, limit int64) ([]customItem, error) {
	raw, err := k.client.Discovery().RESTClient().Get().AbsPath(path).
		Param("limit", strconv.FormatInt(limit, 10)).Do(ctx).Raw()
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil, nil // the operator's CRD is not installed
		}
		return nil, err
	}
	var list customList
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, err
	}
	items := make([]customItem, 0, len(list.Items))
	for _, item := range list.Items {
		items = append(items, customItem{
			Namespace: item.Metadata.Namespace, Name: item.Metadata.Name, RoutePrefix: item.Spec.RoutePrefix,
		})
	}
	return items, nil
}

func (k *kubeCluster) Nodes(ctx context.Context) (*nodeIndex, error) {
	index := &nodeIndex{names: make(map[string]bool), byAddress: make(map[string]string)}
	err := k.eachNode(ctx, func(node *corev1.Node) {
		index.names[node.Name] = true
		for _, address := range node.Status.Addresses {
			if address.Address != "" {
				index.byAddress[address.Address] = node.Name
			}
		}
	})
	if err != nil {
		return nil, err
	}
	return index, nil
}

func (k *kubeCluster) NodeFacts(ctx context.Context) (map[string]NodeFacts, error) {
	facts := make(map[string]NodeFacts)
	if err := k.eachNode(ctx, func(node *corev1.Node) { facts[node.Name] = newNodeFacts(node) }); err != nil {
		return nil, err
	}
	return facts, nil
}

// eachNode visits every node, page by page.
func (k *kubeCluster) eachNode(ctx context.Context, visit func(*corev1.Node)) error {
	options := metav1.ListOptions{Limit: nodeListPage}
	for {
		list, err := k.client.CoreV1().Nodes().List(ctx, options)
		if err != nil {
			return err
		}
		for i := range list.Items {
			visit(&list.Items[i])
		}
		if list.Continue == "" {
			return nil
		}
		options.Continue = list.Continue
	}
}

// isForbidden reports an RBAC refusal from the API server.
func isForbidden(err error) bool {
	return apierrors.IsForbidden(err)
}
