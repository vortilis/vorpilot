// reader.go reads a cluster's Helm releases with one caller's rest.Config:
// the table from the Secrets' metadata (labels only), either with one GET of
// each release's latest revision (List) or without (ListLabels, the named
// revisions then read by Summaries a few at a time), a release's history, one
// revision in full, and the failure reason of a revision. Nothing is cached:
// release records hold the chart and the values, and a reader lives for one
// request — its clients, and so client-go's request rate limit, with it.
//
// A caller who may not list Secrets across the cluster is read namespace by
// namespace over the namespaces it may read them in (ReadableNamespaces), so a
// user with rights in some namespaces sees the releases there.
package helm

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/metadata"
	"k8s.io/client-go/rest"

	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

// Limits of one reader.
const (
	// readConcurrency bounds parallel GETs (records, failure resources).
	readConcurrency = 8
	// historyBodies is how many revisions of a history are read in full;
	// older ones come from their labels.
	historyBodies = 20
	// failureResourceLimit bounds the resources one failure call checks.
	failureResourceLimit = 200
	// listPageSize is the page of a metadata list.
	listPageSize = 500
)

var secretsGVR = schema.GroupVersionResource{Version: "v1", Resource: "secrets"}

// Resolver resolves the resource of a manifest object (ClusterManager).
// ParseGVRContext gives the version the cluster serves a resource at, which a
// read of the live object needs (a manifest may name an older one).
type Resolver interface {
	ResolveKindContext(ctx context.Context, clusterID, group, kind string) (string, error)
	IsNamespacedContext(ctx context.Context, clusterID, resourceType string) (bool, error)
	ParseGVRContext(ctx context.Context, clusterID, resourceType string) (schema.GroupVersionResource, error)
}

// ReadableNamespaces lists the namespaces where the caller may read Secrets;
// ok=false when no scope knows (the caller then gets the cluster-wide refusal).
type ReadableNamespaces func(ctx context.Context) (namespaces []string, ok bool, err error)

// Reader reads one cluster for one caller.
type Reader struct {
	clusterID string
	meta      metadata.Interface
	core      kubernetes.Interface
	dyn       dynamic.Interface
	resolver  Resolver
	readable  ReadableNamespaces
	now       func() time.Time

	// records keeps the single revisions this reader decoded (record): one
	// call often needs the same one several times (a plan, the guards). A
	// reader lives for one request, so the records go with it; lists and
	// histories are not kept.
	recordsMu sync.Mutex
	records   map[string]*Release
}

// NewReader returns a reader of clusterID with config (the caller's).
// readable may be nil.
func NewReader(clusterID string, config *rest.Config, resolver Resolver, readable ReadableNamespaces) (*Reader, error) {
	meta, err := metadata.NewForConfig(config)
	if err != nil {
		return nil, err
	}
	core, err := kubernetes.NewForConfig(config)
	if err != nil {
		return nil, err
	}
	dyn, err := dynamic.NewForConfig(config)
	if err != nil {
		return nil, err
	}
	return newReader(clusterID, meta, core, dyn, resolver, readable), nil
}

// NewReaderWithClients is NewReader with the clients given: the service tests
// read fake release Secrets through it.
func NewReaderWithClients(clusterID string, meta metadata.Interface, core kubernetes.Interface, dyn dynamic.Interface,
	resolver Resolver, readable ReadableNamespaces) *Reader {
	return newReader(clusterID, meta, core, dyn, resolver, readable)
}

// newReader is NewReader with the clients given (tests pass fakes).
func newReader(clusterID string, meta metadata.Interface, core kubernetes.Interface, dyn dynamic.Interface, resolver Resolver, readable ReadableNamespaces) *Reader {
	return &Reader{
		clusterID: clusterID, meta: meta, core: core, dyn: dyn, resolver: resolver, readable: readable, now: time.Now,
		records: map[string]*Release{},
	}
}

// revisionMeta is one release Secret as its labels describe it.
type revisionMeta struct {
	namespace string
	release   string
	revision  int
	status    string
	modified  time.Time
}

