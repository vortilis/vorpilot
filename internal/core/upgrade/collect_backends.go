// collect_backends.go: the Services the cluster's admission webhooks, its
// aggregated APIs (APIService) and its CRDs' conversion webhooks call, kept
// only when nothing serves them — the Service does not exist, or selects no
// pods (evaluate_unserved.go) — with the resources each webhook's rules
// cover that the cluster serves. A webhook or conversion that calls an
// address, and a Service without a selector (its endpoints are kept by
// someone else: EKS serves an API so), are served from outside the cluster
// and only counted. Each list is read on its own, so a refusal costs only
// itself. Runs after the CRDs, whose conversions it follows.
package upgrade

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	admissionregistrationv1 "k8s.io/api/admissionregistration/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
)

const apiServicesPath = "/apis/apiregistration.k8s.io/v1/apiservices"

// maxBackendServices bounds the Services followed: each costs a GET and a
// list of one pod.
const maxBackendServices = 200

// backendSet gathers the backends by kind, Service and failure policy, in
// the order met, and what is served from outside the cluster, each object
// (webhook configuration, APIService, CRD) once.
type backendSet struct {
	byKey map[backendKey]*BackendFacts
	order []backendKey
	// names and covers are what each backend was given, listed or counted, so
	// each is taken once.
	names, covers map[backendKey]map[string]bool
	outside       map[string]bool
	// served tells which resources a webhook's rules can match.
	served ServedAPIs
	// truncated: a list stopped at the object limit.
	truncated bool
}

type backendKey struct {
	kind       BackendKind
	service    string
	failClosed bool
}

func newBackendSet(served ServedAPIs) *backendSet {
	return &backendSet{
		byKey: map[backendKey]*BackendFacts{}, names: map[backendKey]map[string]bool{}, covers: map[backendKey]map[string]bool{},
		outside: map[string]bool{}, served: served,
	}
}

// outsideOf counts kind's object name as served from outside the cluster.
func (b *backendSet) outsideOf(kind BackendKind, name string) {
	b.outside[string(kind)+":"+name] = true
}

// add gives the backend of kind, service and failure policy the object name
// (a webhook configuration, an APIService, a CRD).
func (b *backendSet) add(kind BackendKind, service, name string, failClosed bool) backendKey {
	key := backendKey{kind: kind, service: service, failClosed: failClosed}
	backend := b.byKey[key]
	if backend == nil {
		backend = &BackendFacts{Kind: kind, Service: service, FailClosed: failClosed}
		b.byKey[key] = backend
		b.order = append(b.order, key)
		b.names[key], b.covers[key] = map[string]bool{}, map[string]bool{}
	}
	if !b.names[key][name] {
		b.names[key][name] = true
		if len(backend.Names) < maxObjects {
			backend.Names = append(backend.Names, name)
		} else {
			backend.MoreNames++
		}
	}
	return key
}

// addHook adds one webhook of configuration config; one calling an address
// is counted, once per configuration.
func (b *backendSet) addHook(kind BackendKind, config string, client admissionregistrationv1.WebhookClientConfig,
	policy *admissionregistrationv1.FailurePolicyType, rules []admissionregistrationv1.RuleWithOperations) {
	if client.Service == nil {
		b.outsideOf(kind, config)
		return
	}
	// The API defaults an unset failure policy to Fail.
	failClosed := policy == nil || *policy == admissionregistrationv1.Fail
	key := b.add(kind, client.Service.Namespace+"/"+client.Service.Name, config, failClosed)
	for _, rule := range rules {
		for _, group := range rule.APIGroups {
			b.cover(key, group, rule.Resources)
		}
	}
}

// cover gives the backend of key a rule's resources of group that the cluster
// serves, each once: a rule over one it does not serve matches no request.
func (b *backendSet) cover(key backendKey, group string, resources []string) {
	backend := b.byKey[key]
	for _, resource := range resources {
		if !b.served.servesResource(group, resource) {
			continue
		}
		covered := resourceText(group, resource)
		if b.covers[key][covered] {
			continue
		}
		b.covers[key][covered] = true
		if len(backend.Covers) < maxObjects {
			backend.Covers = append(backend.Covers, covered)
		} else {
			backend.MoreCovered++
		}
	}
}

// resourceText names a webhook rule's resource as kubectl does ("pods",
// "deployments.apps/scale"), its wildcards in words.
func resourceText(group, resource string) string {
	name, sub, hasSub := strings.Cut(resource, "/")
	if name == "*" {
		every := "every resource"
		switch group {
		case "*":
		case "":
			every = "every core resource"
		default:
			every += " of " + group
		}
		if hasSub && sub != "*" {
			return sub + " of " + every
		}
		return every
	}
	if group == "*" {
		return resource + " of every group"
	}
	if group != "" {
		name += "." + group
	}
	if hasSub {
		return name + "/" + sub
	}
	return name
}

