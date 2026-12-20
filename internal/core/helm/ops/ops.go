// ops.go runs one operation with the Helm 4 SDK. An operation is bounded by
// its own timeout, never by the request that started it — a closed tab must
// not leave a release half rolled back: the timeout bounds Helm's wait and,
// set on the client config, every API call (a hung request cannot hold the
// release past it).
//
// Rollback keeps each release's apply method (ServerSideApply "auto", the CLI
// default) and the CLI's history limit; it waits for the resources to become
// ready, so the result says whether the release really came up. Uninstall runs
// the delete hooks and leaves resources annotated helm.sh/resource-policy: keep,
// as the CLI does, and waits only for its hooks (the CLI default). A values
// upgrade renders the chart the latest revision stores with the user's values
// whole, parent-only (parentonly.go), keeping the apply method and the
// history limit as a rollback does; its dry run is the preview. A chart
// upgrade renders another version of the chart, downloaded by the caller,
// whole — its subcharts come vendored in the archive — with the user's values
// whole, as `helm upgrade --reset-values -f` does. MapAPIs rewrites the
// release's records for APIs the cluster no longer serves (mapapis.go).
package ops

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"helm.sh/helm/v4/pkg/action"
	ci "helm.sh/helm/v4/pkg/chart"
	chart "helm.sh/helm/v4/pkg/chart/v2"
	"helm.sh/helm/v4/pkg/kube"
	release "helm.sh/helm/v4/pkg/release/v1"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/rest"

	"vortilis.com/vorpilot/internal/core/helm"
	"vortilis.com/vorpilot/internal/core/helm/mapapis"
)

// Kind is the operation.
type Kind int

const (
	// Rollback rolls the release back to Request.Revision; to the current
	// revision it is a redeploy: a new revision with the same manifest.
	Rollback Kind = iota + 1
	// Uninstall removes the release.
	Uninstall
	// UpgradeValues upgrades the release with new user values, from the chart
	// its latest revision stores, parent-only (parentonly.go).
	UpgradeValues
	// UpgradeChart upgrades the release to Request.Chart, another version of
	// its chart, with the user's values; the whole chart renders.
	UpgradeChart
	// Install installs Request.Chart as a new release (install.go).
	Install
	// MapAPIs rewrites the release's records for APIs the cluster no longer
	// serves, as helm mapkubeapis does (mapapis.go).
	MapAPIs
)

func (k Kind) String() string {
	switch k {
	case Rollback:
		return "rollback"
	case Uninstall:
		return "uninstall"
	case UpgradeValues:
		return "upgrade-values"
	case UpgradeChart:
		return "upgrade-chart"
	case Install:
		return "install"
	case MapAPIs:
		return "map-apis"
	}
	return fmt.Sprintf("kind(%d)", int(k))
}

// MaxHistory is the revisions a rollback keeps, as the Helm CLI does (the SDK
// keeps every revision unless told).
const MaxHistory = 10

// DefaultTimeout bounds an operation when the caller sets none (the CLI's;
// the service passes SCOUT_HELM_OPERATION_TIMEOUT, whose default is the same).
const DefaultTimeout = 5 * time.Minute

// Request is one operation on one release.
type Request struct {
	Kind      Kind
	Namespace string
	Release   string
	// Revision is the rollback target (> 0); unused by Uninstall.
	Revision int
	// KeepHistory leaves the release records behind (status uninstalled),
	// so the release can be rolled back later.
	KeepHistory bool
	Timeout     time.Duration
	// Values are an upgrade's new user values, whole: they replace the
	// previous ones (no merge); an install's user values.
	Values map[string]any
	// Chart is UpgradeChart's target chart, or the chart Install installs,
	// loaded in memory.
	Chart *chart.Chart
	// CreateNamespace: Install creates the namespace when it does not exist.
	CreateNamespace bool
	// Subcharts make an UpgradeValues a full render: the stored chart's
	// dependencies, fetched, one per Chart.yaml dependency in its order
	// (fullrender.go). Nil renders the parent only.
	Subcharts []*chart.Chart
	// DryRun renders an upgrade or an install; the caller has the API server
	// try the result (dryrun.go, installcheck.go). Nothing is stored or
	// applied.
	DryRun bool
	// MapAPIs: the latest revision and the mapping's digest the plan showed,
	// which the operation must find unchanged.
	ExpectedRevision int
	MappingDigest    string
	// served stands for the cluster's discovery in tests (nil: the cluster's).
	served mapapis.Served
}

// Validate reports a request the SDK must not see. A chart upgrade's chart is
// checked when it runs: callers validate the request before downloading it.
func (r Request) Validate() error {
	renders := r.Kind == UpgradeValues || r.Kind == UpgradeChart || r.Kind == Install
	switch {
	case r.Namespace == "" || r.Release == "":
		return errors.New("namespace and release are required")
	case r.Kind == Rollback && r.Revision <= 0:
		return errors.New("a rollback needs a revision")
	case r.Kind != Rollback && r.Kind != Uninstall && r.Kind != MapAPIs && !renders:
		return fmt.Errorf("unknown operation %v", r.Kind)
	case r.DryRun && !renders:
		return errors.New("only an upgrade or an install has a dry run")
	case r.Subcharts != nil && r.Kind != UpgradeValues:
		return errors.New("only a values upgrade renders fetched subcharts")
	}
	return r.validateOwn()
}