// listMeta lists the release Secrets' metadata in namespace ("" = all) with
// the extra label selector; partial reports a namespace-by-namespace read.
func (r *Reader) listMeta(ctx context.Context, namespace, selector string) ([]revisionMeta, bool, error) {
	client := r.meta
	labelSelector := LabelOwner + "=" + OwnerHelm
	if selector != "" {
		labelSelector += "," + selector
	}
	metas, err := listNamespace(ctx, client, namespace, labelSelector)
	if err == nil || namespace != "" || !apierrors.IsForbidden(err) || r.readable == nil {
		return metas, false, err
	}
	namespaces, ok, nsErr := r.readable(ctx)
	if nsErr != nil {
		return nil, false, nsErr
	}
	if !ok {
		return nil, false, err
	}
	var (
		mu  sync.Mutex
		all []revisionMeta
	)
	r.parallel(len(namespaces), func(i int) {
		found, listErr := listNamespace(ctx, client, namespaces[i], labelSelector)
		if listErr != nil {
			return // refused or gone since the scope looked: nothing to show there
		}
		mu.Lock()
		all = append(all, found...)
		mu.Unlock()
	})
	return all, true, nil
}

func listNamespace(ctx context.Context, client metadata.Interface, namespace, labelSelector string) ([]revisionMeta, error) {
	var out []revisionMeta
	opts := metav1.ListOptions{LabelSelector: labelSelector, FieldSelector: "type=" + SecretType, Limit: listPageSize}
	for {
		list, err := client.Resource(secretsGVR).Namespace(namespace).List(ctx, opts)
		if err != nil {
			return nil, err
		}
		for i := range list.Items {
			if meta, ok := metaOf(&list.Items[i].ObjectMeta); ok {
				out = append(out, meta)
			}
		}
		if list.Continue == "" {
			return out, nil
		}
		opts.Continue = list.Continue
	}
}

func metaOf(object *metav1.ObjectMeta) (revisionMeta, bool) {
	labels := object.GetLabels()
	revision, err := strconv.Atoi(labels[LabelVersion])
	if err != nil || labels[LabelName] == "" {
		return revisionMeta{}, false
	}
	meta := revisionMeta{namespace: object.GetNamespace(), release: labels[LabelName], revision: revision, status: labels[LabelStatus]}
	if seconds, err := strconv.ParseInt(labels[LabelModifiedAt], 10, 64); err == nil {
		meta.modified = time.Unix(seconds, 0)
	} else {
		meta.modified = object.GetCreationTimestamp().Time
	}
	return meta, true
}

// List returns the latest revision of every release, each read in full.
func (r *Reader) List(ctx context.Context, namespace string) (*scoutv1.ListHelmReleasesResponse, error) {
	rows, partial, err := r.latest(ctx, namespace)
	if err != nil {
		return nil, err
	}
	summaries, unreadable, err := r.summaries(ctx, rows)
	if err != nil {
		return nil, err
	}
	return &scoutv1.ListHelmReleasesResponse{Releases: summaries, Partial: partial, Unreadable: int32(unreadable)}, nil
}

// ListLabels returns the latest revision of every release from the Secrets'
// labels alone: no record is read, so it answers at once however many
// releases there are; Summaries reads the rest.
func (r *Reader) ListLabels(ctx context.Context, namespace string) (*scoutv1.ListHelmReleasesResponse, error) {
	rows, partial, err := r.latest(ctx, namespace)
	if err != nil {
		return nil, err
	}
	summaries := make([]*scoutv1.HelmReleaseSummary, len(rows))
	for i, meta := range rows {
		summaries[i] = summaryOf(meta, nil)
	}
	return &scoutv1.ListHelmReleasesResponse{Releases: summaries, Partial: partial, LabelsOnly: true}, nil
}

// MaxSummaries bounds the revisions one Summaries call reads.
const MaxSummaries = 50

// RevisionRef names one revision of a release.
type RevisionRef struct {
	Namespace string
	Name      string
	Revision  int
}

// Summaries reads the named revisions in full, in their order. A record that
// cannot be read (gone, damaged, refused) gives the ref's row alone and counts
// as unreadable; more than MaxSummaries refs or an incomplete one is
// ErrInvalidArgument. The caller's own credentials read each Secret.
func (r *Reader) Summaries(ctx context.Context, refs []RevisionRef) ([]*scoutv1.HelmReleaseSummary, int, error) {
	if len(refs) > MaxSummaries {
		return nil, 0, fmt.Errorf("%w: at most %d releases per call", ErrInvalidArgument, MaxSummaries)
	}
	metas := make([]revisionMeta, len(refs))
	for i, ref := range refs {
		if ref.Namespace == "" || ref.Name == "" || ref.Revision <= 0 {
			return nil, 0, fmt.Errorf("%w: every release needs a namespace, a name and a revision", ErrInvalidArgument)
		}
		metas[i] = revisionMeta{namespace: ref.Namespace, release: ref.Name, revision: ref.Revision}
	}
	return r.summaries(ctx, metas)
}

