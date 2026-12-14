// collect_kubelet.go: the nodes' cgroup version, from the kubelets' own metric
// kubelet_cgroup_version (1 or 2, from 1.31), read through the API server's
// node proxy with the caller's credentials (get nodes/proxy). Nodes built
// alike run alike, so one Ready node of each group is asked: same pool, OS
// image, kernel, kubelet and runtime. When it fails in a way another node may
// not (unreachable, slow, gone), a second Ready node of the group is asked,
// after every group's first. Only the nodes the cgroup rules are about are
// asked (cgroupCandidate), a bounded number of groups, a few at a time, each
// read cut short after the family: kubelets write their families sorted by
// name, as the API server does.
package upgrade

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
)

const (
	cgroupMetric = "kubelet_cgroup_version"
	// maxCgroupGroups bounds the groups asked; maxCgroupAttempts the nodes
	// asked per group; cgroupConcurrency how many at once; cgroupNodeTimeout
	// and kubeletMetricsLimit each read.
	maxCgroupGroups     = 24
	maxCgroupAttempts   = 2
	cgroupConcurrency   = 6
	cgroupNodeTimeout   = 5 * time.Second
	kubeletMetricsLimit = 4 << 20
)

// nodeGroup is the nodes one kubelet answers for.
type nodeGroup struct{ pool, osImage, kernel, kubelet, runtime string }

func groupOf(n NodeFacts) nodeGroup {
	return nodeGroup{pool: n.Pool, osImage: n.OSImage, kernel: n.KernelVersion, kubelet: n.Kubelet, runtime: n.Runtime}
}

// cgroupAnswer is what one kubelet reported.
type cgroupAnswer struct {
	node    string
	version int
}

// cgroupPlan is the groups to ask, by group, and why the others are not.
type cgroupPlan struct {
	ask     map[nodeGroup][]string // group → its Ready nodes to ask, in turn
	order   []nodeGroup            // ask's groups in node order
	total   int                    // groups the rules are about
	tooOld  int                    // kubelets older than 1.31: no metric
	noReady int                    // no Ready node to ask
	overCap int                    // past maxCgroupGroups
}

// planCgroups groups the candidate nodes and picks up to maxCgroupAttempts
// Ready nodes of each.
func planCgroups(nodes []NodeFacts) cgroupPlan {
	plan := cgroupPlan{ask: map[nodeGroup][]string{}}
	seen := map[nodeGroup]bool{}
	ready := map[nodeGroup][]string{}
	var groups []nodeGroup
	for _, node := range nodes {
		if !cgroupCandidate(node) {
			continue
		}
		group := groupOf(node)
		if !seen[group] {
			seen[group] = true
			groups = append(groups, group)
		}
		if node.Ready && len(ready[group]) < maxCgroupAttempts && !node.KubeletMinor.Less(cgroupMetricMinor) {
			ready[group] = append(ready[group], node.Name)
		}
	}
	plan.total = len(groups)
	for _, group := range groups {
		kubelet, _ := MinorOfTag(group.kubelet)
		switch {
		case kubelet.Less(cgroupMetricMinor):
			plan.tooOld++
		case len(ready[group]) == 0:
			plan.noReady++
		case len(plan.order) >= maxCgroupGroups:
			plan.overCap++
		default:
			plan.ask[group] = ready[group]
			plan.order = append(plan.order, group)
		}
	}
	return plan
}

