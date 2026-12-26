// Package service - helm_install.go: installing a chart from a chart source
// or from Artifact Hub (helm_artifacthub.go) as a new release. GetHelmChart
// shows one version of a chart (README, default values, schema, Kubernetes
// range, CRDs) from its archive, or from the catalog for Artifact Hub.
// PreviewHelmInstall checks the release name first (the core's own check,
// fail-closed), downloads the version, renders it with the user's overrides
// (a dry run against the cluster where it can be, ops.previewInstall),
// reviews the permissions and has the API server try each object; RunHelmOperation
// (helm_ops.go, kind INSTALL) checks the name again and installs only the
// archive the preview showed (its digest is required).
package service

import (
	"context"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	chart "helm.sh/helm/v4/pkg/chart/v2"
	chartutil "helm.sh/helm/v4/pkg/chart/v2/util"
	"k8s.io/client-go/rest"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/core/helm"
	"vortilis.com/vorpilot/internal/core/helm/ops"
	"vortilis.com/vorpilot/internal/core/yamltext"
	"vortilis.com/vorpilot/internal/k8sstatus"
	"vortilis.com/vorpilot/internal/kubernetes"
)

// installBlocked is why release name cannot be installed in namespace on
// clusterID with chartName: the name itself, a release of it on record, or a
// guard protecting the chart; "" when nothing stands in the way.
func (s *HelmService) installBlocked(ctx context.Context, reader *helm.Reader, clusterID, namespace, name, chartName string) (string, error) {
	if err := chartutil.ValidateReleaseName(name); err != nil {
		return "release name " + name + ": " + err.Error(), nil
	}
	problem, err := reader.InstallNameProblem(ctx, namespace, name)
	if err != nil || problem != "" {
		return problem, err
	}
	return s.refusal(ctx, clusterID, GuardedRelease{Namespace: namespace, Name: name, Chart: chartName,
		Operation: pbv1.HelmOperationKind_HELM_OPERATION_KIND_INSTALL}, false), nil
}

