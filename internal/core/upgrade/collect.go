// collect.go: Check — read the cluster with the caller's clients into Facts,
// then Evaluate. The version and the API discovery come first and fail the
// check when they fail (nothing can be judged without them); every other
// collector runs in parallel under its own timeout and reports how far it got
// as the coverage of its check, so a refusal or a slow list costs that check,
// not the report. Once the metric and the CRDs are in, an add-on pass scans
// the custom resources whose deprecated versions were requested (all of them,
// bounded, when the metric could not be read); once the CRDs are in, the
// Services webhooks, APIs and conversions call are followed. The nodes come
// first, before the rest: the platform is read from them, and the kubelets
// asked for their cgroup version are picked among them.
package upgrade

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"
	"sync"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/metadata"

	"vortilis.com/vorpilot/internal/core/helm"
)

// Names the collectors read.
const (
	kubeSystem         = "kube-system"
	kubeProxyName      = "kube-proxy"
	apiextensionsGroup = "apiextensions.k8s.io"
)

var (
	pdbGVK  = schema.GroupVersionKind{Group: "policy", Version: "v1", Kind: "PodDisruptionBudget"}
	podsGVR = schema.GroupVersionResource{Version: "v1", Resource: "pods"}
)

// HelmSource reads every release's current revision (helm.Reader).
type HelmSource interface {
	CurrentReleases(ctx context.Context, limit int, visit func(helm.CurrentRelease)) (helm.ReleaseScan, error)
}

// RawGetter GETs an absolute API path (with query params) and streams the
// body; a non-2xx answer is an error a Kubernetes status error can be read
// from (apierrors).
type RawGetter func(ctx context.Context, path string, params url.Values, accept string) (io.ReadCloser, error)

// Sources are the caller's clients of one cluster.
type Sources struct {
	Core     kubernetes.Interface
	Metadata metadata.Interface
	Raw      RawGetter
	Helm     HelmSource // nil: the Helm checks report no data
}

// Options bound a check.
type Options struct {
	Now time.Time
	// CollectorTimeout bounds each collector (default 30s).
	CollectorTimeout time.Duration
	// ObjectLimit bounds the objects one list reads (default 20000).
	ObjectLimit int
	// PageSize is the list page (default 500).
	PageSize int64
	// HelmReleaseLimit bounds the releases read (default 500).
	HelmReleaseLimit int
	// MetricsByteLimit bounds the metrics text read (default 64 MiB).
	MetricsByteLimit int64
}

func (o Options) withDefaults() Options {
	if o.Now.IsZero() {
		o.Now = time.Now()
	}
	if o.CollectorTimeout <= 0 {
		o.CollectorTimeout = 30 * time.Second
	}
	if o.ObjectLimit <= 0 {
		o.ObjectLimit = 20000
	}
	if o.PageSize <= 0 {
		o.PageSize = 500
	}
	if o.HelmReleaseLimit <= 0 {
		o.HelmReleaseLimit = 500
	}
	if o.MetricsByteLimit <= 0 {
		o.MetricsByteLimit = 64 << 20
	}
	return o
}

// ErrVersionUnreadable: the cluster's version does not parse.
var ErrVersionUnreadable = errors.New("cluster version is not readable")

// Check reads the cluster and judges it. An error is only what leaves nothing
// to judge — the version or the API discovery failing (a refusal, an
// unreachable cluster) — and comes back as the client returned it, so the
// caller maps it like any other Kubernetes error.
func Check(ctx context.Context, src Sources, support *SupportData, opts Options) (*Report, error) {
	opts = opts.withDefaults()
	disco := discovery.ToDiscoveryInterfaceWithContext(src.Core.Discovery())
	info, err := disco.ServerVersionWithContext(ctx)
	if err != nil {
		return nil, err
	}
	server, err := ParseServerVersion(info.GitVersion)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrVersionUnreadable, err)
	}
	served, err := collectServed(ctx, disco)
	if err != nil {
		return nil, err
	}
	facts := &Facts{Server: server, Served: served}
	withTimeout(ctx, opts, func(ctx context.Context) {
		facts.Nodes, facts.NodesCoverage = collectNodes(ctx, src.Core, opts)
	})
	facts.Platform = DetectPlatform(server, facts.Nodes, served.Groups)
	if len(facts.Nodes) == 0 && facts.Platform == PlatformKubernetes && facts.NodesCoverage.State != CoverageChecked {
		// AKS is told by its nodes only: without them it reads as Kubernetes.
		facts.NodesCoverage.Note = strings.TrimSpace(facts.NodesCoverage.Note + " Without nodes, the platform is read from the version alone.")
	}
	if facts.Platform == PlatformOpenShift {
		return Evaluate(facts, support, opts.Now), nil
	}
	rules := RulesFor(facts.Platform)
	collectInParallel(ctx, src, facts, rules, NewestTarget(support, rules), opts)
	pruneHelm(facts)
	return Evaluate(facts, support, opts.Now), nil
}

