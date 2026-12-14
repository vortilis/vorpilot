// collect_kubelet_test.go: the kubelet metric parser stops after its family
// and honours its limit; the plan asks up to two Ready nodes per group, only
// the nodes the cgroup rules are about, at most maxCgroupGroups; a group's
// second node is asked only after a failure it may not share; the coverage
// tells refused, partial and silent apart.
package upgrade

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

func TestParseCgroupVersion(t *testing.T) {
	tail := strings.Repeat("kubelet_container_log_filesystem_used_bytes{namespace=\"x\"} 1\n", 1000)
	version, err := parseCgroupVersion(strings.NewReader(kubeletMetrics+tail), int64(len(kubeletMetrics)+10))
	require.NoError(t, err, "the read stops at the next family, before the limit")
	require.Equal(t, 2, version)

	version, err = parseCgroupVersion(strings.NewReader("# HELP kubelet_cgroup_version x\nkubelet_cgroup_version{host=\"a\"} 1\n"), 1<<20)
	require.NoError(t, err)
	require.Equal(t, 1, version, "labels are read past")

	version, err = parseCgroupVersion(strings.NewReader("# HELP kubelet_active_pods x\nkubelet_active_pods 1\n# HELP kubelet_cri_losing_support x\n"), 1<<20)
	require.NoError(t, err)
	require.Zero(t, version, "the family is absent")

	version, err = parseCgroupVersion(strings.NewReader("kubelet_cgroup_version 3\n"), 1<<20)
	require.NoError(t, err)
	require.Zero(t, version, "neither 1 nor 2")

	_, err = parseCgroupVersion(strings.NewReader(kubeletMetrics), 40)
	require.ErrorIs(t, err, errMetricsTooLarge)

	_, ok := sampleValue("kubelet_cgroup_versionx 1", cgroupMetric)
	require.False(t, ok, "another family")
}

func TestPlanCgroups(t *testing.T) {
	notReady := linuxNode("b1", "b", PoolManaged, "v1.33.1", "Ubuntu 22.04.5 LTS", "containerd://2.0.5")
	notReady.Ready = false
	windows := linuxNode("w", "w", PoolManaged, "v1.33.1", "Windows Server 2022 Datacenter", "containerd://1.7.20")
	windows.OS = osWindows
	nodes := []NodeFacts{
		notReady,
		linuxNode("b2", "b", PoolManaged, "v1.33.1", "Ubuntu 22.04.5 LTS", "containerd://2.0.5"),
		linuxNode("b3", "b", PoolManaged, "v1.33.1", "Ubuntu 22.04.5 LTS", "containerd://2.0.5"),
		linuxNode("old", "o", PoolManaged, "v1.30.9", "Ubuntu 22.04.5 LTS", "containerd://1.7.27"),
		linuxNode("new", "n", PoolManaged, "v1.35.0", "Ubuntu 22.04.5 LTS", "containerd://2.0.5"),
		linuxNode("f", "Fargate", PoolFargate, "v1.33.1", "Amazon Linux 2", "containerd://1.7.27"),
		windows,
	}
	stuck := linuxNode("s", "s", PoolManaged, "v1.33.1", "Ubuntu 22.04.5 LTS", "containerd://2.0.5")
	stuck.Ready = false
	nodes = append(nodes, stuck)
	plan := planCgroups(nodes)
	require.Equal(t, 3, plan.total, "b, o and s: not the 1.35 kubelet, Fargate or Windows")
	require.Equal(t, []nodeGroup{groupOf(nodes[1])}, plan.order)
	require.Equal(t, []string{"b2", "b3"}, plan.ask[groupOf(nodes[1])], "the first two Ready nodes")
	require.Equal(t, 1, plan.tooOld)
	require.Equal(t, 1, plan.noReady)

	var many []NodeFacts
	for i := range maxCgroupGroups + 6 {
		many = append(many, linuxNode(fmt.Sprintf("n%d", i), fmt.Sprintf("p%d", i), PoolManaged, "v1.33.1", "Ubuntu 22.04.5 LTS", "containerd://2.0.5"))
	}
	plan = planCgroups(many)
	require.Len(t, plan.order, maxCgroupGroups)
	require.Equal(t, 6, plan.overCap)
}