// validateOwn refuses an install's own options on other operations, and a
// map without what its plan showed.
func (r Request) validateOwn() error {
	if r.CreateNamespace && r.Kind != Install {
		return errors.New("only an install creates its namespace")
	}
	if r.Kind == MapAPIs && (r.ExpectedRevision <= 0 || r.MappingDigest == "") {
		return errors.New("mapping the APIs needs the revision and the mapping its plan showed")
	}
	return nil
}

// Result is what a finished operation reports.
type Result struct {
	// Kept are the resources an uninstall left by their resource policy,
	// as "Kind/name".
	Kept []string
	// Manifest is the manifest an upgrade or an install produced (or would, on
	// a dry run).
	Manifest string
	// Hooks are that revision's hooks of the operation: pre- and post-upgrade
	// for an upgrade, pre- and post-install for an install.
	Hooks []helm.Hook
	// ChartValues are the chart's values as that revision stores them: Helm
	// merges the enabled subcharts' defaults in before storing the chart.
	ChartValues map[string]any
	// Mapped counts the objects MapAPIs moved or removed.
	Mapped int
}

// Progress receives the SDK's own account of the operation, a line at a time.
type Progress func(message string)

// Run performs the operation with config, the caller's credentials. The
// caller's context is not used: the operation's life is its timeout.
func Run(_ context.Context, config *rest.Config, req Request, progress Progress) (Result, error) {
	if err := req.Validate(); err != nil {
		return Result{}, err
	}
	bounded := rest.CopyConfig(config)
	bounded.Timeout = timeoutOf(req)
	cfg := action.NewConfiguration(action.ConfigurationSetLogger(progressHandler{progress: progress}))
	if err := cfg.Init(newRESTGetter(bounded, req.Namespace), req.Namespace, "secret"); err != nil {
		return Result{}, err
	}
	if req.Kind == MapAPIs {
		// An uncached client, as the plan's: the getter's cached one answers
		// an unserved group/version with its own error, not NotFound, and
		// reads the whole discovery to do it.
		client, err := discovery.NewDiscoveryClientForConfig(bounded)
		if err != nil {
			return Result{}, err
		}
		req.served = mapapis.NewDiscovery(context.Background(), client)
	}
	return runWith(cfg, req)
}

// runWith runs a validated request on an initialised configuration (tests
// give it an in-memory store and a fake cluster).
func runWith(cfg *action.Configuration, req Request) (Result, error) {
	timeout := timeoutOf(req)
	switch req.Kind {
	case Rollback:
		rb := action.NewRollback(cfg)
		rb.Version = req.Revision
		rb.MaxHistory = MaxHistory
		rb.Timeout = timeout
		rb.WaitStrategy = kube.StatusWatcherStrategy
		return Result{}, rb.Run(req.Release)
	case UpgradeValues:
		return upgradeValues(cfg, req, timeout)
	case UpgradeChart:
		return upgradeChart(cfg, req, timeout)
	case Install:
		return install(cfg, req, timeout)
	case MapAPIs:
		if req.served == nil {
			return Result{}, errors.New("no discovery to read the cluster's APIs")
		}
		return mapAPIs(cfg, req, req.served, time.Now())
	default:
		un := action.NewUninstall(cfg)
		un.KeepHistory = req.KeepHistory
		un.Timeout = timeout
		un.WaitStrategy = kube.HookOnlyStrategy
		un.DeletionPropagation = "background"
		resp, err := un.Run(req.Release)
		if resp == nil {
			return Result{}, err
		}
		return Result{Kept: parseKept(resp.Info)}, err
	}
}

// timeoutOf is the request's timeout, DefaultTimeout when it sets none.
func timeoutOf(req Request) time.Duration {
	if req.Timeout > 0 {
		return req.Timeout
	}
	return DefaultTimeout
}

// upgradeValues upgrades from the chart of the latest revision with the new
// values, carrying the subcharts over (parentonly.go), or rendering the
// fetched ones (fullrender.go).
func upgradeValues(cfg *action.Configuration, req Request, timeout time.Duration) (Result, error) {
	latest, err := cfg.Releases.Last(req.Release)
	if err != nil {
		return Result{}, err
	}
	prev, ok := latest.(*release.Release)
	if !ok || prev.Chart == nil {
		return Result{}, fmt.Errorf("release %s has no chart to upgrade from", req.Release)
	}
	if req.Subcharts != nil {
		full, err := withSubcharts(prev.Chart, req.Subcharts)
		if err != nil {
			return Result{}, err
		}
		return runUpgrade(newUpgrade(cfg, req, timeout), req, full)
	}
	docs, err := subchartDocuments(prev)
	if err != nil {
		return Result{}, fmt.Errorf("previous subchart objects: %w", err)
	}
	up := newUpgrade(cfg, req, timeout)
	up.PostRenderer = keepSubcharts{docs: docs}
	return runUpgrade(up, req, prev.Chart)
}

