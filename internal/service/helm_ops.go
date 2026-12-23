// Package service - helm_ops.go: the HelmService RPCs that change a release —
// PlanHelmOperation (checks before the user confirms), PreviewHelmValues (the
// manifest new values would give, dry-run) and RunHelmOperation (rollback,
// redeploy, uninstall, values or chart upgrade, install through
// core/helm/ops, streamed; the chart upgrade's own part is
// helm_chart_upgrade.go, a full render's helm_full_render.go, an install's
// helm_install.go). Without a full render, values aimed at a
// subchart are refused here, not only in the UI.
//
// An operation runs with the caller's credentials (impersonated on a server)
// in a goroutine of its own, bounded by its timeout and detached from the
// request: a closed tab or a dropped stream leaves it running to the end, and
// the result shows in the release's history. One operation per release per
// replica; another replica's concurrent upgrade or install is refused by Helm
// itself (the release is pending), and the rollback, uninstall or mapping Helm
// would let through by the age of the pending record (helm_running.go). Each
// operation is logged — who, where, what, the
// revision, the outcome — never its values.
package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	chart "helm.sh/helm/v4/pkg/chart/v2"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/yaml"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/core/helm"
	"vortilis.com/vorpilot/internal/core/helm/ops"
	"vortilis.com/vorpilot/internal/identity"
	"vortilis.com/vorpilot/internal/k8sstatus"
	"vortilis.com/vorpilot/internal/kubernetes"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// GuardedRelease is what a guard learns of the release an operation targets,
// and of the operation.
type GuardedRelease struct {
	Namespace string
	Name      string
	Chart     string // the chart's name in the latest revision
	Operation pbv1.HelmOperationKind
}

// ReleaseGuard refuses operations on releases an extension protects (it
// returns the reason, "" to allow). Guards run after the core's own check.
type ReleaseGuard func(ctx context.Context, clusterID string, release GuardedRelease) string

// selfReleaseReason is shown when the release is the one this server runs from.
const selfReleaseReason = "VorPilot runs from this release: changing it here would take this server down mid-operation."

// operationProgressBuffer bounds the progress lines waiting for a slow stream;
// beyond it lines are dropped (the result is never dropped).
const operationProgressBuffer = 64

// helmOps is the operations state of a HelmService.
type helmOps struct {
	self    helm.Self
	timeout time.Duration

	mu      sync.Mutex
	guards  []ReleaseGuard
	running map[string]struct{}
	// ended: per release, the in-flight revision this replica's operation left
	// behind when it ended (helm_running.go). One entry per such release,
	// replaced by its next operation.
	ended map[string]int
}

// AddReleaseGuard registers a guard (extensions, at start-up).
func (s *HelmService) AddReleaseGuard(guard ReleaseGuard) {
	s.ops.mu.Lock()
	defer s.ops.mu.Unlock()
	s.ops.guards = append(s.ops.guards, guard)
}

// blockedReason is why operation kind on latest (the release's latest
// record) is refused outright, "" when it is not.
func (s *HelmService) blockedReason(ctx context.Context, reader *helm.Reader, clusterID, namespace, name string, latest *helm.Release,
	kind pbv1.HelmOperationKind) string {
	hostsSelf := reader.HostsSelf(ctx, s.ops.self, namespace, latest)
	return s.refusal(ctx, clusterID, GuardedRelease{Namespace: namespace, Name: name, Chart: latest.Chart.Metadata.Name, Operation: kind}, hostsSelf)
}

// firstReason is the first non-empty reason: this server's and the
// extensions' guards come before what the release's records say.
func firstReason(reasons ...string) string {
	for _, reason := range reasons {
		if reason != "" {
			return reason
		}
	}
	return ""
}

// refusal decides from what blockedReason learned: this server's own
// release first, then the extensions' guards.
func (s *HelmService) refusal(ctx context.Context, clusterID string, release GuardedRelease, hostsSelf bool) string {
	if hostsSelf {
		return selfReleaseReason
	}
	s.ops.mu.Lock()
	guards := append([]ReleaseGuard(nil), s.ops.guards...)
	s.ops.mu.Unlock()
	for _, guard := range guards {
		if reason := guard(ctx, clusterID, release); reason != "" {
			return reason
		}
	}
	return ""
}