// kubelets answers for each node: a version, or an error. asked, when not
// nil, records the nodes asked.
func kubelets(answers map[string]any, asked ...*[]string) RawGetter {
	var mu sync.Mutex
	return func(_ context.Context, path string, _ url.Values, _ string) (io.ReadCloser, error) {
		node := strings.TrimSuffix(strings.TrimPrefix(path, "/api/v1/nodes/"), "/proxy/metrics")
		if len(asked) > 0 {
			mu.Lock()
			*asked[0] = append(*asked[0], node)
			mu.Unlock()
		}
		switch answer := answers[node].(type) {
		case int:
			return io.NopCloser(strings.NewReader(fmt.Sprintf("kubelet_cgroup_version %d\n", answer))), nil
		case error:
			return nil, answer
		}
		return nil, apierrors.NewNotFound(schema.GroupResource{Resource: "nodes"}, node)
	}
}

func TestCollectCgroups(t *testing.T) {
	forbidden := apierrors.NewForbidden(schema.GroupResource{Resource: "nodes/proxy"}, "a", errors.New("no"))
	nodes := []NodeFacts{
		linuxNode("a", "pa", PoolManaged, "v1.33.1", "Ubuntu 22.04.5 LTS", "containerd://2.0.5"),
		linuxNode("a2", "pa", PoolManaged, "v1.33.1", "Ubuntu 22.04.5 LTS", "containerd://2.0.5"),
		linuxNode("b", "pb", PoolManaged, "v1.33.1", "Ubuntu 22.04.5 LTS", "containerd://2.0.5"),
	}

	var asked []string
	answers, coverage := collectCgroups(context.Background(), kubelets(map[string]any{"a": forbidden, "b": forbidden}, &asked), nodes)
	require.Empty(t, answers)
	require.Equal(t, CoverageNoAccess, coverage.State)
	require.Contains(t, coverage.Note, "get nodes/proxy")
	require.ElementsMatch(t, []string{"a", "b"}, asked, "a refusal is not asked again: a2 would refuse too")

	answers, coverage = collectCgroups(context.Background(), kubelets(map[string]any{"a": 1, "b": forbidden}), nodes)
	require.Equal(t, CoveragePartial, coverage.State)
	require.Equal(t, 1, coverage.Scanned)
	require.Equal(t, 2, coverage.Total)
	applyCgroups(nodes, answers)
	require.Equal(t, 1, nodes[1].Cgroup, "a answers for its group")
	require.Equal(t, "a", nodes[1].CgroupFrom)
	require.Zero(t, nodes[2].Cgroup)

	_, coverage = collectCgroups(context.Background(), kubelets(map[string]any{"a": 0, "b": 0}), nodes)
	require.Equal(t, CoverageNoData, coverage.State, "the kubelets did not report it")
	require.Contains(t, coverage.Note, "did not report it")

	_, coverage = collectCgroups(context.Background(), kubelets(nil), []NodeFacts{linuxNode("x", "", PoolSelfManaged, "v1.35.0", "Ubuntu", "containerd://2.0.5")})
	require.Equal(t, CoverageNotApplicable, coverage.State)

	unavailable := apierrors.NewServiceUnavailable("no route to the kubelet")
	reset := errors.New("connection reset by peer")
	_, coverage = collectCgroups(context.Background(), kubelets(map[string]any{"a": unavailable, "a2": reset, "b": forbidden}), nodes)
	require.Equal(t, CoverageFailed, coverage.State, "not every refusal is a permission")
	require.Contains(t, coverage.Note, "2 node groups not read.")
	require.Contains(t, coverage.Note, "no route to the kubelet", "the first node's error")
	require.NotContains(t, coverage.Note, "connection reset")
}

