/**
 * helm_ops.go - VorP backend wrapper for the HelmService operations: the plan
 * of an operation and the values and chart-upgrade previews (unary) and the
 * operation itself (rollback, uninstall, values or chart upgrade), streamed as
 * Wails events
 * keyed by the caller's session id:
 *   - "helm-operation-progress:{sessionId}": one progress line (string)
 *   - "helm-operation-result:{sessionId}":   HelmOperationResult
 *   - "helm-operation-error:{sessionId}":    the call's error text
 *
 * There is no cancel: Scout runs the operation to its end whatever happens to
 * the stream (a half rolled back release is worse than a slow one).
 */
package backend

import (
	"errors"
	"fmt"
	"io"

	"github.com/wailsapp/wails/v2/pkg/runtime"

	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

// HelmPermissionGap - a permission the operation needs and the caller lacks
type HelmPermissionGap struct {
	Verb      string `json:"verb"`
	Group     string `json:"group"`
	Resource  string `json:"resource"`
	Namespace string `json:"namespace"`
}

// HelmOperationPlan - the checks before an operation
type HelmOperationPlan struct {
	CurrentRevision    int32               `json:"currentRevision"`
	Denied             []HelmPermissionGap `json:"denied"`
	PermissionsUnknown bool                `json:"permissionsUnknown"`
	BlockedReason      string              `json:"blockedReason"`
	Removed            []HelmResource      `json:"removed"`
	Kept               []HelmResource      `json:"kept"`
	GitopsOwner        string              `json:"gitopsOwner"`
	TimeoutSeconds     int32               `json:"timeoutSeconds"`
	// FullRenderUnavailable: why a values upgrade cannot fetch the subcharts ("" when it can)
	FullRenderUnavailable string `json:"fullRenderUnavailable"`
}

// HelmSubchartVersion - the version of a subchart a full render fetches
type HelmSubchartVersion struct {
	ValuesKey        string `json:"valuesKey"`
	Chart            string `json:"chart"`
	Version          string `json:"version"`
	InstalledVersion string `json:"installedVersion"`
	FromRange        bool   `json:"fromRange"`
	Range            string `json:"range"`
	Source           string `json:"source"`
	Digest           string `json:"digest"`
}

// HelmOperationRequest - one operation from the frontend
type HelmOperationRequest struct {
	SessionID    string `json:"sessionId"`
	ClusterID    string `json:"clusterId"`
	Namespace    string `json:"namespace"`
	Name         string `json:"name"`
	Kind         string `json:"kind"` // "rollback" | "uninstall" | "upgrade-values" | "upgrade-chart" | "install"
	Revision     int32  `json:"revision"`
	KeepHistory  bool   `json:"keepHistory"`
	ValuesYAML   string `json:"valuesYaml"`
	Source       string `json:"source"`       // upgrade-chart: the chart source's name
	ChartVersion string `json:"chartVersion"` // upgrade-chart: the version to upgrade to
	// upgrade-values rendered in full, with the confirmed versions of unlocked subcharts
	FullRender       bool              `json:"fullRender"`
	SubchartVersions map[string]string `json:"subchartVersions"`
	// an upgrade: what the preview showed, which the run must still find
	ExpectedRevision int32             `json:"expectedRevision"`
	ChartDigest      string            `json:"chartDigest"`
	SubchartDigests  map[string]string `json:"subchartDigests"`
	// install: the chart's name, whether to create the namespace, and the
	// Artifact Hub repository it comes from (instead of a source)
	Chart                 string `json:"chart"`
	CreateNamespace       bool   `json:"createNamespace"`
	ArtifactHubRepository string `json:"artifactHubRepository"`
}

// HelmInstallPreview - what an install would create
type HelmInstallPreview struct {
	BlockedReason      string              `json:"blockedReason"`
	Manifest           string              `json:"manifest"`
	Hooks              []HelmHook          `json:"hooks"`
	Denied             []HelmPermissionGap `json:"denied"`
	PermissionsUnknown bool                `json:"permissionsUnknown"`
	ApplyErrors        []string            `json:"applyErrors"`
	Notes              []string            `json:"notes"`
	ChartDigest        string              `json:"chartDigest"`
	NamespaceMissing   bool                `json:"namespaceMissing"`
	TimeoutSeconds     int32               `json:"timeoutSeconds"`
}

// HelmChartUpgradePreview - what an upgrade to another chart version would apply
type HelmChartUpgradePreview struct {
	Manifest           string              `json:"manifest"`
	DefaultValuesFrom  string              `json:"defaultValuesFrom"`
	DefaultValuesTo    string              `json:"defaultValuesTo"`
	DroppedValues      []string            `json:"droppedValues"`
	AppVersion         string              `json:"appVersion"`
	Denied             []HelmPermissionGap `json:"denied"`
	PermissionsUnknown bool                `json:"permissionsUnknown"`
	ApplyErrors        []string            `json:"applyErrors"`
	Hooks              []HelmHook          `json:"hooks"`
	ChartDigest        string              `json:"chartDigest"`
	Revision           int32               `json:"revision"`
}

// HelmValuesPreview - what new values would apply
type HelmValuesPreview struct {
	Manifest           string                `json:"manifest"`
	ParentOnly         bool                  `json:"parentOnly"`
	GlobalChanges      []string              `json:"globalChanges"`
	Denied             []HelmPermissionGap   `json:"denied"`
	PermissionsUnknown bool                  `json:"permissionsUnknown"`
	ApplyErrors        []string              `json:"applyErrors"`
	Hooks              []HelmHook            `json:"hooks"`
	SubchartVersions   []HelmSubchartVersion `json:"subchartVersions"`
	DisabledSubcharts  []string              `json:"disabledSubcharts"`
	Revision           int32                 `json:"revision"`
}

func helmGaps(in []*scoutv1.HelmPermissionGap) []HelmPermissionGap {
	out := make([]HelmPermissionGap, 0, len(in))
	for _, gap := range in {
		out = append(out, HelmPermissionGap{Verb: gap.Verb, Group: gap.Group, Resource: gap.Resource, Namespace: gap.Namespace})
	}
	return out
}

// HelmOperationResult - how an operation ended
type HelmOperationResult struct {
	Success bool     `json:"success"`
	Error   string   `json:"error"`
	Kept    []string `json:"kept"`
}

func helmOperationKind(kind string) (scoutv1.HelmOperationKind, error) {
	switch kind {
	case "rollback":
		return scoutv1.HelmOperationKind_HELM_OPERATION_KIND_ROLLBACK, nil
	case "uninstall":
		return scoutv1.HelmOperationKind_HELM_OPERATION_KIND_UNINSTALL, nil
	case "upgrade-values":
		return scoutv1.HelmOperationKind_HELM_OPERATION_KIND_UPGRADE_VALUES, nil
	case "upgrade-chart":
		return scoutv1.HelmOperationKind_HELM_OPERATION_KIND_UPGRADE_CHART, nil
	case "install":
		return scoutv1.HelmOperationKind_HELM_OPERATION_KIND_INSTALL, nil
	}
	return 0, fmt.Errorf("unknown helm operation %q", kind)
}

// PlanHelmOperation checks an operation before the user confirms it.
func (b *ScoutBackend) PlanHelmOperation(clusterId, namespace, name, kind string, revision int32) (HelmOperationPlan, error) {
	k, err := helmOperationKind(kind)
	if err != nil {
		return HelmOperationPlan{}, err
	}
	resp, err := b.helmClient.PlanHelmOperation(b.serverCtx, &scoutv1.PlanHelmOperationRequest{
		ClusterId: clusterId, Namespace: namespace, Name: name, Kind: k, Revision: revision,
	})
	if err != nil {
		return HelmOperationPlan{}, err
	}
	plan := HelmOperationPlan{
		CurrentRevision: resp.CurrentRevision, PermissionsUnknown: resp.PermissionsUnknown,
		BlockedReason: resp.BlockedReason, GitopsOwner: resp.GitopsOwner, TimeoutSeconds: resp.TimeoutSeconds,
		Denied: helmGaps(resp.Denied), FullRenderUnavailable: resp.FullRenderUnavailable,
	}
	for _, r := range resp.Removed {
		plan.Removed = append(plan.Removed, helmResource(r))
	}
	for _, r := range resp.Kept {
		plan.Kept = append(plan.Kept, helmResource(r))
	}
	return plan, nil
}

// PreviewHelmValues renders new values (dry run) for the preview step;
// fullRender fetches the subcharts and renders the whole chart.
func (b *ScoutBackend) PreviewHelmValues(clusterId, namespace, name, valuesYAML string, fullRender bool) (HelmValuesPreview, error) {
	resp, err := b.helmClient.PreviewHelmValues(b.serverCtx, &scoutv1.PreviewHelmValuesRequest{
		ClusterId: clusterId, Namespace: namespace, Name: name, ValuesYaml: valuesYAML, FullRender: fullRender,
	})
	if err != nil {
		return HelmValuesPreview{}, err
	}
	preview := HelmValuesPreview{
		Manifest: resp.Manifest, ParentOnly: resp.ParentOnly, GlobalChanges: resp.GlobalChanges,
		Denied: helmGaps(resp.Denied), PermissionsUnknown: resp.PermissionsUnknown, ApplyErrors: resp.ApplyErrors,
		Hooks: helmHooks(resp.Hooks), DisabledSubcharts: resp.DisabledSubcharts, Revision: resp.Revision,
	}
	for _, v := range resp.SubchartVersions {
		preview.SubchartVersions = append(preview.SubchartVersions, HelmSubchartVersion{
			ValuesKey: v.ValuesKey, Chart: v.Chart, Version: v.Version, InstalledVersion: v.InstalledVersion,
			FromRange: v.FromRange, Range: v.Range, Source: v.Source, Digest: v.Digest,
		})
	}
	return preview, nil
}

// PreviewHelmChartUpgrade renders an upgrade to another chart version (dry
// run) for the preview step.
func (b *ScoutBackend) PreviewHelmChartUpgrade(clusterId, namespace, name, source, chartVersion, valuesYAML string) (HelmChartUpgradePreview, error) {
	resp, err := b.helmClient.PreviewHelmChartUpgrade(b.serverCtx, &scoutv1.PreviewHelmChartUpgradeRequest{
		ClusterId: clusterId, Namespace: namespace, Name: name,
		Source: source, ChartVersion: chartVersion, ValuesYaml: valuesYAML,
	})
	if err != nil {
		return HelmChartUpgradePreview{}, err
	}
	return HelmChartUpgradePreview{
		Manifest: resp.Manifest, DefaultValuesFrom: resp.DefaultValuesFromYaml, DefaultValuesTo: resp.DefaultValuesToYaml,
		DroppedValues: resp.DroppedValues, AppVersion: resp.AppVersion,
		Denied: helmGaps(resp.Denied), PermissionsUnknown: resp.PermissionsUnknown, ApplyErrors: resp.ApplyErrors,
		Hooks: helmHooks(resp.Hooks), ChartDigest: resp.ChartDigest, Revision: resp.Revision,
	}, nil
}

// PreviewHelmInstall checks an install (name, render, permissions, objects)
// for the preview step; valuesYAML holds the user's overrides only. The chart
// is a source's or (instead) an Artifact Hub repository's.
func (b *ScoutBackend) PreviewHelmInstall(clusterId, namespace, name, source, artifactHubRepository, chart, chartVersion, valuesYAML string, createNamespace bool) (HelmInstallPreview, error) {
	resp, err := b.helmClient.PreviewHelmInstall(b.serverCtx, &scoutv1.PreviewHelmInstallRequest{
		ClusterId: clusterId, Namespace: namespace, Name: name, Source: source, ArtifactHubRepository: artifactHubRepository,
		Chart: chart, ChartVersion: chartVersion, ValuesYaml: valuesYAML, CreateNamespace: createNamespace,
	})
	if err != nil {
		return HelmInstallPreview{}, err
	}
	return HelmInstallPreview{
		BlockedReason: resp.BlockedReason, Manifest: resp.Manifest, Hooks: helmHooks(resp.Hooks),
		Denied: helmGaps(resp.Denied), PermissionsUnknown: resp.PermissionsUnknown, ApplyErrors: resp.ApplyErrors,
		Notes: resp.Notes, ChartDigest: resp.ChartDigest, NamespaceMissing: resp.NamespaceMissing, TimeoutSeconds: resp.TimeoutSeconds,
	}, nil
}

// RunHelmOperation runs an operation, streaming its progress and result as
// events; it returns when the stream ends.
func (b *ScoutBackend) RunHelmOperation(req HelmOperationRequest) error {
	if req.SessionID == "" {
		return errors.New("sessionId is required")
	}
	kind, err := helmOperationKind(req.Kind)
	if err != nil {
		return err
	}
	progressEvent := "helm-operation-progress:" + req.SessionID
	resultEvent := "helm-operation-result:" + req.SessionID
	errorEvent := "helm-operation-error:" + req.SessionID

	stream, err := b.helmClient.RunHelmOperation(b.serverCtx, &scoutv1.RunHelmOperationRequest{
		ClusterId: req.ClusterID, Namespace: req.Namespace, Name: req.Name,
		Kind: kind, Revision: req.Revision, KeepHistory: req.KeepHistory, ValuesYaml: req.ValuesYAML,
		Source: req.Source, ChartVersion: req.ChartVersion,
		FullRender: req.FullRender, SubchartVersions: req.SubchartVersions,
		ExpectedRevision: req.ExpectedRevision, ChartDigest: req.ChartDigest, SubchartDigests: req.SubchartDigests,
		Chart: req.Chart, CreateNamespace: req.CreateNamespace, ArtifactHubRepository: req.ArtifactHubRepository,
	})
	if err != nil {
		runtime.EventsEmit(b.wailsCtx, errorEvent, err.Error())
		return nil
	}
	for {
		update, err := stream.Recv()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			runtime.EventsEmit(b.wailsCtx, errorEvent, err.Error())
			return nil
		}
		switch u := update.Update.(type) {
		case *scoutv1.HelmOperationUpdate_Progress:
			runtime.EventsEmit(b.wailsCtx, progressEvent, u.Progress)
		case *scoutv1.HelmOperationUpdate_Result:
			runtime.EventsEmit(b.wailsCtx, resultEvent, HelmOperationResult{
				Success: u.Result.Success, Error: u.Result.Error, Kept: u.Result.Kept,
			})
		}
	}
}