// latest is the newest revision of every release in namespace ("" = all) by
// the Secrets' labels, sorted by namespace and name; partial as listMeta.
func (r *Reader) latest(ctx context.Context, namespace string) ([]revisionMeta, bool, error) {
	metas, partial, err := r.listMeta(ctx, namespace, "")
	if err != nil {
		return nil, false, err
	}
	latest := map[string]revisionMeta{}
	for _, meta := range metas {
		key := meta.namespace + "/" + meta.release
		if current, ok := latest[key]; !ok || meta.revision > current.revision {
			latest[key] = meta
		}
	}
	rows := make([]revisionMeta, 0, len(latest))
	for _, meta := range latest {
		rows = append(rows, meta)
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].namespace != rows[j].namespace {
			return rows[i].namespace < rows[j].namespace
		}
		return rows[i].release < rows[j].release
	})
	return rows, partial, nil
}

// summaries reads the records of metas in parallel; a record that cannot be
// read leaves its row as meta holds it (labels for a list, the ref alone for
// Summaries).
func (r *Reader) summaries(ctx context.Context, metas []revisionMeta) ([]*scoutv1.HelmReleaseSummary, int, error) {
	client := r.core
	out := make([]*scoutv1.HelmReleaseSummary, len(metas))
	var (
		mu         sync.Mutex
		unreadable int
	)
	r.parallel(len(metas), func(i int) {
		meta := metas[i]
		release, readErr := r.readRecord(ctx, client, meta.namespace, meta.release, meta.revision)
		out[i] = summaryOf(meta, release)
		if readErr != nil {
			mu.Lock()
			unreadable++
			mu.Unlock()
		}
	})
	return out, unreadable, ctx.Err()
}

// readRecord GETs and decodes one revision's record. A Secret of that name
// but another type is not Helm's (Summaries reads the names a caller gives).
func (r *Reader) readRecord(ctx context.Context, client kubernetes.Interface, namespace, release string, revision int) (*Release, error) {
	secret, err := client.CoreV1().Secrets(namespace).Get(ctx, SecretName(release, revision), metav1.GetOptions{})
	if err != nil {
		return nil, err
	}
	if secret.Type != SecretType {
		return nil, fmt.Errorf("%w: not a %s Secret", ErrRecordDamaged, SecretType)
	}
	data, ok := secret.Data["release"]
	if !ok {
		return nil, fmt.Errorf("%w: no release field", ErrRecordDamaged)
	}
	return Decode(data, 0)
}

// summaryOf is the row of meta, enriched from release when read.
func summaryOf(meta revisionMeta, release *Release) *scoutv1.HelmReleaseSummary {
	summary := &scoutv1.HelmReleaseSummary{
		Name:      meta.release,
		Namespace: meta.namespace,
		Revision:  int32(meta.revision),
		Status:    meta.status,
	}
	if !meta.modified.IsZero() {
		summary.Updated = timestamppb.New(meta.modified)
	}
	if release == nil {
		return summary
	}
	summary.Chart = release.Chart.Metadata.Name
	summary.ChartVersion = release.Chart.Metadata.Version
	summary.AppVersion = release.Chart.Metadata.AppVersion
	summary.ChartHome = release.Chart.Metadata.Home
	summary.ChartSources = release.Chart.Metadata.Sources
	summary.Description = release.Info.Description
	if release.Info.Status != "" {
		summary.Status = release.Info.Status
	}
	if !release.Info.LastDeployed.IsZero() {
		summary.Updated = timestamppb.New(release.Info.LastDeployed.Time)
	}
	return summary
}

// History returns a release's revisions, newest first.
func (r *Reader) History(ctx context.Context, namespace, name string) (*scoutv1.GetHelmReleaseHistoryResponse, error) {
	metas, err := r.revisions(ctx, namespace, name)
	if err != nil {
		return nil, err
	}
	full := metas
	labelsOnly := 0
	if len(full) > historyBodies {
		labelsOnly = len(full) - historyBodies
		full = full[:historyBodies]
	}
	summaries, _, err := r.summaries(ctx, full)
	if err != nil {
		return nil, err
	}
	for _, meta := range metas[len(full):] {
		summaries = append(summaries, summaryOf(meta, nil))
	}
	return &scoutv1.GetHelmReleaseHistoryResponse{Revisions: summaries, LabelsOnly: int32(labelsOnly)}, nil
}

