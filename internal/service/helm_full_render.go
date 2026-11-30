// Package service - helm_full_render.go: a values upgrade rendered in full.
// Helm keeps no subchart in a release, so a full render fetches each enabled
// subchart from its repository — on a server only from the administrator's
// sources (the repository comes from a Secret anyone with write access could
// forge), on Desktop also from an address the user's Helm does not list — at
// the version Chart.lock pins, else the one the cluster runs, else the newest
// within the dependency's range, which the preview shows and the run takes
// only once the user confirmed it. Whether a full render is possible at all
// is known without the network (PlanHelmOperation's full_render_unavailable).
package service

import (
	"context"
	"errors"
	"fmt"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	chart "helm.sh/helm/v4/pkg/chart/v2"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/core/helm"
	"vortilis.com/vorpilot/internal/core/helm/sources"
)

// maxFullRenderSubcharts bounds the subcharts one full render fetches.
const maxFullRenderSubcharts = 32

// plannedSubchart is a subchart to fetch and the source it comes from.
type plannedSubchart struct {
	helm.SubchartFetch
	source sources.Source
}

// fullRenderPlan is what a full render of latest fetches, the disabled
// subcharts it cannot bring back, and why it is impossible ("" when it is
// not). No request leaves Scout.
func (s *HelmService) fullRenderPlan(latest *helm.Release) ([]plannedSubchart, []string, string) {
	list, err := s.sources.list()
	if err != nil {
		return nil, nil, fmt.Sprintf("chart sources: %v", err)
	}
	desktop := s.sources != nil && s.sources.desktop
	if !desktop && len(list) == 0 {
		return nil, nil, "no chart sources are configured, so subcharts cannot be fetched"
	}
	fetches, disabled, reason := helm.FullRenderPlan(latest.Chart, latest.Manifest)
	if reason != "" {
		return nil, nil, reason
	}
	if len(fetches) > maxFullRenderSubcharts {
		return nil, nil, fmt.Sprintf("the chart has %d subcharts, more than %d", len(fetches), maxFullRenderSubcharts)
	}
	planned := make([]plannedSubchart, 0, len(fetches))
	for _, fetch := range fetches {
		source, ok := sources.RepositorySource(list, fetch.Repository, desktop)
		if !ok {
			return nil, nil, fmt.Sprintf("subchart %s comes from %s, which is not a configured chart source", fetch.ValuesKey, fetch.Repository)
		}
		planned = append(planned, plannedSubchart{SubchartFetch: fetch, source: source})
	}
	return planned, disabled, ""
}

// fetchSubcharts downloads the planned subcharts in Chart.yaml order, each
// at the lock's version, else at the version the cluster runs when the range
// admits it. Only a subchart neither pins is chosen in its range: pins nil (a
// preview) takes the newest; a run passes the versions the user confirmed,
// and refuses such a subchart without one.
//
// The cluster's version comes first because the release keeps that
// version's defaults merged into the chart's own values (Helm stores the
// values after importing its subcharts'): another version would render with
// them taking precedence over its own. A source that no longer holds it (old
// versions get pruned from indexes) falls back to the range, confirmed.
func (s *HelmService) fetchSubcharts(ctx context.Context, planned []plannedSubchart, pins map[string]string) ([]*chart.Chart, []*pbv1.HelmSubchartVersion, error) {
	charts := make([]*chart.Chart, 0, len(planned))
	versions := make([]*pbv1.HelmSubchartVersion, 0, len(planned))
	for _, p := range planned {
		var loaded *chart.Chart
		var digest string
		version := p.Version
		chosen := !p.Locked // picked within the range, to be confirmed
		if chosen && p.Installed != "" && sources.InRange(p.Installed, p.Version) {
			var err error
			loaded, digest, err = s.fetchArchive(ctx, p.source, p.Name, p.Installed)
			switch {
			case err == nil:
				version, chosen = p.Installed, false
			case !errors.Is(err, sources.ErrVersionNotFound):
				return nil, nil, status.Errorf(codes.FailedPrecondition, "chart source: %v", err)
			}
		}
		if chosen {
			var err error
			if version, err = s.chooseInRange(ctx, p, pins); err != nil {
				return nil, nil, err
			}
		}
		if loaded == nil {
			var err error
			if loaded, digest, err = s.downloadFrom(ctx, p.source, p.Name, version); err != nil {
				return nil, nil, err
			}
		}
		charts = append(charts, loaded)
		entry := &pbv1.HelmSubchartVersion{
			ValuesKey: p.ValuesKey, Chart: p.Name, Version: version, InstalledVersion: p.Installed,
			FromRange: chosen, Source: p.source.Name, Digest: digest,
		}
		if chosen {
			entry.Range = p.Version
		}
		versions = append(versions, entry)
	}
	return charts, versions, nil
}

// chooseInRange is the version of p picked within its range: the newest for a
// preview (pins nil), the one the user confirmed for a run.
func (s *HelmService) chooseInRange(ctx context.Context, p plannedSubchart, pins map[string]string) (string, error) {
	if pins == nil {
		resolved, err := s.sources.fetcher.Resolve(ctx, p.source, p.Name, p.Version)
		if err != nil {
			return "", status.Errorf(codes.FailedPrecondition, "subchart %s: %v", p.ValuesKey, err)
		}
		return resolved, nil
	}
	pinned := pins[p.ValuesKey]
	if pinned == "" {
		return "", status.Errorf(codes.FailedPrecondition,
			"subchart %s has no locked version: confirm the one the preview resolved", p.ValuesKey)
	}
	if !sources.InRange(pinned, p.Version) {
		return "", status.Errorf(codes.InvalidArgument, "subchart %s: %s is not within %q", p.ValuesKey, pinned, p.Version)
	}
	return pinned, nil
}

// subchartsUnchanged refuses a run whose fetched subcharts are not the
// archives the preview showed (digests by values key; none given: not
// checked).
func subchartsUnchanged(versions []*pbv1.HelmSubchartVersion, want map[string]string) error {
	for _, v := range versions {
		if expected, ok := want[v.GetValuesKey()]; ok && expected != v.GetDigest() {
			return status.Errorf(codes.FailedPrecondition, "subchart %s changed since the preview: preview again", v.GetValuesKey())
		}
	}
	return nil
}

// fullRenderSubcharts plans and fetches latest's subcharts for a full render
// (pins as fetchSubcharts takes them).
func (s *HelmService) fullRenderSubcharts(ctx context.Context, latest *helm.Release, pins map[string]string) ([]*chart.Chart, []*pbv1.HelmSubchartVersion, []string, error) {
	planned, disabled, reason := s.fullRenderPlan(latest)
	if reason != "" {
		return nil, nil, nil, status.Errorf(codes.FailedPrecondition, "no full render: %s", reason)
	}
	charts, versions, err := s.fetchSubcharts(ctx, planned, pins)
	return charts, versions, disabled, err
}