// PlanHelmOperation implements pbv1.HelmServiceServer.
func (s *HelmService) PlanHelmOperation(ctx context.Context, req *pbv1.PlanHelmOperationRequest) (*pbv1.PlanHelmOperationResponse, error) {
	reader, err := s.reader(ctx, req.GetClusterId())
	if err != nil {
		return nil, err
	}
	var resp *pbv1.PlanHelmOperationResponse
	if req.GetKind() == pbv1.HelmOperationKind_HELM_OPERATION_KIND_MAP_APIS {
		resp, err = s.planMapAPIs(ctx, reader, req.GetNamespace(), req.GetName())
	} else {
		resp, err = reader.Plan(ctx, req.GetNamespace(), req.GetName(), req.GetKind(), int(req.GetRevision()))
	}
	if err != nil {
		return nil, helmError(err, req.GetClusterId(), "failed to plan helm operation")
	}
	latest, err := reader.Latest(ctx, req.GetNamespace(), req.GetName())
	if err != nil {
		return nil, helmError(err, req.GetClusterId(), "failed to plan helm operation")
	}
	resp.BlockedReason = firstReason(
		s.blockedReason(ctx, reader, req.GetClusterId(), req.GetNamespace(), req.GetName(), latest, req.GetKind()), resp.BlockedReason,
		s.runningRefusal(operationKey(req.GetClusterId(), req.GetNamespace(), req.GetName()), latest, req.GetKind(), time.Now()),
		s.apisRefusal(ctx, reader, req.GetKind(), req.GetNamespace(), req.GetName(), int(req.GetRevision())))
	resp.TimeoutSeconds = int32(s.ops.timeout / time.Second)
	if req.GetKind() == pbv1.HelmOperationKind_HELM_OPERATION_KIND_UPGRADE_VALUES && len(helm.Subcharts(latest.Chart)) > 0 {
		_, _, resp.FullRenderUnavailable = s.fullRenderPlan(latest)
	}
	return resp, nil
}

// parseValues reads user values YAML ("" is no values).
func parseValues(text string) (map[string]any, error) {
	values := map[string]any{}
	if err := yaml.Unmarshal([]byte(text), &values); err != nil {
		return nil, status.Errorf(codes.InvalidArgument, "values are not valid YAML: %v", err)
	}
	if values == nil {
		values = map[string]any{}
	}
	return values, nil
}

// checkValues refuses values aimed at a subchart of latest (the upgrade
// renders only the parent).
func checkValues(latest *helm.Release, values map[string]any) error {
	if changed := helm.SubchartValuesChanges(latest.Chart, latest.Config, values); len(changed) > 0 {
		return status.Errorf(codes.InvalidArgument,
			"subchart values cannot change here (only the parent chart is rendered): %s", strings.Join(changed, ", "))
	}
	return nil
}

// operationRequest validates req into an ops request.
func operationRequest(req *pbv1.RunHelmOperationRequest, timeout time.Duration) (ops.Request, error) {
	out := ops.Request{
		Namespace: req.GetNamespace(), Release: req.GetName(), Revision: int(req.GetRevision()),
		KeepHistory: req.GetKeepHistory(), Timeout: timeout,
	}
	if err := kindRequest(req, &out); err != nil {
		return out, err
	}
	if req.GetClusterId() == "" {
		return out, status.Error(codes.InvalidArgument, "cluster_id is required")
	}
	if err := out.Validate(); err != nil {
		return out, status.Error(codes.InvalidArgument, err.Error())
	}
	return out, nil
}

// kindRequest fills out's kind and what that kind takes from req, refusing
// what it lacks — and an install's fields on any other kind (they would only
// mislead the audit log about where a chart came from).
func kindRequest(req *pbv1.RunHelmOperationRequest, out *ops.Request) error {
	out.Kind = operationKinds[req.GetKind()] // an unknown kind fails Validate
	switch out.Kind {
	case ops.UpgradeChart:
		if req.GetSource() == "" || req.GetChartVersion() == "" {
			return status.Error(codes.InvalidArgument, "a chart upgrade needs source and chart_version")
		}
	case ops.Install:
		out.CreateNamespace = req.GetCreateNamespace()
		if req.GetChart() == "" || req.GetChartVersion() == "" {
			return status.Error(codes.InvalidArgument, "an install needs chart and chart_version")
		}
		if err := oneOrigin(req.GetSource(), req.GetArtifactHubRepository()); err != nil {
			return err
		}
	case ops.MapAPIs:
		mapAPIsRequest(req, out)
	}
	if out.Kind != ops.Install && (req.GetArtifactHubRepository() != "" || req.GetChart() != "" || req.GetCreateNamespace()) {
		return status.Error(codes.InvalidArgument, "artifact_hub_repository, chart and create_namespace are for an install only")
	}
	if !takesValues(out.Kind) {
		return nil
	}
	values, err := parseValues(req.GetValuesYaml())
	out.Values = values
	return err
}

