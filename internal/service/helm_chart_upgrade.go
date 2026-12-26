// Package service - helm_chart_upgrade.go: upgrading a release to another
// version of its chart. PreviewHelmChartUpgrade downloads the version from the
// named chart source, renders it with the user's values (dry run), reviews the
// permissions and dry-run applies each object, its upgrade hooks' included,
// and compares the chart's defaults; RunHelmOperation (helm_ops.go) downloads
// it again and runs the upgrade only if the release and the archive are still
// the ones previewed (revision and digest). The preview also says what the
// upgrade deletes and which defaults the new version changes for values the
// user does not set, both from the revision Helm upgrades from. The chart is the release's own: a
// source answering with another chart or version is refused. Archives live in
// memory for one call.
package service

import (
	"context"
	"fmt"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	chart "helm.sh/helm/v4/pkg/chart/v2"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/core/helm"
	"vortilis.com/vorpilot/internal/core/helm/ops"
	"vortilis.com/vorpilot/internal/core/helm/sources"
	"vortilis.com/vorpilot/internal/core/yamltext"
	"vortilis.com/vorpilot/internal/k8sstatus"
	"vortilis.com/vorpilot/internal/kubernetes"
)

// downloadChart fetches version of chartName from the source named
// sourceName in the sources in effect (on Desktop also an OCI repository
// address given instead, addressSource), with its archive's digest.
func (s *HelmService) downloadChart(ctx context.Context, sourceName, chartName, version string) (*chart.Chart, string, error) {
	if sourceName == "" || version == "" {
		return nil, "", status.Error(codes.InvalidArgument, "source and chart_version are required")
	}
	if source, ok := s.sources.addressSource(sourceName); ok {
		return s.downloadFrom(ctx, source, chartName, version)
	}
	list, err := s.sources.list()
	if err != nil {
		return nil, "", status.Errorf(codes.FailedPrecondition, "chart sources: %v", err)
	}
	for _, source := range list {
		if source.Name == sourceName {
			return s.downloadFrom(ctx, source, chartName, version)
		}
	}
	return nil, "", status.Errorf(codes.NotFound, "no chart source named %q", sourceName)
}

// downloadFrom is fetchArchive with its error as a gRPC status.
func (s *HelmService) downloadFrom(ctx context.Context, source sources.Source, chartName, version string) (*chart.Chart, string, error) {
	loaded, digest, err := s.fetchArchive(ctx, source, chartName, version)
	if err != nil {
		return nil, "", status.Errorf(codes.FailedPrecondition, "chart source: %v", err)
	}
	return loaded, digest, nil
}

// fetchArchive fetches version of chartName from source, refusing an answer
// that is another chart or version; errors stay as the fetcher's
// (sources.ErrVersionNotFound among them).
func (s *HelmService) fetchArchive(ctx context.Context, source sources.Source, chartName, version string) (*chart.Chart, string, error) {
	loaded, digest, err := s.sources.fetcher.Download(ctx, source, chartName, version)
	if err != nil {
		return nil, "", err
	}
	if loaded.Metadata == nil || loaded.Metadata.Name != chartName || loaded.Metadata.Version != version {
		return nil, "", fmt.Errorf("source %q answered another chart for %s %s", source.Name, chartName, version)
	}
	return loaded, digest, nil
}

// unchangedSincePreview refuses a run whose release or archive is not what
// the preview showed: a release upgraded meanwhile, an archive published
// again under the same version (an OCI tag moved, an index rewritten).
func unchangedSincePreview(latest *helm.Release, expectedRevision int32, what, wantDigest, gotDigest string) error {
	if expectedRevision > 0 && int32(latest.Version) != expectedRevision {
		return status.Errorf(codes.FailedPrecondition,
			"the release changed since the preview (revision %d now, %d previewed): preview again", latest.Version, expectedRevision)
	}
	if wantDigest != "" && wantDigest != gotDigest {
		return status.Errorf(codes.FailedPrecondition, "%s changed since the preview: preview again", what)
	}
	return nil
}

// valuesYAML is values as YAML with sorted keys ("" for none).
func valuesYAML(values map[string]any) (string, error) {
	if len(values) == 0 {
		return "", nil
	}
	out, err := yamltext.Marshal(values)
	return string(out), err
}