// collectBackends finds what nothing serves among the webhooks, APIs and
// conversions; how many objects are served from outside the cluster; the
// coverage. The cluster's served resources tell what a webhook's rules match.
func collectBackends(ctx context.Context, src Sources, served ServedAPIs, conversions []ConversionFacts, opts Options) ([]BackendFacts, int, Coverage) {
	set := newBackendSet(served)
	lists := []struct {
		what string
		read func() error
	}{
		{"list validating webhook configurations", func() error { return listValidating(ctx, src, set, opts) }},
		{"list mutating webhook configurations", func() error { return listMutating(ctx, src, set, opts) }},
		{"list APIServices", func() error { return listAPIServices(ctx, src.Raw, set) }},
	}
	var failed []Coverage
	read := len(conversions) > 0 // the CRDs were read
	for _, list := range lists {
		if err := list.read(); err != nil {
			failed = append(failed, coverageOf(err, list.what))
		} else {
			read = true
		}
	}
	for _, conversion := range conversions {
		if conversion.Service == "" {
			set.outsideOf(BackendConversion, conversion.CRD)
			continue
		}
		set.add(BackendConversion, conversion.Service, conversion.CRD, false)
	}
	return set.follow(ctx, src, failed, read)
}

// listValidating reads the validating webhook configurations.
func listValidating(ctx context.Context, src Sources, set *backendSet, opts Options) error {
	configs := src.Core.AdmissionregistrationV1().ValidatingWebhookConfigurations()
	return listPages(opts, set, func(list metav1.ListOptions) (string, int, error) {
		page, err := configs.List(ctx, list)
		if err != nil {
			return "", 0, err
		}
		for i := range page.Items {
			for _, hook := range page.Items[i].Webhooks {
				set.addHook(BackendValidating, page.Items[i].Name, hook.ClientConfig, hook.FailurePolicy, hook.Rules)
			}
		}
		return page.Continue, len(page.Items), nil
	})
}

// listMutating reads the mutating webhook configurations.
func listMutating(ctx context.Context, src Sources, set *backendSet, opts Options) error {
	configs := src.Core.AdmissionregistrationV1().MutatingWebhookConfigurations()
	return listPages(opts, set, func(list metav1.ListOptions) (string, int, error) {
		page, err := configs.List(ctx, list)
		if err != nil {
			return "", 0, err
		}
		for i := range page.Items {
			for _, hook := range page.Items[i].Webhooks {
				set.addHook(BackendMutating, page.Items[i].Name, hook.ClientConfig, hook.FailurePolicy, hook.Rules)
			}
		}
		return page.Continue, len(page.Items), nil
	})
}

// follow resolves every backend's Service: what nothing serves, how many
// objects are served from outside the cluster, the coverage (read: some list
// was read).
func (b *backendSet) follow(ctx context.Context, src Sources, failed []Coverage, read bool) ([]BackendFacts, int, Coverage) {
	resolver := backendResolver{ctx: ctx, src: src, cache: map[string]serviceState{}, unread: map[string]bool{}}
	var unserved []BackendFacts
	outsideUnlisted := 0
	for _, key := range b.order {
		backend := *b.byKey[key]
		state, ok := resolver.resolve(key.service)
		switch {
		case !ok:
			continue // past the bound, or not readable: the coverage says so
		case state.outside:
			for _, name := range backend.Names {
				b.outsideOf(key.kind, name)
			}
			outsideUnlisted += backend.MoreNames
		case state.missing != MissingNone:
			backend.Missing = state.missing
			unserved = append(unserved, backend)
		}
	}
	if b.truncated {
		failed = append(failed, Coverage{State: CoveragePartial, Note: "Too many webhook configurations to read them all."})
	}
	return unserved, len(b.outside) + outsideUnlisted, resolver.coverage(failed, read)
}

// listPages reads pages until the last, or past the object limit (set then
// says the list was cut short).
func listPages(opts Options, set *backendSet, page func(metav1.ListOptions) (next string, read int, err error)) error {
	list := metav1.ListOptions{Limit: opts.PageSize}
	for total := 0; ; {
		next, read, err := page(list)
		if err != nil {
			return err
		}
		total += read
		if next == "" {
			return nil
		}
		if total >= opts.ObjectLimit {
			set.truncated = true
			return nil
		}
		list.Continue = next
	}
}

