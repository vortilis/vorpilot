// collect_backends.go: the Services the cluster's admission webhooks, its
// aggregated APIs (APIService) and its CRDs' conversion webhooks call, kept
// only when nothing serves them — the Service does not exist, selects no
// pods, has no pod ready, or the API server cannot reach it there
// (collect_backend_service.go, evaluate_unserved.go) — with the resources
// each webhook's rules cover that the cluster serves.
//
// Only backends the API server itself calls are followed, never workloads in
// general: for the API server a backend with no ready pod is as gone as a
// missing one, and a webhook that fails closed on it stops what an upgrade
// does — every pod a node rotation evicts must be created again.
//
// An APIService carries the API server's own verdict, its Available
// condition: True needs nothing more, False is reported whatever its Service
// looks like (even unread), and without the condition (or with Unknown) the
// Service is followed. A webhook or conversion that calls an address, and a Service
// without a selector (its endpoints are kept by someone else: EKS serves an
// API so), are served from outside the cluster and only counted. Each list is
// read on its own, so a refusal costs only itself. Runs after the CRDs, whose
// conversions it follows.
package upgrade

import (
	"context"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	admissionregistrationv1 "k8s.io/api/admissionregistration/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const apiServicesPath = "/apis/apiregistration.k8s.io/v1/apiservices"

// defaultServicePort is the port a webhook, conversion or APIService calls
// when it names none.
const defaultServicePort int32 = 443

// backendSet gathers the backends by kind, Service, port, failure policy and
// verdict, in the order met, and what is served from outside the cluster,
// each object (webhook configuration, APIService, CRD) once.
type backendSet struct {
	byKey map[backendKey]*BackendFacts
	order []backendKey
	// names and covers are what each backend was given, listed or counted, so
	// each is taken once.
	names, covers map[backendKey]map[string]bool
	outside       map[string]bool
	// served tells which resources a webhook's rules can match.
	served ServedAPIs
	// platform tells whose APIServices the provider manages.
	platform Platform
	// truncated: a list stopped at the object limit.
	truncated bool
	// judged counts the APIServices the API server's condition judged, True
	// or False: checked though no Service of theirs need be followed.
	judged int
}

// backendKey keeps apart what is judged apart: APIServices the API server
// reports unavailable from those without the condition on the same Service,
// the provider's from the rest, webhooks calling different ports.
type backendKey struct {
	kind        BackendKind
	service     string
	port        int32
	failClosed  bool
	unavailable bool
	provider    bool
}

func newBackendSet(served ServedAPIs, platform Platform) *backendSet {
	return &backendSet{
		byKey: map[backendKey]*BackendFacts{}, names: map[backendKey]map[string]bool{}, covers: map[backendKey]map[string]bool{},
		outside: map[string]bool{}, served: served, platform: platform,
	}
}

// outsideOf counts kind's object name as served from outside the cluster.
func (b *backendSet) outsideOf(kind BackendKind, name string) {
	b.outside[string(kind)+":"+name] = true
}

// add gives the backend of key the object name (a webhook configuration, an
// APIService, a CRD) and reports whether the name was new to it.
func (b *backendSet) add(key backendKey, name string) bool {
	backend := b.byKey[key]
	if backend == nil {
		backend = &BackendFacts{Kind: key.kind, Service: key.service, FailClosed: key.failClosed, Provider: key.provider}
		b.byKey[key] = backend
		b.order = append(b.order, key)
		b.names[key], b.covers[key] = map[string]bool{}, map[string]bool{}
	}
	if b.names[key][name] {
		return false
	}
	b.names[key][name] = true
	if len(backend.Names) < maxObjects {
		backend.Names = append(backend.Names, name)
	} else {
		backend.MoreNames++
	}
	return true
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
	key := backendKey{kind: kind, service: client.Service.Namespace + "/" + client.Service.Name,
		port: portOr443(client.Service.Port), failClosed: failClosed}
	b.add(key, config)
	for _, rule := range rules {
		for _, group := range rule.APIGroups {
			b.cover(key, group, rule.Resources)
		}
	}
}

// portOr443 is the port a webhook, conversion or APIService calls: the one it
// names, else 443.
func portOr443(port *int32) int32 {
	if port == nil || *port == 0 {
		return defaultServicePort
	}
	return *port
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
// coverage. The cluster's served resources tell what a webhook's rules match,
// its platform whose APIServices the provider manages.
func collectBackends(ctx context.Context, src Sources, served ServedAPIs, platform Platform, conversions []ConversionFacts,
	opts Options) ([]BackendFacts, int, Coverage) {
	set := newBackendSet(served, platform)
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
		set.add(backendKey{kind: BackendConversion, service: conversion.Service, port: portOr443(&conversion.Port)}, conversion.CRD)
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

// follow judges every backend by its Service and, for an APIService, the API
// server's verdict: what nothing serves, how many objects are served from
// outside the cluster, the coverage (read: some list was read).
func (b *backendSet) follow(ctx context.Context, src Sources, failed []Coverage, read bool) ([]BackendFacts, int, Coverage) {
	resolver := newBackendResolver(ctx, src)
	resolver.judged = b.judged
	var unserved []BackendFacts
	outsideUnlisted := 0
	for _, key := range b.order {
		backend := *b.byKey[key]
		state, ok := resolver.resolve(key.service)
		if key.unavailable {
			// The API server has said so: reported whatever the Service shows,
			// even unread; a Service with a reason of its own says it better.
			backend.Missing = MissingUnreachable
			if ok && state.missing != MissingNone {
				backend.Missing = state.missing
			}
			if ok && state.outside && b.platform == PlatformEKS {
				backend.Provider = true // EKS serves the API on its side
			}
			unserved = append(unserved, backend)
			continue
		}
		switch {
		case !ok:
			continue // past the bound, or not readable: the coverage says so
		case state.outside:
			for _, name := range backend.Names {
				b.outsideOf(key.kind, name)
			}
			outsideUnlisted += backend.MoreNames
			continue
		}
		backend.Missing, backend.Unreachable = state.verdict(key.kind, key.port, b.platform)
		if backend.Missing != MissingNone {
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

// apiServiceItem is the part of an APIService the check reads.
type apiServiceItem struct {
	Metadata struct {
		Name          string            `json:"name"`
		Labels        map[string]string `json:"labels"`
		ManagedFields []managedField    `json:"managedFields"`
	} `json:"metadata"`
	Spec struct {
		Service *struct {
			Namespace string `json:"namespace"`
			Name      string `json:"name"`
			Port      *int32 `json:"port"`
		} `json:"service"`
	} `json:"spec"`
	Status struct {
		Conditions []struct {
			Type    string `json:"type"`
			Status  string `json:"status"`
			Reason  string `json:"reason"`
			Message string `json:"message"`
		} `json:"conditions"`
	} `json:"status"`
}

// availability is the APIService's Available condition: its status ("" when
// absent) and, when False, why.
func (item *apiServiceItem) availability() (string, UnavailableAPI) {
	for _, condition := range item.Status.Conditions {
		if condition.Type != "Available" {
			continue
		}
		why := UnavailableAPI{Name: item.Metadata.Name, Reason: condition.Reason}
		switch {
		case knownUnavailableReason(condition.Reason):
		case reasonWord.MatchString(condition.Reason):
			why.Message = oneLineMessage(condition.Message)
		default:
			// The API checks no reason: one that is not a word is shown as a
			// message, on one line and without addresses.
			why.Reason = ""
			why.Message = oneLineMessage(strings.TrimSpace(condition.Reason + " " + condition.Message))
		}
		return condition.Status, why
	}
	return "", UnavailableAPI{}
}

// listAPIServices reads the aggregated APIs; one the API server serves itself
// has no Service, one it reports Available needs nothing more.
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
	var list struct {
		Items []apiServiceItem `json:"items"`
	}
	if err := json.NewDecoder(body).Decode(&list); err != nil {
		return err
	}
	for i := range list.Items {
		item := &list.Items[i]
		service := item.Spec.Service
		if service == nil {
			continue
		}
		status, why := item.availability()
		if status == string(metav1.ConditionTrue) {
			set.judged++
			continue
		}
		key := backendKey{kind: BackendAPIService, service: service.Namespace + "/" + service.Name, port: portOr443(service.Port),
			provider: providerAPIService(item, set.platform)}
		if status == string(metav1.ConditionFalse) {
			key.unavailable = true
			set.judged++
		}
		if set.add(key, item.Metadata.Name) && key.unavailable {
			backend := set.byKey[key]
			if len(backend.Unavailable) < maxObjects {
				backend.Unavailable = append(backend.Unavailable, why)
			} else {
				backend.MoreUnavailable++
			}
		}
	}
	return nil
}

// providerAPIService: the cloud provider installed the APIService and keeps
// it — on GKE and AKS as their CRDs (providerCRD), on EKS by its add-on
// manager's field manager. An EKS API behind a Service without a selector is
// the provider's too (follow).
func providerAPIService(item *apiServiceItem, platform Platform) bool {
	managers := managersOf(item.Metadata.ManagedFields)
	if platform == PlatformEKS {
		return slices.Contains(managers, managerEKS)
	}
	return providerObject(item.Metadata.Labels, managers, platform)
}

// knownUnavailableReason: a reason of the Available condition the finding
// has words for (evaluate_unserved.go); another one is shown with its message.
func knownUnavailableReason(reason string) bool {
	_, known := unavailableWords[reason]
	return known
}

// reasonWord is a condition reason as Kubernetes writes them: one CamelCase
// word, bounded.
var reasonWord = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9]{0,63}$`)

// messageURL matches an address in a condition message: the finding has no
// addresses (the Markdown export links them), and the pod's is noise.
var messageURL = regexp.MustCompile(`\S*://\S*`)

// maxMessageRunes bounds the message shown for an unknown reason.
const maxMessageRunes = 160

// oneLineMessage is msg on one line, its addresses dropped, cut to
// maxMessageRunes runes.
func oneLineMessage(msg string) string {
	msg = strings.Join(strings.Fields(messageURL.ReplaceAllString(msg, "")), " ")
	if utf8.RuneCountInString(msg) <= maxMessageRunes {
		return msg
	}
	runes := []rune(msg)
	return strings.TrimSpace(string(runes[:maxMessageRunes])) + "…"
}