// takesValues: kind renders the chart with values (a rollback, an uninstall
// and a mapping render nothing).
func takesValues(kind ops.Kind) bool {
	return kind != ops.Rollback && kind != ops.Uninstall && kind != ops.MapAPIs
}

// operationKinds maps the API's kinds to the core's.
var operationKinds = map[pbv1.HelmOperationKind]ops.Kind{
	pbv1.HelmOperationKind_HELM_OPERATION_KIND_ROLLBACK:       ops.Rollback,
	pbv1.HelmOperationKind_HELM_OPERATION_KIND_UNINSTALL:      ops.Uninstall,
	pbv1.HelmOperationKind_HELM_OPERATION_KIND_UPGRADE_VALUES: ops.UpgradeValues,
	pbv1.HelmOperationKind_HELM_OPERATION_KIND_UPGRADE_CHART:  ops.UpgradeChart,
	pbv1.HelmOperationKind_HELM_OPERATION_KIND_INSTALL:        ops.Install,
	pbv1.HelmOperationKind_HELM_OPERATION_KIND_MAP_APIS:       ops.MapAPIs,
}

// prepareUpgrade completes an upgrade's request with what it renders — the
// fetched subcharts of a full render, the chart of a chart upgrade — and
// refuses it when the release or an archive is no longer what the preview
// showed. A rollback or an uninstall is refused when the release changed
// since its plan: what it deletes was listed for the revision the plan saw.
func (s *HelmService) prepareUpgrade(ctx context.Context, req *pbv1.RunHelmOperationRequest, opReq *ops.Request, latest *helm.Release) error {
	switch opReq.Kind {
	case ops.Rollback, ops.Uninstall:
		return unchangedSincePreview(latest, req.GetExpectedRevision(), "", "", "")
	case ops.UpgradeValues:
		if err := unchangedSincePreview(latest, req.GetExpectedRevision(), "", "", ""); err != nil {
			return err
		}
		if !req.GetFullRender() {
			return checkValues(latest, opReq.Values)
		}
		pins := req.GetSubchartVersions()
		if pins == nil {
			pins = map[string]string{}
		}
		subcharts, versions, _, err := s.fullRenderSubcharts(ctx, latest, pins)
		if err != nil {
			return err
		}
		if err := subchartsUnchanged(versions, req.GetSubchartDigests()); err != nil {
			return err
		}
		opReq.Subcharts = subcharts
	case ops.UpgradeChart:
		target, digest, err := s.downloadChart(ctx, req.GetSource(), latest.Chart.Metadata.Name, req.GetChartVersion())
		if err != nil {
			return err
		}
		if err := unchangedSincePreview(latest, req.GetExpectedRevision(), "the chart archive", req.GetChartDigest(), digest); err != nil {
			return err
		}
		opReq.Chart = target
	}
	return nil
}

// prepareOperation refuses what must not run and completes the request: an
// install has no release yet (helm_install.go); every other kind starts from
// the release's latest record.
func (s *HelmService) prepareOperation(ctx context.Context, req *pbv1.RunHelmOperationRequest, opReq *ops.Request, reader *helm.Reader) error {
	if opReq.Kind == ops.Install {
		return s.prepareInstall(ctx, req, opReq, reader)
	}
	clusterID := req.GetClusterId()
	latest, err := reader.Latest(ctx, opReq.Namespace, opReq.Release)
	if err != nil {
		return helmError(err, clusterID, "failed to check helm release")
	}
	reason := firstReason(s.blockedReason(ctx, reader, clusterID, opReq.Namespace, opReq.Release, latest, req.GetKind()),
		s.runningRefusal(operationKey(clusterID, opReq.Namespace, opReq.Release), latest, req.GetKind(), time.Now()),
		s.apisRefusal(ctx, reader, req.GetKind(), opReq.Namespace, opReq.Release, opReq.Revision))
	if reason != "" {
		return status.Error(codes.FailedPrecondition, reason)
	}
	if opReq.Kind == ops.MapAPIs {
		if err := mappingUnchanged(ctx, reader, opReq.Namespace, opReq.Release, latest, req); err != nil {
			return helmError(err, clusterID, "failed to check helm release")
		}
		return nil
	}
	return s.prepareUpgrade(ctx, req, opReq, latest)
}