// upgradeChart upgrades to the requested chart, whole. A chart whose
// Chart.yaml names dependencies the archive does not carry is refused, as the
// CLI does: rendering it would drop their objects from the release.
func upgradeChart(cfg *action.Configuration, req Request, timeout time.Duration) (Result, error) {
	if req.Chart == nil || req.Chart.Metadata == nil {
		return Result{}, errors.New("a chart upgrade needs the chart")
	}
	if err := checkVendored(req.Chart); err != nil {
		return Result{}, err
	}
	return runUpgrade(newUpgrade(cfg, req, timeout), req, req.Chart)
}

// checkVendored refuses a chart whose Chart.yaml names dependencies its
// archive does not carry, as the CLI does: rendering it would drop their
// objects.
func checkVendored(c *chart.Chart) error {
	deps := c.Metadata.Dependencies
	if len(deps) == 0 {
		return nil
	}
	reqs := make([]ci.Dependency, len(deps))
	for i, d := range deps {
		reqs[i] = d
	}
	if err := action.CheckDependencies(c, reqs); err != nil {
		return fmt.Errorf("chart %s %s: %w", c.Name(), c.Metadata.Version, err)
	}
	return nil
}

// newUpgrade is an upgrade with the user's values whole, the CLI's history
// limit and apply method, waiting for the resources to become ready.
func newUpgrade(cfg *action.Configuration, req Request, timeout time.Duration) *action.Upgrade {
	up := action.NewUpgrade(cfg)
	up.Namespace = req.Namespace
	up.ResetValues = true
	up.MaxHistory = MaxHistory
	up.Timeout = timeout
	up.WaitStrategy = kube.StatusWatcherStrategy
	// Helm's schema check follows a schema's references to files and URLs;
	// runUpgrade checks with one that does not (schema.go).
	up.SkipSchemaValidation = true
	if req.DryRun {
		up.DryRunStrategy = action.DryRunServer
	}
	return up
}

func runUpgrade(up *action.Upgrade, req Request, target *chart.Chart) (Result, error) {
	values := req.Values
	if values == nil {
		values = map[string]any{}
	}
	if err := validateValues(target, values); err != nil {
		return Result{}, err
	}
	out, err := up.Run(req.Release, target, values)
	result := Result{}
	if rel, ok := out.(*release.Release); ok && rel != nil {
		result.Manifest = rel.Manifest
		result.Hooks = hooksOf(rel.Hooks, helm.UpgradeHookEvents)
		if rel.Chart != nil {
			result.ChartValues = rel.Chart.Values
		}
	}
	return result, err
}

// hooksOf converts the SDK's hooks that fire on events.
func hooksOf(list []*release.Hook, events []string) []helm.Hook {
	out := make([]helm.Hook, 0, len(list))
	for _, h := range list {
		hook := helm.Hook{Name: h.Name, Kind: h.Kind, Path: h.Path, Manifest: h.Manifest, Weight: h.Weight,
			LastRun: helm.LastRun{Phase: string(h.LastRun.Phase)}}
		for _, event := range h.Events {
			hook.Events = append(hook.Events, string(event))
		}
		for _, policy := range h.DeletePolicies {
			hook.DeletePolicies = append(hook.DeletePolicies, string(policy))
		}
		out = append(out, hook)
	}
	return helm.HooksOn(out, events)
}

// parseKept reads the SDK's uninstall note: a header line, then one
// "[Kind] name" line per resource left behind.
func parseKept(info string) []string {
	var kept []string
	for _, line := range strings.Split(info, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "[") {
			continue
		}
		end := strings.Index(line, "]")
		if end < 0 {
			continue
		}
		kept = append(kept, line[1:end]+"/"+strings.TrimSpace(line[end+1:]))
	}
	return kept
}

// progressHandler is the slog.Handler the SDK logs to: each record becomes a
// progress line (message plus its release-relevant attributes).
type progressHandler struct {
	progress Progress
	attrs    []slog.Attr
}

func (h progressHandler) Enabled(context.Context, slog.Level) bool { return h.progress != nil }

func (h progressHandler) Handle(_ context.Context, rec slog.Record) error {
	var b strings.Builder
	b.WriteString(rec.Message)
	write := func(a slog.Attr) bool {
		switch a.Key {
		case "name", "namespace", "revision", "currentVersion", "targetVersion", "kind", "resource", "error":
			fmt.Fprintf(&b, " %s=%v", a.Key, a.Value.Any())
		}
		return true
	}
	for _, a := range h.attrs {
		write(a)
	}
	rec.Attrs(write)
	h.progress(b.String())
	return nil
}

func (h progressHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return progressHandler{progress: h.progress, attrs: append(append([]slog.Attr{}, h.attrs...), attrs...)}
}

func (h progressHandler) WithGroup(string) slog.Handler { return h }
