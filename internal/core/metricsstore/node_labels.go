// node_labels.go — the labels of the cluster's nodes and which of them the
// store has: what nodes can be grouped by over time (node_groups.go).
//
// The store holds node labels in kube_node_labels, but not under their own
// names, and usually not at all: kube-state-metrics exports only the ones it
// is told to (--metric-labels-allowlist), prefixed and rewritten
// (label_cloud_google_com_gke_nodepool), and a scrape may rename them once
// more (gke_nodepool). So the name is found from the data: the label of
// kube_node_labels whose value is, on this cluster's nodes, the value of the
// Kubernetes label.
//
// Prometheus cannot tell an empty label from an absent one, so a label whose
// value is empty on every node (node-role.kubernetes.io/control-plane) can
// never be grouped by and is left out.
//
// The nodes are read with the cluster's base identity, or with the caller's
// where that may not list them; every caller of these reads may list nodes.
package metricsstore

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"

	"k8s.io/client-go/kubernetes"

	"vortilis.com/vorpilot/internal/core/nodeprice"
)

// NodeLabelReader reads the nodes' labels, and what their prices depend on.
type NodeLabelReader interface {
	// NodeFacts returns every node by its name.
	NodeFacts(ctx context.Context) (map[string]NodeFacts, error)
}

// NewNodeLabelReader reads through client — for the caller's fallback reads.
func NewNodeLabelReader(client kubernetes.Interface) NodeLabelReader {
	return newKubeCluster(client)
}

// NodeLabel is one Kubernetes label of the cluster's nodes.
type NodeLabel struct {
	Key string
	// Groups counts its values, the nodes without it as one more.
	Groups int
	// StoreLabel is its name in the store's kube_node_labels; "" when the
	// store does not have it.
	StoreLabel string
}

// NodeLabels is what the cluster's nodes can be grouped by. Never mutated once
// returned.
type NodeLabels struct {
	Status Status
	Reason string // StatusNone only
	// NodeStateMetrics: the store has kube-state-metrics' node metrics.
	NodeStateMetrics bool
	Labels           []NodeLabel // by key
	// TooLarge: the store's answer about the nodes' labels was past
	// MaxResponseBytes; no Labels then.
	TooLarge bool

	live *liveNodes // the nodes these labels were read from
}

func (l *NodeLabels) find(key string) (NodeLabel, bool) {
	for _, label := range l.Labels {
		if label.Key == key {
			return label, true
		}
	}
	return NodeLabel{}, false
}

// nodeLabelsEntry is a cluster's cached labels.
type nodeLabelsEntry struct {
	gen     uint64
	builtAt time.Time
	labels  *NodeLabels
}

const (
	// nodeLabelsInstant: every label of every node the store has.
	nodeLabelsInstant = `kube_node_labels`
	// nodeInfoCount tells a store without kube-state-metrics from one whose
	// kube-state-metrics exports no labels: then kube_node_labels may be absent.
	nodeInfoCount = `count(kube_node_info)`
)

// NodeLabels returns the labels of the cluster's nodes. Errors: a
// *HistoryUnavailableError or ctx's; ctx bounds only the wait. fallback reads
// the nodes where the cluster's base identity may not; nil for none.
func (s *Store) NodeLabels(ctx context.Context, clusterID string, fallback NodeLabelReader) (*NodeLabels, error) {
	src := s.source(ctx, clusterID)
	if src.result.Status != StatusStore {
		return &NodeLabels{Status: src.result.Status, Reason: src.result.Reason}, nil
	}
	return s.nodeLabelsOf(ctx, clusterID, src, fallback)
}