// compareDefaults fills resp's comparison of the chart's defaults: the
// user's values the new version no longer declares, the defaults it changes
// for the others, and both versions as YAML.
func compareDefaults(resp *pbv1.PreviewHelmChartUpgradeResponse, values, oldDefaults, newDefaults map[string]any) error {
	resp.DroppedValues = helm.DroppedValuePaths(values, oldDefaults, newDefaults)
	changed, more := helm.ChangedDefaults(values, oldDefaults, newDefaults)
	for _, c := range changed {
		resp.ChangedDefaults = append(resp.ChangedDefaults, &pbv1.HelmChangedDefault{Path: c.Path, From: c.From, To: c.To})
	}
	resp.MoreChangedDefaults = int32(more)
	var err error
	if resp.DefaultValuesFromYaml, err = valuesYAML(oldDefaults); err != nil {
		return status.Errorf(codes.Internal, "chart defaults: %v", err)
	}
	if resp.DefaultValuesToYaml, err = valuesYAML(newDefaults); err != nil {
		return status.Errorf(codes.Internal, "chart defaults: %v", err)
	}
	return nil
}

// PreviewHelmChartUpgrade implements pbv1.HelmServiceServer.
func (s *HelmService) PreviewHelmChartUpgrade(ctx context.Context, req *pbv1.PreviewHelmChartUpgradeRequest) (*pbv1.PreviewHelmChartUpgradeResponse, error) {
	values, err := parseValues(req.GetValuesYaml())
	if err != nil {
		return nil, err
	}
	release, err := s.sources.previewSlot(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	reader, err := s.reader(ctx, req.GetClusterId())
	if err != nil {
		return nil, err
	}
	clusterID, namespace, name := req.GetClusterId(), req.GetNamespace(), req.GetName()
	latest, err := reader.Latest(ctx, namespace, name)
	if err != nil {
		return nil, helmError(err, clusterID, "failed to check helm release")
	}
	if err := upgradeRefusal(ctx, reader, namespace, name); err != nil {
		return nil, err
	}
	target, digest, err := s.downloadChart(ctx, req.GetSource(), latest.Chart.Metadata.Name, req.GetChartVersion())
	if err != nil {
		return nil, err
	}
	config, err := s.clusterManager.GetExecRestConfig(ctx, clusterID, kubernetes.ExecIntentUser)
	if err != nil {
		return nil, k8sstatus.Errorf(err, clusterID, "failed to get client config for cluster %s: %v", clusterID, err)
	}
	res, err := ops.Run(ctx, config, ops.Request{
		Kind: ops.UpgradeChart, Namespace: namespace, Release: name,
		Values: values, Chart: target, DryRun: true, Timeout: s.ops.timeout,
	}, nil)
	if err != nil {
		return nil, previewError(err, clusterID)
	}
	// Both sides as the release stores them: the chart's values with its
	// enabled subcharts' defaults merged in. The old side is the revision Helm
	// upgrades from (a failed latest revision is not what the cluster runs).
	newDefaults := res.ChartValues
	if newDefaults == nil {
		newDefaults = target.Values
	}
	base, current, err := reader.UpgradeBaseOrLatest(ctx, namespace, name)
	if err != nil {
		return nil, helmError(err, clusterID, "failed to check helm release")
	}
	resp := &pbv1.PreviewHelmChartUpgradeResponse{
		Manifest:    res.Manifest,
		AppVersion:  target.Metadata.AppVersion,
		Hooks:       helm.HookMessages(res.Hooks, namespace),
		ChartDigest: digest,
		Revision:    int32(latest.Version),
	}
	if err := compareDefaults(resp, values, current.Chart.Values, newDefaults); err != nil {
		return nil, err
	}
	resp.RemovedObjects = reader.UpgradeRemovals(ctx, namespace, base, res.Manifest)
	resp.Denied, resp.PermissionsUnknown = reader.ReviewManifest(ctx, namespace, current, res.Manifest, res.Hooks)
	if resp.ApplyErrors, err = ops.DryRunApply(ctx, config, namespace, base.Manifest(), res.Manifest, res.Hooks, latest.ServerSideApply()); err != nil {
		return nil, previewError(err, clusterID)
	}
	return resp, nil
}
