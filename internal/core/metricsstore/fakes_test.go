// fakes_test.go — test doubles of the store's seams: a Querier answering by
// expression (per endpoint), a Cluster with fixed candidates and addresses.
package metricsstore

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
)

// fakeQuerier answers queries by substring of the expression. Answers are
// per endpoint service ("" = every endpoint).
type fakeQuerier struct {
	mu      sync.Mutex
	answers map[string]map[string][]Sample // service → expression substring → samples
	errs    map[string]error               // service → error for every query
	calls   atomic.Int64
	block   chan struct{} // when set, every query waits for it (or ctx)
	ctxSeen []context.Context

	// Range queries: answers and errors by expression substring,
	// longest match wins; every expression is recorded.
	ranges     map[string][]RangeSeries
	rangeErrs  map[string]error
	rangeExprs []string
	rangeCalls atomic.Int64
}

func newFakeQuerier() *fakeQuerier {
	return &fakeQuerier{
		answers: map[string]map[string][]Sample{}, errs: map[string]error{},
		ranges: map[string][]RangeSeries{}, rangeErrs: map[string]error{},
	}
}

func (f *fakeQuerier) answerRange(exprPart string, series ...RangeSeries) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ranges[exprPart] = series
}

func (f *fakeQuerier) failRange(exprPart string, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rangeErrs[exprPart] = err
}

func (f *fakeQuerier) exprs() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.rangeExprs...)
}

func (f *fakeQuerier) QueryRange(ctx context.Context, _ Endpoint, expr string, _ Range) ([]RangeSeries, error) {
	f.rangeCalls.Add(1)
	f.mu.Lock()
	f.ctxSeen = append(f.ctxSeen, ctx)
	f.rangeExprs = append(f.rangeExprs, expr)
	block := f.block
	f.mu.Unlock()
	if block != nil {
		select {
		case <-block:
		case <-ctx.Done():
			return nil, &QueryError{Reason: ReasonUnavailable, Message: ctx.Err().Error()}
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for part, err := range f.rangeErrs {
		if strings.Contains(expr, part) {
			return nil, err
		}
	}
	best, bestLen := []RangeSeries(nil), -1
	for part, series := range f.ranges {
		if strings.Contains(expr, part) && len(part) > bestLen {
			best, bestLen = series, len(part)
		}
	}
	return best, nil
}

func (f *fakeQuerier) answer(service, exprPart string, samples ...Sample) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.answers[service] == nil {
		f.answers[service] = map[string][]Sample{}
	}
	f.answers[service][exprPart] = samples
}

func (f *fakeQuerier) fail(service string, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.errs[service] = err
}

func (f *fakeQuerier) Query(ctx context.Context, ep Endpoint, expr string) ([]Sample, error) {
	f.calls.Add(1)
	f.mu.Lock()
	f.ctxSeen = append(f.ctxSeen, ctx)
	block := f.block
	f.mu.Unlock()
	if block != nil {
		select {
		case <-block:
		case <-ctx.Done():
			return nil, &QueryError{Reason: ReasonUnavailable, Message: ctx.Err().Error()}
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.errs[ep.Service]; err != nil {
		return nil, err
	}
	for _, service := range []string{ep.Service, ""} {
		// Longest matching substring wins, so "node_cpu_seconds_total" and
		// "node_filesystem_avail_bytes" answers do not shadow each other.
		best, bestLen := []Sample(nil), -1
		for part, samples := range f.answers[service] {
			if strings.Contains(expr, part) && len(part) > bestLen {
				best, bestLen = samples, len(part)
			}
		}
		if bestLen >= 0 {
			return best, nil
		}
	}
	return nil, nil
}

// fakeCluster lists fixed candidates and nodes.
type fakeCluster struct {
	services   map[string][]corev1.Service // selector → services
	custom     map[string][]customItem     // path → items
	serviceErr error
	customErr  error
	nodeNames  []string
	addresses  map[string]string // address → node name
	nodesErr   error
	nodeCalls  atomic.Int64

	// Node labels: node → labels.
	nodeLabels      map[string]map[string]string
	providerIDs     map[string]string
	nodeSizes       map[string]nodeSize
	nodeLabelsErr   error
	nodeLabelsCalls atomic.Int64

	// Workloads.
	replicaSets []appsv1.ReplicaSet
	pods        []corev1.Pod
	rsErr       error
	podsErr     error
	podLists    atomic.Int64
	rsCalls     atomic.Int64
	rsBlock     chan struct{} // when set, ReplicaSets waits for it
}

func (c *fakeCluster) ReplicaSets(_ context.Context, namespace, _ string) ([]appsv1.ReplicaSet, error) {
	c.rsCalls.Add(1)
	if c.rsBlock != nil {
		<-c.rsBlock
	}
	if c.rsErr != nil {
		return nil, c.rsErr
	}
	var out []appsv1.ReplicaSet
	for _, rs := range c.replicaSets {
		if rs.Namespace == namespace {
			out = append(out, rs)
		}
	}
	return out, nil
}

// Pods ignores the selector: tests give each fake only the pods it lists.
func (c *fakeCluster) Pods(_ context.Context, namespace, _ string, visit func(*corev1.Pod)) error {
	c.podLists.Add(1)
	if c.podsErr != nil {
		return c.podsErr
	}
	for i := range c.pods {
		if c.pods[i].Namespace == namespace {
			visit(&c.pods[i])
		}
	}
	return nil
}

func (c *fakeCluster) ListServices(_ context.Context, selector string, _ int64) ([]corev1.Service, error) {
	if c.serviceErr != nil {
		return nil, c.serviceErr
	}
	return c.services[selector], nil
}

// GetService finds a Service among the ones listed under any selector.
func (c *fakeCluster) GetService(_ context.Context, namespace, name string) (*corev1.Service, error) {
	if c.serviceErr != nil {
		return nil, c.serviceErr
	}
	for _, services := range c.services {
		for i := range services {
			if services[i].Namespace == namespace && services[i].Name == name {
				return &services[i], nil
			}
		}
	}
	return nil, nil
}

func (c *fakeCluster) ListCustom(_ context.Context, path string, _ int64) ([]customItem, error) {
	if c.customErr != nil {
		return nil, c.customErr
	}
	return c.custom[path], nil
}

func (c *fakeCluster) Nodes(context.Context) (*nodeIndex, error) {
	c.nodeCalls.Add(1)
	if c.nodesErr != nil {
		return nil, c.nodesErr
	}
	return newTestIndex(c.nodeNames, c.addresses), nil
}

func (c *fakeCluster) NodeFacts(context.Context) (map[string]NodeFacts, error) {
	c.nodeLabelsCalls.Add(1)
	facts := make(map[string]NodeFacts, len(c.nodeLabels))
	for name, labels := range c.nodeLabels {
		facts[name] = NodeFacts{Labels: labels, ProviderID: c.providerIDs[name], size: c.nodeSizes[name]}
	}
	return facts, c.nodeLabelsErr
}

// newTestIndex builds a node index; every address's node is a node too.
func newTestIndex(names []string, addresses map[string]string) *nodeIndex {
	index := &nodeIndex{names: map[string]bool{}, byAddress: map[string]string{}}
	for _, name := range names {
		index.names[name] = true
	}
	for address, name := range addresses {
		index.byAddress[address] = name
		index.names[name] = true
	}
	return index
}

func sample(value float64, labels ...string) Sample {
	m := make(map[string]string, len(labels)/2)
	for i := 0; i+1 < len(labels); i += 2 {
		m[labels[i]] = labels[i+1]
	}
	return Sample{Labels: m, Value: value}
}