// collectInParallel runs every collector after the nodes, each under its own
// timeout, and puts together what they read once all are in.
func collectInParallel(ctx context.Context, src Sources, facts *Facts, rules Rules, newest Minor, opts Options) {
	server, served := facts.Server, facts.Served
	var wg sync.WaitGroup
	// early: the metric and the CRDs, which the add-on pass below needs; the
	// backends need the CRDs alone.
	var early, crdsRead sync.WaitGroup
	early.Add(2)
	crdsRead.Add(1)
	run := func(collect func(context.Context), done func()) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer done()
			withTimeout(ctx, opts, collect)
		}()
	}
	nothing := func() {}
	run(func(ctx context.Context) {
		facts.KubeProxyDaemonSet, facts.KubeProxyCoverage, facts.KubeProxyModeCoverage = collectKubeProxy(ctx, src.Core)
	}, nothing)
	// The nodes are read before and not written until all is in: the kubelets'
	// answers are put on them after the wait.
	var cgroups map[nodeGroup]cgroupAnswer
	run(func(ctx context.Context) {
		cgroups, facts.CgroupsCoverage = collectCgroups(ctx, src.Raw, facts.Nodes)
	}, nothing)
	var local localVolumes
	run(func(ctx context.Context) {
		facts.Volumes, facts.VolumesCoverage, local = collectStorage(ctx, src, served, rules, opts)
	}, nothing)
	run(func(ctx context.Context) {
		facts.Requests, facts.RequestsCoverage = collectRequests(ctx, src.Raw, server.Minor, opts)
	}, early.Done)
	run(func(ctx context.Context) {
		facts.Writers, facts.WritersCoverage = collectWriters(ctx, src.Metadata, served, server.Minor, newest, opts)
	}, nothing)
	// The components and the releases' charts are put together after the wait.
	var charts map[string]HelmChart
	run(func(ctx context.Context) {
		facts.Helm, charts, facts.HelmCoverage = collectHelm(ctx, src.Helm, served, opts)
	}, nothing)
	var crds crdScan
	run(func(ctx context.Context) {
		crds, facts.CRDsCoverage = collectCRDs(ctx, src.Raw, facts.Platform, opts)
		facts.CRDs = crds.crds
	}, func() { early.Done(); crdsRead.Done() })
	run(func(ctx context.Context) { facts.Drain = collectDrain(ctx, src, served, opts) }, nothing)
	var components componentScan
	run(func(ctx context.Context) {
		components, facts.ComponentsCoverage = collectComponents(ctx, src.Core, served, facts.Platform, opts)
	}, nothing)
	// The add-on pass starts as soon as the metric and the CRDs are in, the
	// backends as soon as the CRDs are, not after the slowest collector: who
	// writes the deprecated CRD versions, and what converts the CRDs.
	var addon addonScan
	after := func(ready *sync.WaitGroup, collect func(context.Context)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ready.Wait() // its own timeout starts once it can start
			withTimeout(ctx, opts, collect)
		}()
	}
	after(&early, func(ctx context.Context) {
		metricRead := facts.RequestsCoverage.State == CoverageChecked
		addon.uses, addon.coverage, addon.ran = collectAddonWriters(ctx, src.Metadata, facts.CRDs, facts.Requests, metricRead, opts)
	})
	after(&crdsRead, func(ctx context.Context) {
		facts.Unserved, facts.OutsideBackends, facts.BackendsCoverage = collectBackends(ctx, src, served, facts.Platform, crds.conversions, opts)
	})
	wg.Wait()
	if addon.ran {
		facts.Writers = append(facts.Writers, addon.uses...)
		facts.WritersCoverage = mergeWriterCoverage(facts.WritersCoverage, addon.coverage)
	}
	facts.Drain.LocalVolume, facts.Drain.LocalVolumeCount, facts.Drain.VolumesCoverage = local.pods, local.count, local.coverage
	applyCgroups(facts.Nodes, cgroups)
	if components.found != nil {
		facts.Components = components.withCharts(charts)
	}
}