// collectCgroups asks the planned kubelets, a round per attempt: every
// group's first node, then the next node of the groups whose last one failed
// in a way it may not share — so a retry never takes a slot from a first ask.
// The answers by group; a group that stays unread counts its first error.
func collectCgroups(ctx context.Context, raw RawGetter, nodes []NodeFacts) (map[nodeGroup]cgroupAnswer, Coverage) {
	plan := planCgroups(nodes)
	if plan.total == 0 {
		return nil, Coverage{State: CoverageNotApplicable,
			Note: "No node to ask: every Linux node runs kubelet 1.35 or newer, or the platform runs it."}
	}
	if raw == nil {
		return nil, Coverage{State: CoverageNoData, Note: "No client to read the kubelets' metrics."}
	}
	tally := cgroupTally{answers: map[nodeGroup]cgroupAnswer{}, failed: map[nodeGroup]error{}}
	pending := plan.order
	for attempt := 0; len(pending) > 0; attempt++ {
		var again []nodeGroup
		for _, result := range askKubelets(ctx, raw, pending, plan.ask, attempt) {
			if tally.record(ctx, result, attempt+1 < len(plan.ask[result.group])) {
				again = append(again, result.group)
			}
		}
		pending = again
	}
	var errs []error
	for _, group := range plan.order {
		if err := tally.failed[group]; err != nil {
			errs = append(errs, err)
		}
	}
	return tally.answers, cgroupCoverage(plan, len(tally.answers), tally.silent, errs)
}

// cgroupTally is what the rounds told, by group.
type cgroupTally struct {
	answers map[nodeGroup]cgroupAnswer
	// failed is the group's error while no node answered: the first, unless
	// that node was gone (404) — the next node's error says more.
	failed map[nodeGroup]error
	silent int // kubelets that answered without the metric
}

// record takes one kubelet's result; whether to ask the group's next node
// (more: the group has one).
func (t *cgroupTally) record(ctx context.Context, result kubeletResult, more bool) bool {
	switch {
	case result.err != nil:
		if first := t.failed[result.group]; first == nil || apierrors.IsNotFound(first) {
			t.failed[result.group] = result.err
		}
		return more && askAnotherNode(ctx, result.err)
	case result.version == 0:
		t.silent++
	default:
		t.answers[result.group] = cgroupAnswer{node: result.node, version: result.version}
	}
	delete(t.failed, result.group) // a later node answered for the group
	return false
}

// kubeletResult is what one kubelet asked for a group told.
type kubeletResult struct {
	group   nodeGroup
	node    string
	version int
	err     error
}

// askKubelets asks the attempt-th node of each group, cgroupConcurrency at a
// time; a group whose turn the context's end takes gets its error.
func askKubelets(ctx context.Context, raw RawGetter, groups []nodeGroup, ask map[nodeGroup][]string, attempt int) []kubeletResult {
	results := make([]kubeletResult, len(groups))
	var wg sync.WaitGroup
	slots := make(chan struct{}, cgroupConcurrency)
	for i, group := range groups {
		results[i] = kubeletResult{group: group, node: ask[group][attempt]}
		wg.Add(1)
		go func(result *kubeletResult) {
			defer wg.Done()
			select {
			case slots <- struct{}{}:
			case <-ctx.Done():
				result.err = ctx.Err()
				return
			}
			defer func() { <-slots }()
			result.version, result.err = readCgroupVersion(ctx, raw, result.node)
		}(&results[i])
	}
	wg.Wait()
	return results
}

// askAnotherNode: the failure may be the node's own — unreachable, slow, the
// API server's proxy to it failing (5xx), the node gone since the list (404)
// — and the check still has time. A refusal (401, 403), throttling (429) or
// metrics larger than the check reads would be the same on any node. Other
// failures the same on every node (the caller's credentials, TLS, the API
// server itself) are not told apart from the node's: they cost one more
// round, within the collector's timeout.
func askAnotherNode(ctx context.Context, err error) bool {
	if ctx.Err() != nil || errors.Is(err, errMetricsTooLarge) {
		return false
	}
	var status apierrors.APIStatus
	if errors.As(err, &status) {
		code := status.Status().Code
		return code >= http.StatusInternalServerError || code == http.StatusNotFound
	}
	return true // the connection, the node's own timeout, the body cut short
}

// readCgroupVersion reads one kubelet's metric; 0 when it does not report it.
func readCgroupVersion(ctx context.Context, raw RawGetter, node string) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, cgroupNodeTimeout)
	defer cancel()
	body, err := raw(ctx, "/api/v1/nodes/"+url.PathEscape(node)+"/proxy/metrics", nil, "text/plain")
	if err != nil {
		return 0, err
	}
	defer func() { _ = body.Close() }()
	return parseCgroupVersion(body, kubeletMetricsLimit)
}

