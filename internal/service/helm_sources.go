// Package service - helm_sources.go: the HelmService RPCs about chart
// sources — which sources this deployment reads, which charts have newer
// versions, and a chart's versions per source (core/helm/sources).
//
// A server reads only its administrator's list (SCOUT_HELM_SOURCES), parsed
// once at start, and the sources an extension adds at run time
// (AddHelmSources); with none, no outbound chart request is made at all. Desktop
// reads the user's Helm repositories at every call, so a `helm repo add` made
// meanwhile shows up. Chart traffic goes through the sources' guarded client
// only; credentials (a server's from Secrets, helm_credentials.go) never leave
// Scout. The Artifact Hub catalog has its own client and switch
// (helm_artifacthub.go).
package service

import (
	"context"
	"errors"
	"sort"
	"sync"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/config"
	"vortilis.com/vorpilot/internal/core/helm/sources"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// Bounds of one sources call (API contracts, not tuning).
const (
	maxChartsPerUpdate = 200 // charts one GetHelmChartUpdates may ask about
	maxVersionsShown   = 50  // versions per source GetHelmChartVersions returns
)

// helmSources is the sources state of a HelmService.
type helmSources struct {
	desktop     bool
	appFile     string           // Desktop's own list (appsources.go)
	server      []sources.Source // the administrator's list (server)
	fetcher     *sources.Fetcher
	concurrency int // chart/source lookups in flight per request
	// details bounds the chart details read at once (GetHelmChart), previews
	// the previews that fetch charts (PreviewHelmInstall, PreviewHelmChartUpgrade,
	// a full PreviewHelmValues), across all callers: each holds archives in
	// memory while it runs (slot, previewSlot).
	details  chan struct{}
	previews chan struct{}
	// hub is the Artifact Hub client (it makes no request until asked);
	// hubConfigured: the configuration switches it on (helm_artifacthub.go).
	hub           *sources.ArtifactHub
	hubConfigured bool

	mu        sync.RWMutex
	extra     func() []sources.Source // an extension's sources, added after the list
	hubSwitch func() bool             // an extension's Artifact Hub switch
}

// AddHelmSources makes the sources more return part of a server's list,
// after the administrator's (a name already listed keeps the listed source).
// more is called at every use, so the extension's changes apply at once;
// its sources carry their own credentials. Extensions call it at start-up.
func (s *HelmService) AddHelmSources(more func() []sources.Source) {
	if s.sources == nil || s.sources.desktop {
		return
	}
	s.sources.mu.Lock()
	s.sources.extra = more
	s.sources.mu.Unlock()
}

// WithHelmSources sets the chart sources: the user's Helm repositories and
// the app's own list on Desktop (embedded; own sources' passwords from the
// keychain), the administrator's list elsewhere. A list that does not parse
// is logged and treated as none: no outbound request.
func WithHelmSources(cfg config.HelmConfig, embedded bool, logger *logpkg.Logger) HelmServiceOption {
	return func(s *HelmService) {
		limits := HelmSourceLimits(cfg)
		cache := sources.NewIndexCache(cfg.IndexTTL, cfg.SourceErrorTTL, int64(cfg.IndexCacheMiB)<<20)
		if embedded {
			fetcher := newFetcher(sources.OpenGuard(), limits, cache).
				WithCredentials(sources.KeychainCredentials(sources.LoadPassword, cfg.CredentialsTTL))
			s.sources = &helmSources{desktop: true, appFile: cfg.AppSourcesFile, fetcher: fetcher, concurrency: cfg.SourceConcurrency,
				details: newPool(cfg.SourceConcurrency), previews: newPool(cfg.SourceConcurrency),
				hub: sources.NewArtifactHub(sources.OpenGuard(), limits)}
			return
		}
		list, err := sources.ParseServerSources(cfg.Sources)
		if err != nil && logger != nil {
			logger.TypedWithFields(logpkg.LogTypeConfig, map[string]any{"error": err.Error()}).
				Error("SCOUT_HELM_SOURCES does not parse: none of its chart sources is used")
			list = nil
		}
		h := &helmSources{server: list, concurrency: cfg.SourceConcurrency, details: newPool(cfg.SourceConcurrency),
			previews: newPool(cfg.SourceConcurrency), hub: sources.NewArtifactHub(sources.PublicGuard(), limits), hubConfigured: cfg.ArtifactHub}
		// The guard reads the list at every check: an extension's sources may
		// change at run time.
		h.fetcher = newFetcher(sources.DynamicGuard(func() []sources.Source {
			current, _ := h.list()
			return current
		}), limits, cache)
		if namesCredentials(list) {
			h.fetcher.WithCredentials(sources.SecretCredentials(inClusterSecrets(logger), cfg.CredentialsTTL))
		}
		s.sources = h
	}
}

// HelmSourceLimits are the chart client's bounds cfg sets — the ones a check
// of a source before it is saved (sources.Check) uses too.
func HelmSourceLimits(cfg config.HelmConfig) sources.Limits {
	return sources.Limits{
		Timeout:       cfg.SourceTimeout,
		MaxIndexBytes: int64(cfg.MaxIndexMiB) << 20,
		MaxChartBytes: int64(cfg.MaxChartMiB) << 20,
		MaxRedirects:  cfg.MaxRedirects,
	}
}

// newFetcher reads indexes through guard and archives through its
// ForArchives (an index may point archives at another public host).
func newFetcher(guard *sources.Guard, limits sources.Limits, cache *sources.IndexCache) *sources.Fetcher {
	return sources.NewFetcher(sources.NewHTTPClient(guard, limits), sources.NewHTTPClient(guard.ForArchives(), limits), limits, cache)
}

// slot waits for one of the chart details read at once (GetHelmChart),
// across all callers; release gives it back.
func (h *helmSources) slot(ctx context.Context) (release func(), err error) {
	if h == nil {
		return func() {}, nil
	}
	return takeSlot(ctx, h.details)
}

// previewSlot waits for one of the previews that fetch charts run at once,
// across all callers: each keeps archives and their render in memory while
// it talks to its cluster, which may be slow — a pool of their own, so slow
// clusters never hold up chart details. An operation run takes none: it may
// last minutes.
func (h *helmSources) previewSlot(ctx context.Context) (release func(), err error) {
	if h == nil {
		return func() {}, nil
	}
	return takeSlot(ctx, h.previews)
}

// newPool is a pool of size slots (at least one).
func newPool(size int) chan struct{} { return make(chan struct{}, max(size, 1)) }

func takeSlot(ctx context.Context, pool chan struct{}) (func(), error) {
	if pool == nil {
		return func() {}, nil
	}
	select {
	case pool <- struct{}{}:
		return func() { <-pool }, nil
	case <-ctx.Done():
		return nil, status.FromContextError(ctx.Err()).Err()
	}
}

// list is the sources in effect now: on Desktop the user's Helm repositories,
// then the app's own (one named like a Helm repository is left out: names
// address sources).
func (h *helmSources) list() ([]sources.Source, error) {
	if h == nil {
		return nil, nil
	}
	if !h.desktop {
		h.mu.RLock()
		more := h.extra
		h.mu.RUnlock()
		if more == nil {
			return h.server, nil
		}
		return appendUnnamed(h.server, more()), nil
	}
	list, err := sources.LoadHelmRepositories(sources.HelmRepositoriesPath())
	if err != nil {
		return nil, err
	}
	// Entries left out as not valid are the settings' to show; the valid ones
	// still count.
	own, err := sources.LoadAppSources(h.appFile)
	var skipped *sources.SkippedSourcesError
	if err != nil && !errors.As(err, &skipped) {
		return nil, err
	}
	return appendUnnamed(list, own), nil
}

// appendUnnamed is list followed by the sources of more whose names list
// does not have (names address sources); list is not changed.
func appendUnnamed(list, more []sources.Source) []sources.Source {
	taken := make(map[string]bool, len(list))
	for _, source := range list {
		taken[source.Name] = true
	}
	out := append(make([]sources.Source, 0, len(list)+len(more)), list...)
	for _, source := range more {
		if !taken[source.Name] {
			taken[source.Name] = true
			out = append(out, source)
		}
	}
	return out
}

// ListHelmSources implements pbv1.HelmServiceServer.
func (s *HelmService) ListHelmSources(_ context.Context, _ *pbv1.ListHelmSourcesRequest) (*pbv1.ListHelmSourcesResponse, error) {
	list, err := s.sources.list()
	if err != nil {
		return nil, status.Errorf(codes.FailedPrecondition, "chart sources: %v", err)
	}
	resp := &pbv1.ListHelmSourcesResponse{
		OutboundEnabled: s.sources != nil && (s.sources.desktop || len(list) > 0), ArtifactHub: s.sources.artifactHubOn(),
	}
	for _, source := range list {
		resp.Sources = append(resp.Sources, &pbv1.HelmSource{Name: source.Name, Kind: string(source.Kind), Url: source.Redacted(), Origin: source.Origin})
	}
	return resp, nil
}

// lookup is one chart's versions in one source.
type lookup struct {
	source   sources.Source
	versions []sources.Version
	err      error
}

// lookupAll fetches chart's versions from every source, bounded in parallel
// (the fetcher fetches each index or tag list once however many charts ask).
// Each chart's lookups come back in the sources' order, whatever finished
// first; a request that goes away stops starting lookups.
func (s *HelmService) lookupAll(ctx context.Context, list []sources.Source, charts []string) map[string][]lookup {
	out := make(map[string][]lookup, len(charts))
	for _, chart := range charts {
		out[chart] = make([]lookup, len(list))
	}
	concurrency := s.sources.concurrency
	if concurrency <= 0 {
		concurrency = 1
	}
	slots := make(chan struct{}, concurrency)
	var wg sync.WaitGroup
start:
	for _, chart := range charts {
		for i, source := range list {
			select {
			case slots <- struct{}{}:
			case <-ctx.Done():
				break start
			}
			wg.Add(1)
			go func(chart string, i int, source sources.Source) {
				defer wg.Done()
				defer func() { <-slots }()
				versions, err := s.sources.fetcher.Versions(ctx, source, chart)
				// Each goroutine writes its own slot: no lock needed.
				out[chart][i] = lookup{source: source, versions: versions, err: err}
			}(chart, i, source)
		}
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		for _, chart := range charts {
			for i := range out[chart] {
				if out[chart][i].source.Name == "" {
					out[chart][i] = lookup{source: list[i], err: err}
				}
			}
		}
	}
	return out
}

// GetHelmChartUpdates implements pbv1.HelmServiceServer.
func (s *HelmService) GetHelmChartUpdates(ctx context.Context, req *pbv1.GetHelmChartUpdatesRequest) (*pbv1.GetHelmChartUpdatesResponse, error) {
	if len(req.GetCharts()) > maxChartsPerUpdate {
		return nil, status.Errorf(codes.InvalidArgument, "at most %d charts per call", maxChartsPerUpdate)
	}
	list, err := s.sources.list()
	if err != nil {
		return nil, status.Errorf(codes.FailedPrecondition, "chart sources: %v", err)
	}
	resp := &pbv1.GetHelmChartUpdatesResponse{}
	if len(list) == 0 {
		for _, ref := range req.GetCharts() {
			resp.Updates = append(resp.Updates, &pbv1.HelmChartUpdate{Name: ref.GetName(), Version: ref.GetVersion()})
		}
		return resp, nil
	}
	found := s.lookupAll(ctx, list, chartNames(req.GetCharts()))
	// One line per source: its reason is the same for every chart asked.
	errs := map[string]string{}
	for _, ref := range req.GetCharts() {
		lookups := found[ref.GetName()]
		for _, l := range lookups {
			if _, seen := errs[l.source.Name]; l.err != nil && !seen {
				errs[l.source.Name] = s.describeSourceError(l.source, l.err)
			}
		}
		resp.Updates = append(resp.Updates, updateOf(ref, lookups))
	}
	for name, reason := range errs {
		resp.Errors = append(resp.Errors, name+": "+reason)
	}
	sort.Strings(resp.Errors)
	return resp, nil
}

// chartNames are the distinct chart names refs ask about.
func chartNames(refs []*pbv1.HelmChartRef) []string {
	seen := map[string]bool{}
	var names []string
	for _, ref := range refs {
		if name := ref.GetName(); name != "" && !seen[name] {
			seen[name] = true
			names = append(names, name)
		}
	}
	return names
}

// updateOf is ref's update among its lookups: the source with the newest
// newer version (the first in the list on a tie), ambiguous when more than
// one source holds the chart. A source that failed, holds nothing, or holds
// another project's chart of the same name does not count.
func updateOf(ref *pbv1.HelmChartRef, lookups []lookup) *pbv1.HelmChartUpdate {
	update := &pbv1.HelmChartUpdate{Name: ref.GetName(), Version: ref.GetVersion()}
	project := sources.Project{Home: ref.GetHome(), Sources: ref.GetSources()}
	holders := 0
	for _, l := range lookups {
		if l.err != nil || len(l.versions) == 0 || sources.MatchProject(project, l.versions, ref.GetVersion()) == sources.MatchForeign {
			continue
		}
		holders++
		newer := sources.Newer(l.versions, ref.GetVersion())
		if update.Source != "" && (len(newer) == 0 || !newerThan(newer[0].Version, update.Latest)) {
			continue
		}
		update.Source = l.source.Name
		update.NewerCount = int32(len(newer))
		update.Latest, update.LatestAppVersion = "", ""
		if len(newer) > 0 {
			update.Latest, update.LatestAppVersion = newer[0].Version, newer[0].AppVersion
		}
	}
	update.Ambiguous = holders > 1
	return update
}

// describeSourceError is the short reason a page shows for a source that
// could not be read; the whole error goes to the log at debug level, once per
// answer.
func (s *HelmService) describeSourceError(source sources.Source, err error) string {
	if s.logger != nil {
		s.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{"source": source.Name, "error": err.Error()}).
			Debug("chart source could not be read")
	}
	return sources.Describe(source, err)
}