// applyCgroups puts each group's answer on its nodes.
func applyCgroups(nodes []NodeFacts, answers map[nodeGroup]cgroupAnswer) {
	for i := range nodes {
		if answer, ok := answers[groupOf(nodes[i])]; ok {
			nodes[i].Cgroup, nodes[i].CgroupFrom = answer.version, answer.node
		}
	}
}

// addonScan is the add-on pass's result.
type addonScan struct {
	uses     []WriterUse
	coverage Coverage
	ran      bool
}

// pruneHelm drops the Helm kinds no finding uses — served, preferred-or-not
// versions the lifecycle table does not list and no CRD marks deprecated —
// and the releases left with nothing to judge.
func pruneHelm(facts *Facts) {
	deprecated := map[schema.GroupVersionKind]bool{}
	for _, crd := range facts.CRDs {
		for _, version := range crd.Versions {
			if version.Deprecated {
				deprecated[schema.GroupVersionKind{Group: crd.Group, Version: version.Name, Kind: crd.Kind}] = true
			}
		}
	}
	table := lifecycle()
	releases := facts.Helm[:0]
	for _, release := range facts.Helm {
		kinds := release.Kinds[:0]
		for _, kind := range release.Kinds {
			_, inTable := table.lookup(kind.GVK)
			if !facts.Served.Serves(kind.GVK) || inTable || deprecated[kind.GVK] {
				kinds = append(kinds, kind)
			}
		}
		release.Kinds = kinds
		if len(kinds) > 0 || release.KubeVersion != "" {
			releases = append(releases, release)
		}
	}
	facts.Helm = releases
}

func withTimeout(ctx context.Context, opts Options, fn func(context.Context)) {
	ctx, cancel := context.WithTimeout(ctx, opts.CollectorTimeout)
	defer cancel()
	fn(ctx)
}

// collectServed reads every served group, version and kind. A group whose
// discovery fails is marked so its kinds are unknown rather than gone; any
// other failure fails the check.
func collectServed(ctx context.Context, disco discovery.DiscoveryInterfaceWithContext) (ServedAPIs, error) {
	groups, lists, err := disco.ServerGroupsAndResourcesWithContext(ctx)
	served := ServedAPIs{
		Groups: map[string]bool{}, Kinds: map[schema.GroupVersionKind]string{}, Preferred: map[string]string{},
		Failed: map[schema.GroupVersion]bool{}, resources: map[schema.GroupVersionKind]servedResource{},
	}
	if err != nil {
		var failed *discovery.ErrGroupDiscoveryFailed
		if !errors.As(err, &failed) {
			return ServedAPIs{}, err
		}
		for gv := range failed.Groups {
			served.Failed[gv] = true
		}
	}
	for _, group := range groups {
		served.Groups[group.Name] = true
		served.Preferred[group.Name] = group.PreferredVersion.Version
	}
	for _, list := range lists {
		gv, err := schema.ParseGroupVersion(list.GroupVersion)
		if err != nil {
			continue
		}
		for _, resource := range list.APIResources {
			if strings.Contains(resource.Name, "/") {
				continue // a subresource
			}
			gvk := gv.WithKind(resource.Kind)
			served.Kinds[gvk] = resourceKey(gv.Group, resource.Name)
			served.resources[gvk] = servedResource{name: resource.Name, namespaced: resource.Namespaced, verbs: resource.Verbs}
		}
	}
	return served, nil
}

// coverageOf turns a collector's error into its coverage.
func coverageOf(err error, what string) Coverage {
	switch {
	case apierrors.IsForbidden(err):
		return Coverage{State: CoverageNoAccess, Note: "No permission to " + what + "."}
	case apierrors.IsNotFound(err):
		return Coverage{State: CoverageNoData, Note: "The cluster does not serve what is needed to " + what + "."}
	case errors.Is(err, context.DeadlineExceeded) || apierrors.IsTimeout(err):
		return Coverage{State: CoverageFailed, Note: "Timed out trying to " + what + "."}
	}
	return Coverage{State: CoverageFailed, Note: fmt.Sprintf("Could not %s: %s", what, shortError(err))}
}

// partialOf is the coverage of a list cut short after scanned objects.
func partialOf(err error, what string, scanned, total int) Coverage {
	coverage := coverageOf(err, what)
	if scanned > 0 {
		coverage.State = CoveragePartial
		coverage.Scanned, coverage.Total = scanned, total
	}
	return coverage
}

// shortError keeps an error message to one short line.
func shortError(err error) string {
	text := strings.ReplaceAll(err.Error(), "\n", " ")
	const limit = 200
	if len(text) > limit {
		text = text[:limit] + "…"
	}
	return text
}