// cgroupCoverage says how many groups told their cgroup version, and why the
// others did not.
func cgroupCoverage(plan cgroupPlan, answered, silent int, errs []error) Coverage {
	var notes []string
	if plan.tooOld > 0 {
		notes = append(notes, fmt.Sprintf("%d %s on kubelets older than 1.31, which do not report it.", plan.tooOld, groupsWord(plan.tooOld)))
	}
	if plan.noReady > 0 {
		notes = append(notes, fmt.Sprintf("%d %s with no Ready node to ask.", plan.noReady, groupsWord(plan.noReady)))
	}
	if plan.overCap > 0 {
		notes = append(notes, fmt.Sprintf("%d %s not asked: the check asks at most %d.", plan.overCap, groupsWord(plan.overCap), maxCgroupGroups))
	}
	if silent > 0 {
		notes = append(notes, fmt.Sprintf("%d %s whose kubelet did not report it.", silent, groupsWord(silent)))
	}
	coverage := Coverage{State: CoverageChecked, Scanned: answered, Total: plan.total}
	if len(errs) > 0 {
		failed := coverageOf(errs[0], "read the kubelets' metrics (get nodes/proxy)")
		switch {
		case errors.Is(errs[0], errMetricsTooLarge):
			failed.Note = "The kubelet's metrics are larger than the check reads."
		case apierrors.IsNotFound(errs[0]):
			failed.Note = "The node asked was deleted during the check."
		}
		notes = append(notes, fmt.Sprintf("%d %s not read. %s", len(errs), groupsWord(len(errs)), sentence(failed.Note)))
		if answered == 0 {
			coverage.State = CoverageFailed
			if allForbidden(errs) {
				coverage.State = CoverageNoAccess
			}
		}
	}
	if coverage.State == CoverageChecked && answered < plan.total {
		coverage.State = CoveragePartial
		if answered == 0 { // none asked, or none reported
			coverage.State = CoverageNoData
		}
	}
	coverage.Note = strings.Join(notes, " ")
	return coverage
}

func groupsWord(n int) string { return plural(n, "node group", "node groups") }

// sentence ends text with a period.
func sentence(text string) string {
	if text == "" || strings.HasSuffix(text, ".") {
		return text
	}
	return text + "."
}

func allForbidden(errs []error) bool {
	for _, err := range errs {
		if !apierrors.IsForbidden(err) {
			return false
		}
	}
	return true
}

// parseCgroupVersion reads kubelet_cgroup_version from a kubelet's metrics
// text, at most limit bytes: 0 when the family is absent or holds neither 1
// nor 2.
func parseCgroupVersion(body io.Reader, limit int64) (int, error) {
	reader := bufio.NewReaderSize(io.LimitReader(body, limit+1), 32<<10)
	var read int64
	for {
		line, err := reader.ReadString('\n')
		read += int64(len(line))
		if read > limit {
			return 0, errMetricsTooLarge
		}
		line = strings.TrimRight(line, "\r\n")
		if family, ok := commentFamily(line); ok && family > cgroupMetric {
			return 0, nil // sorted: the family is past (or absent)
		}
		if value, ok := sampleValue(line, cgroupMetric); ok {
			if value == 1 || value == 2 {
				return int(value), nil
			}
			return 0, nil
		}
		if errors.Is(err, io.EOF) {
			return 0, nil
		}
		if err != nil {
			return 0, err
		}
	}
}

// sampleValue reads the value of a series of family name, with or without
// labels.
func sampleValue(line, name string) (float64, bool) {
	rest, ok := strings.CutPrefix(line, name)
	if !ok {
		return 0, false
	}
	switch {
	case strings.HasPrefix(rest, "{"):
		if _, rest, ok = parseLabels(rest[1:]); !ok {
			return 0, false
		}
	case !strings.HasPrefix(rest, " "):
		return 0, false // another family that starts with name
	}
	valueText, _, _ := strings.Cut(strings.TrimSpace(rest), " ")
	value, err := strconv.ParseFloat(valueText, 64)
	return value, err == nil
}