// revisions lists a release's revisions, newest first; NotFound when none.
func (r *Reader) revisions(ctx context.Context, namespace, name string) ([]revisionMeta, error) {
	if namespace == "" || name == "" {
		return nil, fmt.Errorf("%w: namespace and name are required", ErrInvalidArgument)
	}
	metas, _, err := r.listMeta(ctx, namespace, LabelName+"="+name)
	if err != nil {
		return nil, err
	}
	if len(metas) == 0 {
		return nil, apierrors.NewNotFound(schema.GroupResource{Resource: "helm releases"}, name)
	}
	sort.Slice(metas, func(i, j int) bool { return metas[i].revision > metas[j].revision })
	return metas, nil
}

// ErrInvalidArgument marks a bad request (the service answers INVALID_ARGUMENT).
var ErrInvalidArgument = errors.New("invalid argument")

// record returns one revision's record and its labels (revision 0: latest).
func (r *Reader) record(ctx context.Context, namespace, name string, revision int) (revisionMeta, *Release, error) {
	metas, err := r.revisions(ctx, namespace, name)
	if err != nil {
		return revisionMeta{}, nil, err
	}
	meta := metas[0]
	if revision > 0 {
		found := false
		for _, candidate := range metas {
			if candidate.revision == revision {
				meta, found = candidate, true
				break
			}
		}
		if !found {
			return revisionMeta{}, nil, apierrors.NewNotFound(schema.GroupResource{Resource: "helm revisions"}, fmt.Sprintf("%s v%d", name, revision))
		}
	}
	key := fmt.Sprintf("%s/%s/%d", namespace, name, meta.revision)
	r.recordsMu.Lock()
	release, ok := r.records[key]
	r.recordsMu.Unlock()
	if ok {
		return meta, release, nil
	}
	release, err = r.readRecord(ctx, r.core, namespace, name, meta.revision)
	if err != nil {
		return revisionMeta{}, nil, err
	}
	r.recordsMu.Lock()
	r.records[key] = release
	r.recordsMu.Unlock()
	return meta, release, nil
}

// Release returns one revision in full.
func (r *Reader) Release(ctx context.Context, namespace, name string, revision int) (*scoutv1.GetHelmReleaseResponse, error) {
	meta, release, err := r.record(ctx, namespace, name, revision)
	if err != nil {
		return nil, err
	}
	resp := &scoutv1.GetHelmReleaseResponse{
		Summary:          summaryOf(meta, release),
		Notes:            release.Info.Notes,
		ChartDescription: release.Chart.Metadata.Description,
		KubeVersion:      release.Chart.Metadata.KubeVersion,
		Manifest:         release.Manifest,
		Readme:           release.Chart.Files.Readme,
	}
	if !release.Info.FirstDeployed.IsZero() {
		resp.FirstDeployed = timestamppb.New(release.Info.FirstDeployed.Time)
	}
	if resp.UserValuesYaml, err = ValuesYAML(release.Config); err != nil {
		return nil, err
	}
	if resp.DefaultValuesYaml, err = ValuesYAML(release.Chart.Values); err != nil {
		return nil, err
	}
	if resp.ComputedValuesYaml, err = ValuesYAML(Coalesce(release.Chart.Values, release.Config)); err != nil {
		return nil, err
	}
	for _, dep := range Subcharts(release.Chart) {
		sub := &scoutv1.HelmSubchart{
			Name: dep.Name, Alias: dep.Alias, Version: dep.Version, Repository: dep.Repository,
			Condition: dep.Condition, Tags: dep.Tags, Enabled: dep.Enabled, ValuesKey: dep.ValuesKey,
		}
		if dep.ValuesKey != "" {
			if sub.DefaultValuesYaml, err = ValuesYAML(SubValues(release.Chart.Values, dep.ValuesKey)); err != nil {
				return nil, err
			}
			if sub.UserValuesYaml, err = ValuesYAML(SubValues(release.Config, dep.ValuesKey)); err != nil {
				return nil, err
			}
		}
		resp.Subcharts = append(resp.Subcharts, sub)
	}
	resp.Hooks = HookMessages(release.Hooks, namespace)
	resp.Resources = r.resourcesOf(ctx, release.Manifest, namespace)
	return resp, nil
}