// RunHelmOperation implements pbv1.HelmServiceServer.
func (s *HelmService) RunHelmOperation(req *pbv1.RunHelmOperationRequest, stream pbv1.HelmService_RunHelmOperationServer) error {
	ctx := stream.Context()
	opReq, err := operationRequest(req, s.ops.timeout)
	if err != nil {
		return err
	}
	clusterID := req.GetClusterId()
	reader, err := s.reader(ctx, clusterID)
	if err != nil {
		return err
	}
	if err := s.prepareOperation(ctx, req, &opReq, reader); err != nil {
		return err
	}
	// The operation's own config: a user-started write may ask an exec plugin
	// to sign in, and its clients outlive this call.
	config, err := s.clusterManager.GetExecRestConfigLongLived(ctx, clusterID, kubernetes.ExecIntentUser)
	if err != nil {
		return k8sstatus.Errorf(err, clusterID, "failed to get client config for cluster %s: %v", clusterID, err)
	}

	key := operationKey(clusterID, opReq.Namespace, opReq.Release)
	s.ops.mu.Lock()
	if _, busy := s.ops.running[key]; busy {
		s.ops.mu.Unlock()
		return status.Error(codes.FailedPrecondition, "another operation on this release is still running")
	}
	s.ops.running[key] = struct{}{}
	s.ops.mu.Unlock()

	user := identity.UserFromContext(ctx)
	progress := make(chan string, operationProgressBuffer)
	done := make(chan *pbv1.HelmOperationResult, 1)
	// Detached: values of ctx (identity) stay, its cancellation does not.
	opCtx := context.WithoutCancel(ctx)
	go func() {
		defer func() {
			s.ops.mu.Lock()
			delete(s.ops.running, key)
			s.ops.mu.Unlock()
		}()
		started := time.Now()
		res, runErr := ops.Run(opCtx, config, opReq, func(line string) {
			select {
			case progress <- line:
			default: // a slow or gone client loses lines, never the operation
			}
		})
		// Before the lock goes (deferred above): a failed rollback or uninstall
		// leaves its record in flight, and this replica must not call it running.
		s.rememberEnded(opCtx, reader, key, opReq.Namespace, opReq.Release)
		result := &pbv1.HelmOperationResult{Success: runErr == nil, Kept: res.Kept}
		if runErr != nil {
			result.Error = runErr.Error()
		}
		origin := req.GetSource()
		if opReq.Kind == ops.Install {
			origin = chartOrigin(req.GetSource(), req.GetArtifactHubRepository())
		}
		s.logOperation(user, clusterID, origin, opReq, res, result, time.Since(started))
		done <- result
	}()

	return pumpOperation(ctx, stream.Send, progress, done)
}

// pumpOperation forwards an operation's progress to its stream and then its
// result, the progress already queued first. A stream that fails or ends
// stops the forwarding only: the operation goes on.
func pumpOperation(ctx context.Context, send func(*pbv1.HelmOperationUpdate) error, progress <-chan string, done <-chan *pbv1.HelmOperationResult) error {
	for {
		select {
		case line := <-progress:
			if send(&pbv1.HelmOperationUpdate{Update: &pbv1.HelmOperationUpdate_Progress{Progress: line}}) != nil {
				return nil // the client left; the operation goes on
			}
		case result := <-done:
			for drained := false; !drained; {
				select {
				case line := <-progress:
					_ = send(&pbv1.HelmOperationUpdate{Update: &pbv1.HelmOperationUpdate_Progress{Progress: line}})
				default:
					drained = true
				}
			}
			return send(&pbv1.HelmOperationUpdate{Update: &pbv1.HelmOperationUpdate_Result{Result: result}})
		case <-ctx.Done():
			return nil // the operation goes on without its watcher
		}
	}
}