// nodeLabelsOf is NodeLabels for a known store: cached for NodeLabelsTTL, one
// build per cluster at a time on the store's context.
func (s *Store) nodeLabelsOf(ctx context.Context, clusterID string, src historySource, fallback NodeLabelReader) (*NodeLabels, error) {
	now := s.opts.Now()
	s.history.mu.Lock()
	cached := s.history.nodeLabels[clusterID]
	s.history.mu.Unlock()
	if cached != nil && cached.gen == src.gen && now.Sub(cached.builtAt) < s.opts.Config.History.NodeLabelsTTL {
		return cached.labels, nil
	}
	key := podSetKey{cluster: clusterID, gen: src.gen}.String()
	build := s.history.nodeLabelBuilds.DoChan(key, func() (any, error) {
		buildCtx, cancel := context.WithTimeout(s.ctx, s.opts.Config.History.ReadTimeout+s.opts.Config.QueryTimeout)
		defer cancel()
		labels, err := s.buildNodeLabels(buildCtx, clusterID, src.endpoint, fallback)
		if err != nil {
			return nil, err
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if e := s.entries[clusterID]; e != nil && e.gen == src.gen && src.gen != 0 && !s.closed {
			s.history.mu.Lock()
			s.history.nodeLabels[clusterID] = &nodeLabelsEntry{gen: src.gen, builtAt: now, labels: labels}
			s.history.mu.Unlock()
		}
		return labels, nil
	})
	select {
	case result := <-build:
		if result.Err == nil {
			return result.Val.(*NodeLabels), nil
		}
		var queryErr *QueryError
		if errors.As(result.Err, &queryErr) && !queryErr.FromStore {
			s.markStale(clusterID, src.gen, src.endpoint) // the store did not answer
		}
		return nil, &HistoryUnavailableError{Err: result.Err}
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (s *Store) buildNodeLabels(ctx context.Context, clusterID string, endpoint Endpoint, fallback NodeLabelReader) (*NodeLabels, error) {
	query, cluster, release, err := s.opts.Open(ctx, clusterID)
	if err != nil {
		return nil, err
	}
	defer release()
	facts, err := cluster.NodeFacts(ctx)
	if isForbidden(err) && fallback != nil {
		facts, err = fallback.NodeFacts(ctx)
	}
	if err != nil {
		return nil, err
	}
	series, err := query.Query(ctx, endpoint, nodeLabelsInstant)
	var queryErr *QueryError
	if errors.As(err, &queryErr) && tooLarge(queryErr) {
		return &NodeLabels{Status: StatusStore, NodeStateMetrics: true, TooLarge: true}, nil
	}
	if err != nil {
		return nil, err
	}
	nodes := make(map[string]map[string]string, len(facts))
	for name, node := range facts {
		nodes[name] = node.Labels
	}
	labels := &NodeLabels{Status: StatusStore, NodeStateMetrics: len(series) > 0, Labels: matchNodeLabels(nodes, series)}
	labels.live = newLiveNodes(facts, labels.Labels)
	if len(series) == 0 {
		info, err := query.Query(ctx, endpoint, nodeInfoCount)
		if err != nil {
			return nil, err
		}
		labels.NodeStateMetrics = len(info) > 0
	}
	return labels, nil
}

// newLiveNodes keeps of the nodes what grouping by the labels the store has and
// their cost need, not the labels the store lacks.
func newLiveNodes(facts map[string]NodeFacts, labels []NodeLabel) *liveNodes {
	live := &liveNodes{nodes: make(map[string]liveNode, len(facts)), labelled: make(map[string][]string)}
	for _, label := range labels {
		if label.StoreLabel != "" {
			live.labelled[label.StoreLabel] = make([]string, len(facts))
		}
	}
	book := nodeprice.NewBook()
	for name, facts := range facts {
		node := newLiveNode(book, name, facts)
		node.index = len(live.nodes)
		live.nodes[name] = node
		for _, label := range labels {
			if value := facts.Labels[label.Key]; label.StoreLabel != "" && value != "" {
				live.labelled[label.StoreLabel][node.index] = value
			}
		}
	}
	live.pricesAsOf = book.Date()
	return live
}

// matchNodeLabels lists the labels of nodes that can tell them apart, each
// with its name in series (kube_node_labels), when there.
func matchNodeLabels(nodes map[string]map[string]string, series []Sample) []NodeLabel {
	stored := make(map[string][]map[string]string, len(nodes))
	names := make(map[string]bool)
	for _, sample := range series {
		node := kubeStateNode(sample.Labels)
		if _, current := nodes[node]; !current {
			continue // a node gone since the last scrape
		}
		stored[node] = append(stored[node], sample.Labels)
		for name := range sample.Labels {
			if storeLabelName.MatchString(name) && !scrapeLabels[name] {
				names[name] = true
			}
		}
	}
	candidates := make([]string, 0, len(names))
	for name := range names {
		candidates = append(candidates, name)
	}
	slices.Sort(candidates)

	values := make(map[string]map[string]bool)
	for _, labels := range nodes {
		for key := range labels {
			values[key] = make(map[string]bool)
		}
	}
	out := make([]NodeLabel, 0, len(values))
	for key, distinct := range values {
		for _, labels := range nodes {
			distinct[labels[key]] = true
		}
		if len(distinct) == 1 && distinct[""] {
			continue
		}
		out = append(out, NodeLabel{Key: key, Groups: len(distinct), StoreLabel: storeLabelOf(key, nodes, stored, candidates)})
	}
	slices.SortFunc(out, func(a, b NodeLabel) int { return strings.Compare(a.Key, b.Key) })
	return out
}

// storeLabelOf is the name among candidates that carries key's values.
//
// Under kube-state-metrics' own name for key one node with its value is enough:
// the others may have been relabelled since the last scrape. Any other name (a
// scrape's rename) must agree on every node, and either tell nodes apart or be
// the end of that name (gke_nodepool): a value all nodes share ("true") matches
// unrelated labels by chance. Several alike carry the same groups;
// kube-state-metrics' name is taken, else the first.
func storeLabelOf(key string, nodes map[string]map[string]string, stored map[string][]map[string]string, candidates []string) string {
	own, found := kubeStateLabel(key), ""
	for _, name := range candidates {
		matched, differs := make(map[string]bool), false
		for node, series := range stored {
			value := nodes[node][key]
			if slices.ContainsFunc(series, func(labels map[string]string) bool { return labels[name] == value }) {
				matched[value] = true
			} else {
				differs = true
			}
		}
		carries := len(matched) > 1 || (len(matched) == 1 && !matched[""]) // some non-empty value
		switch {
		case name == own && carries:
			return name
		case found == "" && !differs && (len(matched) > 1 || (carries && strings.HasSuffix(own, "_"+name))):
			found = name
		}
	}
	return found
}

// storeLabelName: a label name PromQL takes unquoted.
var storeLabelName = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)

// scrapeLabels are not the node's: the scrape's own and the store's.
var scrapeLabels = map[string]bool{
	"__name__": true, "node": true, "exported_node": true, "job": true, "instance": true, "pod": true,
	"namespace": true, "service": true, "endpoint": true, "container": true, "uid": true,
	"prometheus": true, "prometheus_replica": true, "cluster": true,
}

var (
	notLabelChar = regexp.MustCompile(`[^a-zA-Z0-9_]`)
	camelCase    = regexp.MustCompile(`([a-z0-9])([A-Z])`)
)

// kubeStateLabel is the name kube-state-metrics gives a Kubernetes label.
func kubeStateLabel(key string) string {
	name := notLabelChar.ReplaceAllString(key, "_")
	return "label_" + strings.ToLower(camelCase.ReplaceAllString(name, "${1}_${2}"))
}

// kubeStateNode is the node a kube-state-metrics node series is about: a
// scrape with honor_labels false that sets `node` to the node of
// kube-state-metrics' own pod keeps the series' own in exported_node.
func kubeStateNode(labels map[string]string) string {
	if node := labels["exported_node"]; node != "" {
		return node
	}
	return labels["node"]
}