// HookMessages converts hooks of a release in namespace, in Helm's order
// (weight, then name).
func HookMessages(list []Hook, namespace string) []*scoutv1.HelmHook {
	hooks := make([]*scoutv1.HelmHook, 0, len(list))
	for _, hook := range list {
		hookNamespace := namespace
		if objects := SplitManifest(hook.Manifest); len(objects) == 1 && objects[0].Namespace != "" {
			hookNamespace = objects[0].Namespace
		}
		out := &scoutv1.HelmHook{
			Name: hook.Name, Kind: hook.Kind, Namespace: hookNamespace, Path: hook.Path,
			Events: hook.Events, Weight: int32(hook.Weight), DeletePolicies: hook.DeletePolicies,
			LastRun: &scoutv1.HelmLastRun{Phase: hook.LastRun.Phase},
		}
		if !hook.LastRun.StartedAt.IsZero() {
			out.LastRun.Started = timestamppb.New(hook.LastRun.StartedAt.Time)
		}
		if !hook.LastRun.CompletedAt.IsZero() {
			out.LastRun.Completed = timestamppb.New(hook.LastRun.CompletedAt.Time)
		}
		hooks = append(hooks, out)
	}
	sort.SliceStable(hooks, func(i, j int) bool {
		if hooks[i].Weight != hooks[j].Weight {
			return hooks[i].Weight < hooks[j].Weight
		}
		return hooks[i].Name < hooks[j].Name
	})
	return hooks
}

// resourcesOf lists the manifest's objects, a namespaced one without a
// namespace placed in the release's.
func (r *Reader) resourcesOf(ctx context.Context, manifest, releaseNamespace string) []*scoutv1.HelmResource {
	objects := SplitManifest(manifest)
	out := make([]*scoutv1.HelmResource, 0, len(objects))
	for _, object := range objects {
		resource := &scoutv1.HelmResource{
			ApiVersion: object.APIVersion, Kind: object.Kind, Name: object.Name,
			Source: object.Source, Subchart: object.Subchart,
		}
		gvr, namespaced := r.resourceOf(ctx, object)
		if namespaced {
			resource.Namespace = object.Namespace
			if resource.Namespace == "" {
				resource.Namespace = releaseNamespace
			}
		}
		resource.ResourceType = resourceKey(gvr)
		out = append(out, resource)
	}
	return out
}

// resourceOf resolves an object's resource and scope. An unresolvable kind
// (a CRD gone, discovery down) is taken as namespaced: most kinds are.
func (r *Reader) resourceOf(ctx context.Context, object ManifestObject) (schema.GroupVersionResource, bool) {
	gv, err := schema.ParseGroupVersion(object.APIVersion)
	if err != nil || r.resolver == nil {
		return schema.GroupVersionResource{}, true
	}
	plural, err := r.resolver.ResolveKindContext(ctx, r.clusterID, gv.Group, object.Kind)
	if err != nil {
		return schema.GroupVersionResource{}, true
	}
	gvr := gv.WithResource(plural)
	namespaced, err := r.resolver.IsNamespacedContext(ctx, r.clusterID, resourceKey(gvr))
	if err != nil {
		namespaced = true
	}
	return gvr, namespaced
}

// resourceKey is the resource as Scout and the UI key it: "pods",
// "apps.deployments"; "" for an unresolved one.
func resourceKey(gvr schema.GroupVersionResource) string {
	if gvr.Resource == "" || gvr.Group == "" {
		return gvr.Resource
	}
	return gvr.Group + "." + gvr.Resource
}

// Failure explains a revision: Helm's error, the hooks, the unready resources.
func (r *Reader) Failure(ctx context.Context, namespace, name string, revision int) (*scoutv1.GetHelmReleaseFailureResponse, error) {
	meta, release, err := r.record(ctx, namespace, name, revision)
	if err != nil {
		return nil, err
	}
	resp := &scoutv1.GetHelmReleaseFailureResponse{Summary: summaryOf(meta, release)}
	if strings.HasPrefix(resp.Summary.Status, "pending-") && !release.Info.LastDeployed.IsZero() {
		resp.PendingSeconds = int64(r.now().Sub(release.Info.LastDeployed.Time).Seconds())
	}
	resp.Hooks = HookMessages(release.Hooks, namespace)
	sort.SliceStable(resp.Hooks, func(i, j int) bool { return hookRank(resp.Hooks[i]) < hookRank(resp.Hooks[j]) })

	resources := r.resourcesOf(ctx, release.Manifest, namespace)
	if len(resources) > failureResourceLimit {
		resources = resources[:failureResourceLimit]
		resp.Truncated = true
	}
	resp.ResourcesChecked = int32(len(resources))
	states, err := r.judgeAll(ctx, resources)
	if err != nil {
		return nil, err
	}
	resp.Resources = states
	return resp, nil
}