// newerThan: a above b ("" is below everything).
func newerThan(a, b string) bool {
	if b == "" {
		return true
	}
	return len(sources.Newer([]sources.Version{{Version: a}}, b)) > 0
}

// GetHelmChartVersions implements pbv1.HelmServiceServer.
func (s *HelmService) GetHelmChartVersions(ctx context.Context, req *pbv1.GetHelmChartVersionsRequest) (*pbv1.GetHelmChartVersionsResponse, error) {
	if req.GetChart() == "" {
		return nil, status.Error(codes.InvalidArgument, "chart is required")
	}
	list, err := s.sources.list()
	if err != nil {
		return nil, status.Errorf(codes.FailedPrecondition, "chart sources: %v", err)
	}
	resp := &pbv1.GetHelmChartVersionsResponse{}
	for _, l := range s.lookupAll(ctx, list, []string{req.GetChart()})[req.GetChart()] {
		entry := &pbv1.HelmChartSourceVersions{Source: l.source.Name}
		if l.err != nil {
			entry.Error = s.describeSourceError(l.source, l.err)
			resp.Sources = append(resp.Sources, entry)
			continue
		}
		if len(l.versions) == 0 {
			continue
		}
		project := sources.Project{Home: req.GetHome(), Sources: req.GetSources()}
		entry.Foreign = sources.MatchProject(project, l.versions, req.GetCurrentVersion()) == sources.MatchForeign
		newer := map[string]bool{}
		for _, v := range sources.Newer(l.versions, req.GetCurrentVersion()) {
			newer[v.Version] = true
		}
		for i, v := range l.versions {
			if i == maxVersionsShown {
				break
			}
			entry.Versions = append(entry.Versions, &pbv1.HelmChartVersion{
				Version: v.Version, AppVersion: v.AppVersion, Changelog: v.Changelog, Newer: newer[v.Version],
			})
		}
		resp.Sources = append(resp.Sources, entry)
	}
	sort.Slice(resp.Sources, func(i, j int) bool { return resp.Sources[i].Source < resp.Sources[j].Source })
	return resp, nil
}