// A node that fails in a way the next one may not makes the check ask the
// next Ready node of its group, once, after every group's first ask.
func TestCollectCgroups_AsksAnotherNodeOfTheGroup(t *testing.T) {
	nodes := []NodeFacts{
		linuxNode("a", "pa", PoolManaged, "v1.33.1", "Ubuntu 22.04.5 LTS", "containerd://2.0.5"),
		linuxNode("a2", "pa", PoolManaged, "v1.33.1", "Ubuntu 22.04.5 LTS", "containerd://2.0.5"),
		linuxNode("a3", "pa", PoolManaged, "v1.33.1", "Ubuntu 22.04.5 LTS", "containerd://2.0.5"),
		linuxNode("b", "pb", PoolManaged, "v1.33.1", "Ubuntu 22.04.5 LTS", "containerd://2.0.5"),
	}
	unreachable := errors.New("dial tcp 10.0.0.1:10250: connect: no route to host")
	var asked []string
	answers, coverage := collectCgroups(context.Background(), kubelets(map[string]any{"a": unreachable, "a2": 1, "b": 2}, &asked), nodes)
	require.Equal(t, CoverageChecked, coverage.State)
	require.Empty(t, coverage.Note)
	require.Equal(t, cgroupAnswer{node: "a2", version: 1}, answers[groupOf(nodes[0])], "a2 answers for its group")
	require.Equal(t, "a2", asked[len(asked)-1], "the retry comes after every first ask")

	asked = nil
	gone := apierrors.NewNotFound(schema.GroupResource{Resource: "nodes"}, "a")
	_, coverage = collectCgroups(context.Background(), kubelets(map[string]any{"a": gone, "a2": unreachable, "a3": 1, "b": 2}, &asked), nodes)
	require.ElementsMatch(t, []string{"a", "a2", "b"}, asked, "at most two nodes per group: a3 is not asked")
	require.Equal(t, CoveragePartial, coverage.State)
	require.Contains(t, coverage.Note, "1 node group not read.")
	require.Contains(t, coverage.Note, "no route to host", "a gone node gives way to the next node's error")

	_, coverage = collectCgroups(context.Background(), kubelets(map[string]any{"b": gone}), []NodeFacts{nodes[3]})
	require.Equal(t, "1 node group not read. The node asked was deleted during the check.", coverage.Note)

	asked = nil
	_, coverage = collectCgroups(context.Background(), kubelets(map[string]any{"a": errMetricsTooLarge, "b": 2}, &asked), nodes)
	require.ElementsMatch(t, []string{"a", "b"}, asked, "the next node's metrics would be as large")
	require.Contains(t, coverage.Note, "larger than the check reads")

	asked = nil
	_, _ = collectCgroups(context.Background(), kubelets(map[string]any{"a": 0, "b": 2}, &asked), nodes)
	require.ElementsMatch(t, []string{"a", "b"}, asked, "a kubelet without the metric speaks for its group")

	asked = nil
	alone := []NodeFacts{nodes[3]}
	_, coverage = collectCgroups(context.Background(), kubelets(map[string]any{"b": unreachable}, &asked), alone)
	require.Equal(t, []string{"b"}, asked, "no other Ready node in the group")
	require.Equal(t, CoverageFailed, coverage.State)
}

// Once the check's time is up after the first round, no group is asked again.
func TestCollectCgroups_NoRetryOnceTheCheckEnds(t *testing.T) {
	nodes := []NodeFacts{
		linuxNode("a", "pa", PoolManaged, "v1.33.1", "Ubuntu 22.04.5 LTS", "containerd://2.0.5"),
		linuxNode("a2", "pa", PoolManaged, "v1.33.1", "Ubuntu 22.04.5 LTS", "containerd://2.0.5"),
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var asked []string
	raw := func(_ context.Context, path string, _ url.Values, _ string) (io.ReadCloser, error) {
		asked = append(asked, path)
		cancel() // the check's time runs out while a is asked
		return nil, errors.New("connection reset by peer")
	}
	_, coverage := collectCgroups(ctx, raw, nodes)
	require.Equal(t, []string{"/api/v1/nodes/a/proxy/metrics"}, asked, "a2 is not asked")
	require.Equal(t, CoverageFailed, coverage.State)
	require.Contains(t, coverage.Note, "connection reset by peer", "a's error")
}

func TestAskAnotherNode(t *testing.T) {
	ctx := context.Background()
	group := schema.GroupResource{Resource: "nodes"}
	require.True(t, askAnotherNode(ctx, errors.New("connection reset by peer")))
	require.True(t, askAnotherNode(ctx, context.DeadlineExceeded), "the node's own timeout")
	require.True(t, askAnotherNode(ctx, apierrors.NewServiceUnavailable("x")))
	require.True(t, askAnotherNode(ctx, apierrors.NewInternalError(errors.New("x"))))
	require.True(t, askAnotherNode(ctx, apierrors.NewNotFound(group, "a")), "the node is gone")
	require.False(t, askAnotherNode(ctx, apierrors.NewForbidden(group, "a", errors.New("no"))))
	require.False(t, askAnotherNode(ctx, apierrors.NewUnauthorized("no")))
	require.False(t, askAnotherNode(ctx, apierrors.NewTooManyRequests("slow down", 1)))
	require.False(t, askAnotherNode(ctx, fmt.Errorf("read: %w", errMetricsTooLarge)))

	done, cancel := context.WithCancel(ctx)
	cancel()
	require.False(t, askAnotherNode(done, errors.New("connection reset by peer")), "the check's time is up")
}

func TestCgroupCoverage_MetricsTooLarge(t *testing.T) {
	coverage := cgroupCoverage(cgroupPlan{total: 1}, 0, 0, []error{errMetricsTooLarge})
	require.Equal(t, CoverageFailed, coverage.State)
	require.Equal(t, "1 node group not read. The kubelet's metrics are larger than the check reads.", coverage.Note)
}