// apiServiceList is the part of the APIService list the check reads.
type apiServiceList struct {
	Items []struct {
		Metadata struct {
			Name string `json:"name"`
		} `json:"metadata"`
		Spec struct {
			Service *struct {
				Namespace string `json:"namespace"`
				Name      string `json:"name"`
			} `json:"service"`
		} `json:"spec"`
	} `json:"items"`
}

// listAPIServices reads the aggregated APIs; one the API server serves itself
// has no Service.
func listAPIServices(ctx context.Context, raw RawGetter, set *backendSet) error {
	if raw == nil {
		return nil
	}
	body, err := raw(ctx, apiServicesPath, nil, "application/json")
	if apierrors.IsNotFound(err) {
		return nil // no aggregation layer: no APIs to follow
	}
	if err != nil {
		return err
	}
	defer func() { _ = body.Close() }()
	var list apiServiceList
	if err := json.NewDecoder(body).Decode(&list); err != nil {
		return err
	}
	for _, item := range list.Items {
		if service := item.Spec.Service; service != nil {
			set.add(BackendAPIService, service.Namespace+"/"+service.Name, item.Metadata.Name, false)
		}
	}
	return nil
}

// serviceState is what a Service was found to be: served from outside the
// cluster, or why nothing serves it (MissingNone: something does).
type serviceState struct {
	missing BackendMissing
	outside bool
}

// backendResolver follows Services, each once, up to maxBackendServices of
// them.
type backendResolver struct {
	ctx   context.Context
	src   Sources
	cache map[string]serviceState
	// unread are the Services past the bound or that could not be followed;
	// firstFailure says why the first of the latter could not.
	unread       map[string]bool
	skipped      int
	failures     int
	firstFailure Coverage
}

// resolve is what service is; ok=false when it was not followed.
func (r *backendResolver) resolve(service string) (serviceState, bool) {
	if state, seen := r.cache[service]; seen {
		return state, true
	}
	if r.unread[service] {
		return serviceState{}, false
	}
	if len(r.cache)+r.failures >= maxBackendServices {
		r.unread[service] = true
		r.skipped++
		return serviceState{}, false
	}
	state, err := r.follow(service)
	if err != nil {
		r.unread[service] = true
		if r.failures == 0 {
			r.firstFailure = coverageOf(err, "follow the Service "+service)
		}
		r.failures++
		return serviceState{}, false
	}
	r.cache[service] = state
	return state, true
}

// follow reads service and whether it selects a pod.
func (r *backendResolver) follow(service string) (serviceState, error) {
	namespace, name, _ := strings.Cut(service, "/")
	svc, err := r.src.Core.CoreV1().Services(namespace).Get(r.ctx, name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return serviceState{missing: MissingService}, nil
	}
	if err != nil {
		return serviceState{}, err
	}
	if len(svc.Spec.Selector) == 0 {
		return serviceState{outside: true}, nil
	}
	pods, err := r.src.Metadata.Resource(podsGVR).Namespace(namespace).List(r.ctx, metav1.ListOptions{
		LabelSelector: labels.SelectorFromSet(svc.Spec.Selector).String(), Limit: 1,
	})
	if err != nil {
		return serviceState{}, err
	}
	if len(pods.Items) == 0 {
		return serviceState{missing: MissingPods}, nil
	}
	return serviceState{}, nil
}

// coverage: checked when every list was read and every Service followed;
// partial otherwise, with why; the first failure's state when nothing could
// be checked — every Service there was failed, or no list was read.
func (r *backendResolver) coverage(failed []Coverage, read bool) Coverage {
	followed := len(r.cache)
	coverage := Coverage{State: CoverageChecked, Scanned: followed, Total: followed + len(r.unread)}
	var notes []string
	for _, part := range failed {
		notes = append(notes, sentence(part.Note))
	}
	if r.failures > 0 {
		notes = append(notes, fmt.Sprintf("%d %s not followed: %s", r.failures, plural(r.failures, "Service was", "Services were"),
			lower(sentence(r.firstFailure.Note))))
	}
	if r.skipped > 0 {
		notes = append(notes, fmt.Sprintf("Only the first %d Services were followed.", maxBackendServices))
	}
	if len(notes) == 0 {
		return coverage
	}
	coverage.State = CoveragePartial
	if followed == 0 {
		switch {
		case r.failures > 0:
			coverage.State = r.firstFailure.State
		case !read && len(failed) > 0 && failed[0].State != CoveragePartial:
			coverage.State = failed[0].State
		}
	}
	coverage.Note = strings.Join(notes, " ")
	return coverage
}
