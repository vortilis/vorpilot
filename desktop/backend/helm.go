/**
 * helm.go - Desktop backend wrapper for Scout HelmService (Helm releases,
 * read-only): the release table, a release's history, one revision in full and
 * the failure reason of a revision. Structs mirror types-helm.ts; timestamps
 * travel as RFC 3339 strings ("" for none). Errors pass through unchanged, so
 * the frontend reads the gRPC code from their text ("code = PermissionDenied").
 *
 * This wrapper serves Desktop (Wails); Server clients reach the same RPCs over
 * gRPC-Web.
 */
package backend

import (
	"context"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

// HelmReleaseSummary - one revision as a table row
type HelmReleaseSummary struct {
	Name         string `json:"name"`
	Namespace    string `json:"namespace"`
	Revision     int32  `json:"revision"`
	Status       string `json:"status"`
	Chart        string `json:"chart"`
	ChartVersion string `json:"chartVersion"`
	AppVersion   string `json:"appVersion"`
	Updated      string `json:"updated"`
	Description  string `json:"description"`
	// The chart's project, to tell a source's same-named chart from another
	ChartHome    string   `json:"chartHome"`
	ChartSources []string `json:"chartSources"`
}

// HelmReleaseList - the releases of a cluster; LabelsOnly: the rows are the
// labels alone, as asked
type HelmReleaseList struct {
	Releases   []HelmReleaseSummary `json:"releases"`
	Partial    bool                 `json:"partial"`
	Unreadable int32                `json:"unreadable"`
	LabelsOnly bool                 `json:"labelsOnly"`
}

// HelmRevisionRef - one revision of a release, for GetHelmReleaseSummaries
type HelmRevisionRef struct {
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	Revision  int32  `json:"revision"`
}

// HelmReleaseSummaries - the named revisions read in full, in their order
type HelmReleaseSummaries struct {
	Releases   []HelmReleaseSummary `json:"releases"`
	Unreadable int32                `json:"unreadable"`
}

// HelmReleaseHistory - a release's revisions, newest first
type HelmReleaseHistory struct {
	Revisions  []HelmReleaseSummary `json:"revisions"`
	LabelsOnly int32                `json:"labelsOnly"`
}

// HelmSubchart - a first-level dependency of the chart
type HelmSubchart struct {
	Name              string   `json:"name"`
	Alias             string   `json:"alias"`
	Version           string   `json:"version"`
	Repository        string   `json:"repository"`
	Condition         string   `json:"condition"`
	Tags              []string `json:"tags"`
	Enabled           bool     `json:"enabled"`
	ValuesKey         string   `json:"valuesKey"`
	DefaultValuesYaml string   `json:"defaultValuesYaml"`
	UserValuesYaml    string   `json:"userValuesYaml"`
}

// HelmLastRun - how a hook's last run went
type HelmLastRun struct {
	Started   string `json:"started"`
	Completed string `json:"completed"`
	Phase     string `json:"phase"`
}

// HelmHook - a hook of the release
type HelmHook struct {
	Name           string      `json:"name"`
	Kind           string      `json:"kind"`
	Namespace      string      `json:"namespace"`
	Path           string      `json:"path"`
	Events         []string    `json:"events"`
	Weight         int32       `json:"weight"`
	DeletePolicies []string    `json:"deletePolicies"`
	LastRun        HelmLastRun `json:"lastRun"`
}

// HelmResource - an object of the rendered manifest
type HelmResource struct {
	APIVersion   string `json:"apiVersion"`
	Kind         string `json:"kind"`
	Namespace    string `json:"namespace"`
	Name         string `json:"name"`
	Source       string `json:"source"`
	Subchart     string `json:"subchart"`
	ResourceType string `json:"resourceType"`
}

// HelmReleaseDetail - one revision in full
type HelmReleaseDetail struct {
	Summary            HelmReleaseSummary `json:"summary"`
	Notes              string             `json:"notes"`
	FirstDeployed      string             `json:"firstDeployed"`
	ChartDescription   string             `json:"chartDescription"`
	KubeVersion        string             `json:"kubeVersion"`
	UserValuesYaml     string             `json:"userValuesYaml"`
	DefaultValuesYaml  string             `json:"defaultValuesYaml"`
	ComputedValuesYaml string             `json:"computedValuesYaml"`
	Manifest           string             `json:"manifest"`
	Subcharts          []HelmSubchart     `json:"subcharts"`
	Hooks              []HelmHook         `json:"hooks"`
	Resources          []HelmResource     `json:"resources"`
	Readme             string             `json:"readme"`
	// UnservedAPIs: for the latest revision, the APIs the release uses that the cluster no longer serves
	UnservedAPIs []string `json:"unservedApis"`
	// OperationRunning: for the latest revision, an operation on the release may still be running
	OperationRunning bool `json:"operationRunning"`
}

// HelmResourceState - a manifest object that is not ready
type HelmResourceState struct {
	Resource HelmResource `json:"resource"`
	State    string       `json:"state"`
	Reason   string       `json:"reason"`
	Message  string       `json:"message"`
}

// HelmReleaseFailure - why a revision's operation failed or waits
type HelmReleaseFailure struct {
	Summary          HelmReleaseSummary  `json:"summary"`
	PendingSeconds   int64               `json:"pendingSeconds"`
	Hooks            []HelmHook          `json:"hooks"`
	Resources        []HelmResourceState `json:"resources"`
	ResourcesChecked int32               `json:"resourcesChecked"`
	Truncated        bool                `json:"truncated"`
}

// ListHelmReleases lists the releases of a cluster (namespace "" = all);
// labelsOnly reads no record (GetHelmReleaseSummaries fills the rows in).
func (b *ScoutBackend) ListHelmReleases(clusterId, namespace string, labelsOnly bool) (HelmReleaseList, error) {
	resp, err := b.helmClient.ListHelmReleases(context.Background(),
		&scoutv1.ListHelmReleasesRequest{ClusterId: clusterId, Namespace: namespace, LabelsOnly: labelsOnly})
	if err != nil {
		return HelmReleaseList{}, err
	}
	return HelmReleaseList{
		Releases: helmSummaries(resp.Releases), Partial: resp.Partial, Unreadable: resp.Unreadable, LabelsOnly: resp.LabelsOnly,
	}, nil
}

// GetHelmReleaseSummaries reads the named revisions in full, in their order.
func (b *ScoutBackend) GetHelmReleaseSummaries(clusterId string, releases []HelmRevisionRef) (HelmReleaseSummaries, error) {
	refs := make([]*scoutv1.HelmRevisionRef, len(releases))
	for i, ref := range releases {
		refs[i] = &scoutv1.HelmRevisionRef{Namespace: ref.Namespace, Name: ref.Name, Revision: ref.Revision}
	}
	resp, err := b.helmClient.GetHelmReleaseSummaries(context.Background(),
		&scoutv1.GetHelmReleaseSummariesRequest{ClusterId: clusterId, Releases: refs})
	if err != nil {
		return HelmReleaseSummaries{}, err
	}
	return HelmReleaseSummaries{Releases: helmSummaries(resp.Releases), Unreadable: resp.Unreadable}, nil
}

// GetHelmReleaseHistory lists a release's revisions, newest first.
func (b *ScoutBackend) GetHelmReleaseHistory(clusterId, namespace, name string) (HelmReleaseHistory, error) {
	resp, err := b.helmClient.GetHelmReleaseHistory(context.Background(),
		&scoutv1.GetHelmReleaseHistoryRequest{ClusterId: clusterId, Namespace: namespace, Name: name})
	if err != nil {
		return HelmReleaseHistory{}, err
	}
	return HelmReleaseHistory{Revisions: helmSummaries(resp.Revisions), LabelsOnly: resp.LabelsOnly}, nil
}

// GetHelmRelease returns one revision in full (revision 0 = latest).
func (b *ScoutBackend) GetHelmRelease(clusterId, namespace, name string, revision int32) (HelmReleaseDetail, error) {
	resp, err := b.helmClient.GetHelmRelease(context.Background(),
		&scoutv1.GetHelmReleaseRequest{ClusterId: clusterId, Namespace: namespace, Name: name, Revision: revision})
	if err != nil {
		return HelmReleaseDetail{}, err
	}
	detail := HelmReleaseDetail{
		Summary:            helmSummary(resp.Summary),
		Notes:              resp.Notes,
		FirstDeployed:      helmTime(resp.FirstDeployed),
		ChartDescription:   resp.ChartDescription,
		KubeVersion:        resp.KubeVersion,
		UserValuesYaml:     resp.UserValuesYaml,
		DefaultValuesYaml:  resp.DefaultValuesYaml,
		ComputedValuesYaml: resp.ComputedValuesYaml,
		Manifest:           resp.Manifest,
		Subcharts:          make([]HelmSubchart, 0, len(resp.Subcharts)),
		Hooks:              helmHooks(resp.Hooks),
		Resources:          make([]HelmResource, 0, len(resp.Resources)),
		UnservedAPIs:       resp.UnservedApis,
		OperationRunning:   resp.OperationRunning,
		Readme:             resp.Readme,
	}
	for _, sub := range resp.Subcharts {
		detail.Subcharts = append(detail.Subcharts, HelmSubchart{
			Name: sub.Name, Alias: sub.Alias, Version: sub.Version, Repository: sub.Repository,
			Condition: sub.Condition, Tags: sub.Tags, Enabled: sub.Enabled, ValuesKey: sub.ValuesKey,
			DefaultValuesYaml: sub.DefaultValuesYaml, UserValuesYaml: sub.UserValuesYaml,
		})
	}
	for _, resource := range resp.Resources {
		detail.Resources = append(detail.Resources, helmResource(resource))
	}
	return detail, nil
}

// GetHelmReleaseFailure explains a revision (revision 0 = latest).
func (b *ScoutBackend) GetHelmReleaseFailure(clusterId, namespace, name string, revision int32) (HelmReleaseFailure, error) {
	resp, err := b.helmClient.GetHelmReleaseFailure(context.Background(),
		&scoutv1.GetHelmReleaseFailureRequest{ClusterId: clusterId, Namespace: namespace, Name: name, Revision: revision})
	if err != nil {
		return HelmReleaseFailure{}, err
	}
	failure := HelmReleaseFailure{
		Summary:          helmSummary(resp.Summary),
		PendingSeconds:   resp.PendingSeconds,
		Hooks:            helmHooks(resp.Hooks),
		Resources:        make([]HelmResourceState, 0, len(resp.Resources)),
		ResourcesChecked: resp.ResourcesChecked,
		Truncated:        resp.Truncated,
	}
	for _, state := range resp.Resources {
		failure.Resources = append(failure.Resources, HelmResourceState{
			Resource: helmResource(state.Resource), State: state.State, Reason: state.Reason, Message: state.Message,
		})
	}
	return failure, nil
}

func helmSummaries(in []*scoutv1.HelmReleaseSummary) []HelmReleaseSummary {
	out := make([]HelmReleaseSummary, 0, len(in))
	for _, summary := range in {
		out = append(out, helmSummary(summary))
	}
	return out
}

func helmSummary(s *scoutv1.HelmReleaseSummary) HelmReleaseSummary {
	if s == nil {
		return HelmReleaseSummary{}
	}
	return HelmReleaseSummary{
		Name: s.Name, Namespace: s.Namespace, Revision: s.Revision, Status: s.Status, Chart: s.Chart,
		ChartVersion: s.ChartVersion, AppVersion: s.AppVersion, Updated: helmTime(s.Updated), Description: s.Description,
		ChartHome: s.ChartHome, ChartSources: s.ChartSources,
	}
}

func helmHooks(in []*scoutv1.HelmHook) []HelmHook {
	out := make([]HelmHook, 0, len(in))
	for _, hook := range in {
		out = append(out, HelmHook{
			Name: hook.Name, Kind: hook.Kind, Namespace: hook.Namespace, Path: hook.Path,
			Events: hook.Events, Weight: hook.Weight, DeletePolicies: hook.DeletePolicies,
			LastRun: HelmLastRun{
				Started: helmTime(hook.GetLastRun().GetStarted()), Completed: helmTime(hook.GetLastRun().GetCompleted()),
				Phase: hook.GetLastRun().GetPhase(),
			},
		})
	}
	return out
}

func helmResource(r *scoutv1.HelmResource) HelmResource {
	if r == nil {
		return HelmResource{}
	}
	return HelmResource{
		APIVersion: r.ApiVersion, Kind: r.Kind, Namespace: r.Namespace, Name: r.Name, Source: r.Source, Subchart: r.Subchart,
		ResourceType: r.ResourceType,
	}
}

func helmTime(t *timestamppb.Timestamp) string {
	if t == nil || (t.Seconds == 0 && t.Nanos == 0) {
		return ""
	}
	return t.AsTime().UTC().Format(time.RFC3339)
}