// PreviewHelmValues implements pbv1.HelmServiceServer.
func (s *HelmService) PreviewHelmValues(ctx context.Context, req *pbv1.PreviewHelmValuesRequest) (*pbv1.PreviewHelmValuesResponse, error) {
	values, err := parseValues(req.GetValuesYaml())
	if err != nil {
		return nil, err
	}
	reader, err := s.reader(ctx, req.GetClusterId())
	if err != nil {
		return nil, err
	}
	clusterID, namespace, name := req.GetClusterId(), req.GetNamespace(), req.GetName()
	latest, err := reader.Latest(ctx, namespace, name)
	if err != nil {
		return nil, helmError(err, clusterID, "failed to check helm values")
	}
	if err := upgradeRefusal(ctx, reader, namespace, name); err != nil {
		return nil, err
	}
	resp := &pbv1.PreviewHelmValuesResponse{Revision: int32(latest.Version)}
	var subcharts []*chart.Chart
	if req.GetFullRender() {
		// A full render fetches the subcharts: bounded like the other
		// previews that fetch charts.
		release, err := s.sources.previewSlot(ctx)
		if err != nil {
			return nil, err
		}
		defer release()
		if subcharts, resp.SubchartVersions, resp.DisabledSubcharts, err = s.fullRenderSubcharts(ctx, latest, nil); err != nil {
			return nil, err
		}
	} else {
		if err := checkValues(latest, values); err != nil {
			return nil, err
		}
		resp.ParentOnly = len(helm.Subcharts(latest.Chart)) > 0
		resp.GlobalChanges = helm.GlobalChanges(latest.Config, values)
	}
	config, err := s.clusterManager.GetExecRestConfig(ctx, clusterID, kubernetes.ExecIntentUser)
	if err != nil {
		return nil, k8sstatus.Errorf(err, clusterID, "failed to get client config for cluster %s: %v", clusterID, err)
	}
	res, err := ops.Run(ctx, config, ops.Request{
		Kind: ops.UpgradeValues, Namespace: namespace, Release: name,
		Values: values, Subcharts: subcharts, DryRun: true, Timeout: s.ops.timeout,
	}, nil)
	if err != nil {
		return nil, previewError(err, clusterID)
	}
	resp.Manifest = res.Manifest
	resp.Hooks = helm.HookMessages(res.Hooks, namespace)
	base, current, err := reader.UpgradeBaseOrLatest(ctx, namespace, name)
	if err != nil {
		return nil, helmError(err, clusterID, "failed to check helm release")
	}
	resp.RemovedObjects = reader.UpgradeRemovals(ctx, namespace, base, res.Manifest)
	// Helm's render touches the cluster only to look up: the permission review
	// and the per-object dry run are what tell whether applying would work.
	resp.Denied, resp.PermissionsUnknown = reader.ReviewManifest(ctx, namespace, current, res.Manifest, res.Hooks)
	if resp.ApplyErrors, err = ops.DryRunApply(ctx, config, namespace, base.Manifest(), res.Manifest, res.Hooks, latest.ServerSideApply()); err != nil {
		return nil, previewError(err, clusterID)
	}
	return resp, nil
}

// previewError maps a failed preview: an API answer keeps its code (a
// refused lookup, an unreachable cluster); anything else is Helm's own word
// on the values (a template that fails, a schema).
func previewError(err error, clusterID string) error {
	var apiStatus apierrors.APIStatus
	if errors.As(err, &apiStatus) {
		return k8sstatus.Errorf(err, clusterID, "helm: %v", err)
	}
	return status.Errorf(codes.FailedPrecondition, "helm: %v", err)
}

// errorClass names a failure for the audit log without its text: Helm's
// errors can quote values (schema patterns, a chart's fail message, an
// invalid field).
func errorClass(message string) string {
	lower := strings.ToLower(message)
	for _, class := range []string{"forbidden", "timed out", "context deadline exceeded", "conflict", "not found", "invalid", "another operation"} {
		if strings.Contains(lower, class) {
			return class
		}
	}
	return "helm error"
}

// logOperation records an operation for the audit trail: no values, ever.
// source is where a chart upgrade's or an install's chart came from (a
// source's name, "artifacthub:<repository>"; "" otherwise); res is what the
// core reported (a mapping's count of moved objects).
func (s *HelmService) logOperation(user, clusterID, source string, req ops.Request, res ops.Result, result *pbv1.HelmOperationResult, took time.Duration) {
	fields := map[string]any{
		"audit": "helm", "user": user, "cluster": clusterID, "namespace": req.Namespace,
		"release": req.Release, "operation": req.Kind.String(), "success": result.Success,
		"duration": took.Round(time.Millisecond).String(),
	}
	switch req.Kind {
	case ops.Rollback:
		fields["revision"] = req.Revision
	case ops.Uninstall:
		fields["keep_history"] = req.KeepHistory
	case ops.UpgradeValues:
		fields["full_render"] = req.Subcharts != nil
	case ops.UpgradeChart:
		fields["chart_version"] = req.Chart.Metadata.Version
		fields["source"] = source
	case ops.Install:
		fields["chart"] = req.Chart.Metadata.Name
		fields["chart_version"] = req.Chart.Metadata.Version
		fields["source"] = source
		fields["create_namespace"] = req.CreateNamespace
	case ops.MapAPIs:
		fields["expected_revision"] = req.ExpectedRevision
		fields["mapped"] = res.Mapped
	}
	entry := s.logger.TypedWithFields(logpkg.LogTypeGRPC, fields)
	if result.Success {
		entry.Info(fmt.Sprintf("Helm %s done", req.Kind))
		return
	}
	entry.WithField("error_class", errorClass(result.Error)).Warn(fmt.Sprintf("Helm %s failed", req.Kind))
}