// PreviewHelmInstall implements pbv1.HelmServiceServer.
func (s *HelmService) PreviewHelmInstall(ctx context.Context, req *pbv1.PreviewHelmInstallRequest) (*pbv1.PreviewHelmInstallResponse, error) {
	clusterID, namespace, name := req.GetClusterId(), req.GetNamespace(), req.GetName()
	values, err := s.previewValues(req)
	if err != nil {
		return nil, err
	}
	release, err := s.sources.previewSlot(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	reader, err := s.reader(ctx, clusterID)
	if err != nil {
		return nil, err
	}
	resp := &pbv1.PreviewHelmInstallResponse{TimeoutSeconds: int32(s.ops.timeout.Seconds())}
	if resp.BlockedReason, err = s.installBlocked(ctx, reader, clusterID, namespace, name, req.GetChart()); err != nil {
		return nil, helmError(err, clusterID, "failed to check the release name")
	}
	if resp.BlockedReason != "" {
		return resp, nil
	}
	target, digest, err := s.installChart(ctx, req.GetSource(), req.GetArtifactHubRepository(), req.GetChart(), req.GetChartVersion())
	if err != nil {
		return nil, err
	}
	config, err := s.clusterManager.GetExecRestConfig(ctx, clusterID, kubernetes.ExecIntentUser)
	if err != nil {
		return nil, k8sstatus.Errorf(err, clusterID, "failed to get client config for cluster %s: %v", clusterID, err)
	}
	res, err := ops.Run(ctx, config, ops.Request{
		Kind: ops.Install, Namespace: namespace, Release: name, Chart: target, Values: values,
		CreateNamespace: req.GetCreateNamespace(), DryRun: true, Timeout: s.ops.timeout,
	}, nil)
	if err != nil {
		// Helm refuses a chart whose kubeVersion the cluster does not meet:
		// nothing else to show then.
		if strings.Contains(err.Error(), "chart requires kubeVersion") {
			resp.BlockedReason = "helm: " + err.Error()
			return resp, nil
		}
		return nil, previewError(err, clusterID)
	}
	resp.Manifest, resp.ChartDigest = res.Manifest, digest
	resp.Hooks = helm.HookMessages(res.Hooks, namespace)
	if err := s.checkRendered(ctx, reader, config, req, target, res, resp); err != nil {
		return nil, err
	}
	return resp, nil
}

// previewValues refuses a preview request that cannot run, before anything is
// read, and parses its values.
func (s *HelmService) previewValues(req *pbv1.PreviewHelmInstallRequest) (map[string]any, error) {
	if req.GetClusterId() == "" || req.GetNamespace() == "" || req.GetName() == "" || req.GetChart() == "" {
		return nil, status.Error(codes.InvalidArgument, "cluster_id, namespace, name and chart are required")
	}
	if err := s.originAllowed(req.GetSource(), req.GetArtifactHubRepository()); err != nil {
		return nil, err
	}
	return parseValues(req.GetValuesYaml())
}

// checkRendered fills resp with what the render needs that the caller lacks
// and what the API server says to each of its objects.
func (s *HelmService) checkRendered(ctx context.Context, reader *helm.Reader, config *rest.Config, req *pbv1.PreviewHelmInstallRequest,
	target *chart.Chart, res ops.Result, resp *pbv1.PreviewHelmInstallResponse) error {
	crds, err := ops.ChartCRDs(target)
	if err != nil {
		return status.Errorf(codes.FailedPrecondition, "chart %s: %v", req.GetChart(), err)
	}
	resp.Denied, resp.PermissionsUnknown = reader.ReviewInstall(ctx, helm.InstallPlan{
		Namespace: req.GetNamespace(), Manifest: res.Manifest, Hooks: res.Hooks, CRDs: crds, CreateNamespace: req.GetCreateNamespace(),
	})
	check, err := ops.CheckInstall(ctx, config, ops.InstallTarget{
		Namespace: req.GetNamespace(), Release: req.GetName(), Manifest: res.Manifest, Hooks: res.Hooks, CRDs: crds,
		CreateNamespace: req.GetCreateNamespace(),
	})
	if err != nil {
		return previewError(err, req.GetClusterId())
	}
	resp.ApplyErrors, resp.Notes, resp.NamespaceMissing = check.Refused, check.Notes, check.NamespaceMissing
	return nil
}

// prepareInstall completes an install's request with the chart, refusing it
// when the name is no longer free or the archive is not the one previewed.
func (s *HelmService) prepareInstall(ctx context.Context, req *pbv1.RunHelmOperationRequest, opReq *ops.Request, reader *helm.Reader) error {
	if req.GetChartDigest() == "" {
		return status.Error(codes.InvalidArgument, "an install needs the chart_digest its preview gave")
	}
	if err := s.originAllowed(req.GetSource(), req.GetArtifactHubRepository()); err != nil {
		return err
	}
	blocked, err := s.installBlocked(ctx, reader, req.GetClusterId(), opReq.Namespace, opReq.Release, req.GetChart())
	if err != nil {
		return helmError(err, req.GetClusterId(), "failed to check the release name")
	}
	if blocked != "" {
		return status.Error(codes.FailedPrecondition, blocked)
	}
	target, digest, err := s.installChart(ctx, req.GetSource(), req.GetArtifactHubRepository(), req.GetChart(), req.GetChartVersion())
	if err != nil {
		return err
	}
	if digest != req.GetChartDigest() {
		return status.Error(codes.FailedPrecondition, "the chart archive changed since the preview: preview again")
	}
	opReq.Chart = target
	return nil
}

// GetHelmChart implements pbv1.HelmServiceServer.
func (s *HelmService) GetHelmChart(ctx context.Context, req *pbv1.GetHelmChartRequest) (*pbv1.GetHelmChartResponse, error) {
	if req.GetChart() == "" {
		return nil, status.Error(codes.InvalidArgument, "chart is required")
	}
	if err := s.originAllowed(req.GetSource(), req.GetArtifactHubRepository()); err != nil {
		return nil, err
	}
	if s.sources == nil {
		return nil, status.Error(codes.FailedPrecondition, "no chart sources")
	}
	release, err := s.sources.slot(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	if repository := req.GetArtifactHubRepository(); repository != "" {
		return s.artifactHubChart(ctx, repository, req.GetChart(), req.GetVersion())
	}
	target, digest, err := s.downloadChart(ctx, req.GetSource(), req.GetChart(), req.GetVersion())
	if err != nil {
		return nil, err
	}
	return chartDetails(target, digest)
}

// chartDetails is what GetHelmChart shows of an archive.
func chartDetails(c *chart.Chart, digest string) (*pbv1.GetHelmChartResponse, error) {
	m := c.Metadata
	resp := &pbv1.GetHelmChartResponse{
		Name: m.Name, Version: m.Version, AppVersion: m.AppVersion, Description: m.Description,
		KubeVersion: m.KubeVersion, Deprecated: m.Deprecated, Digest: digest, Home: m.Home, Sources: m.Sources,
		ValuesSchemaJson: string(c.Schema),
	}
	for _, file := range c.Files {
		if strings.EqualFold(file.Name, "README.md") {
			resp.Readme = string(file.Data)
		}
	}
	// The defaults as the author wrote them (comments included), else as read.
	for _, file := range c.Raw {
		if file.Name == "values.yaml" {
			resp.ValuesYaml = string(file.Data)
		}
	}
	if resp.ValuesYaml == "" && len(c.Values) > 0 {
		out, err := yamltext.Marshal(c.Values)
		if err != nil {
			return nil, status.Errorf(codes.Internal, "chart defaults: %v", err)
		}
		resp.ValuesYaml = string(out)
	}
	crds, err := ops.ChartCRDs(c)
	if err != nil {
		return nil, status.Errorf(codes.FailedPrecondition, "chart %s: %v", m.Name, err)
	}
	for _, crd := range crds {
		resp.Crds = append(resp.Crds, crd.Name)
	}
	return resp, nil
}
