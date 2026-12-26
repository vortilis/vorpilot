// pool.go — which node pool a node is of: nodes of one pool are alike, so a node
// that is gone cost what its pool's nodes of the same size cost.
package nodeprice

import (
	"regexp"
)

// PoolLabels name a node's pool, the most telling first.
var PoolLabels = []string{
	"eks.amazonaws.com/nodegroup",
	"cloud.google.com/gke-nodepool",
	"kubernetes.azure.com/agentpool",
	"agentpool",
	"karpenter.sh/nodepool",
}

// PoolOf names a node's pool by the label that does and its value; "" when no
// label does.
func PoolOf(labels map[string]string) string {
	for _, key := range PoolLabels {
		if name := labels[key]; name != "" {
			return key + "=" + name
		}
	}
	return ""
}

// Names GKE and AKS make: gke-<cluster>-<pool>-<instance group>-<node> and
// aks-<pool>-<number>-vmss<node>.
var (
	gkeNodeName = regexp.MustCompile(`^(gke-.+)-[0-9a-f]{8}-[0-9a-z]{4}$`)
	aksNodeName = regexp.MustCompile(`^(aks-.+-\d+)-vmss[0-9a-z]+$`)
)

// PoolInName is the part of a node's name all nodes of its pool share; "" for a
// name that says nothing of a pool.
func PoolInName(node string) string {
	for _, pattern := range []*regexp.Regexp{gkeNodeName, aksNodeName} {
		if match := pattern.FindStringSubmatch(node); match != nil {
			return match[1]
		}
	}
	return ""
}