// hookRank puts failed hooks first, then running ones, then the rest.
func hookRank(hook *scoutv1.HelmHook) int {
	switch hook.GetLastRun().GetPhase() {
	case "Failed":
		return 0
	case "Running":
		return 1
	default:
		return 2
	}
}

// judgeAll GETs each resource and keeps the ones that are not ready.
func (r *Reader) judgeAll(ctx context.Context, resources []*scoutv1.HelmResource) ([]*scoutv1.HelmResourceState, error) {
	states := make([]*scoutv1.HelmResourceState, len(resources))
	r.parallel(len(resources), func(i int) {
		states[i] = r.judgeOne(ctx, r.dyn, resources[i])
	})
	out := make([]*scoutv1.HelmResourceState, 0, len(states))
	for _, state := range states {
		if state.State != StateReady {
			out = append(out, state)
		}
	}
	return out, ctx.Err()
}

func (r *Reader) judgeOne(ctx context.Context, client dynamic.Interface, resource *scoutv1.HelmResource) *scoutv1.HelmResourceState {
	state := &scoutv1.HelmResourceState{Resource: resource}
	gvr, _ := r.resourceOf(ctx, ManifestObject{APIVersion: resource.ApiVersion, Kind: resource.Kind})
	if gvr.Resource == "" {
		state.State, state.Message = StateUnknown, "The kind is not served by the cluster"
		return state
	}
	var target dynamic.ResourceInterface = client.Resource(gvr)
	if resource.Namespace != "" {
		target = client.Resource(gvr).Namespace(resource.Namespace)
	}
	obj, err := target.Get(ctx, resource.Name, metav1.GetOptions{})
	switch {
	case apierrors.IsNotFound(err):
		state.State, state.Message = StateMissing, "Not found in the cluster"
	case apierrors.IsForbidden(err):
		state.State, state.Message = StateForbidden, "You may not read it"
	case err != nil:
		state.State, state.Message = StateUnknown, err.Error()
	default:
		judgement := Judge(obj)
		state.State, state.Reason, state.Message = judgement.State, judgement.Reason, judgement.Message
		if judgement.State == StateNotReady {
			r.addPodCause(ctx, client, obj, state)
		}
	}
	return state
}

// podsGVR is the core pods resource.
var podsGVR = schema.GroupVersionResource{Version: "v1", Resource: "pods"}

// podCauseLimit bounds the pods read for a workload's cause.
const podCauseLimit = 20

// addPodCause names the first unready pod of a workload and why
// (ImagePullBackOff, CrashLoopBackOff, Unschedulable...): a Deployment says
// only that replicas are unavailable, the reason is on its pods. Pods are
// found by the selector's matchLabels; a pod the caller may not list is
// simply not named.
func (r *Reader) addPodCause(ctx context.Context, client dynamic.Interface, workload *unstructured.Unstructured, state *scoutv1.HelmResourceState) {
	switch workload.GetKind() {
	case "Deployment", "StatefulSet", "DaemonSet":
	default:
		return
	}
	labels, found, _ := unstructured.NestedStringMap(workload.Object, "spec", "selector", "matchLabels")
	if !found || len(labels) == 0 {
		return
	}
	selector := make([]string, 0, len(labels))
	for key, value := range labels {
		selector = append(selector, key+"="+value)
	}
	sort.Strings(selector)
	pods, err := client.Resource(podsGVR).Namespace(workload.GetNamespace()).List(ctx, metav1.ListOptions{
		LabelSelector: strings.Join(selector, ","), Limit: podCauseLimit,
	})
	if err != nil {
		return
	}
	for i := range pods.Items {
		pod := &pods.Items[i]
		judgement := Judge(pod)
		if judgement.State != StateNotReady {
			continue
		}
		cause := "Pod " + pod.GetName() + ": " + judgement.Reason
		if judgement.Message != "" {
			cause += " (" + judgement.Message + ")"
		}
		// Workload conditions end with a full stop; the pod is the next sentence.
		if state.Message != "" {
			state.Message = strings.TrimRight(state.Message, ". ") + ". "
		}
		state.Message += cause
		return
	}
}

// parallel runs fn(0..n-1) with at most readConcurrency at a time.
func (r *Reader) parallel(n int, fn func(i int)) {
	slots := make(chan struct{}, readConcurrency)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		slots <- struct{}{}
		go func(i int) {
			defer wg.Done()
			defer func() { <-slots }()
			fn(i)
		}(i)
	}
	wg.Wait()
}
