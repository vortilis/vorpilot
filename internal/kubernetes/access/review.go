// Package access tells what a caller may read where, for a user whose
// permissions cover only some namespaces. Kubernetes has no
// "where may I" API, so a Scope asks the authorizer per namespace
// (SelfSubjectRulesReview), checks cluster-wide rights per resource
// (SelfSubjectAccessReview), and keeps the result for the subscriptions and
// enrichers that serve the caller from a NamespaceSetInformer.
//
// review.go: the authorization reviews and the reading of their rules.
package access

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"sort"
	"strings"

	authorizationv1 "k8s.io/api/authorization/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes"
)

// ruleSet is a namespace's resource rules from a SelfSubjectRulesReview.
type ruleSet []authorizationv1.ResourceRule

func contains(values []string, want string) bool {
	for _, value := range values {
		if value == want || value == "*" {
			return true
		}
	}
	return false
}

// allows reports whether some rule grants verb on every object of gvr — a rule
// limited to resourceNames grants no list/watch of the collection.
func (rules ruleSet) allows(gvr schema.GroupVersionResource, verb string) bool {
	for _, rule := range rules {
		if len(rule.ResourceNames) > 0 {
			continue
		}
		if contains(rule.APIGroups, gvr.Group) && contains(rule.Resources, gvr.Resource) && contains(rule.Verbs, verb) {
			return true
		}
	}
	return false
}

// readable reports list and watch — what an informer needs.
func (rules ruleSet) readable(gvr schema.GroupVersionResource) bool {
	return rules.allows(gvr, "list") && rules.allows(gvr, "watch")
}

// workloadKinds are the namespaced kinds a user who works in a namespace reads.
// A SelfSubjectRulesReview in any namespace also returns the caller's
// cluster-wide rules, so "may list something" would call every candidate —
// even one that does not exist — accessible for a user with, say, a cluster
// role on nodes or storage classes. Only namespaced kinds count.
var workloadKinds = []schema.GroupVersionResource{
	{Version: "v1", Resource: "pods"},
	{Version: "v1", Resource: "services"},
	{Version: "v1", Resource: "configmaps"},
	{Version: "v1", Resource: "secrets"},
	{Version: "v1", Resource: "persistentvolumeclaims"},
	{Version: "v1", Resource: "serviceaccounts"},
	{Version: "v1", Resource: "events"},
	{Group: "apps", Version: "v1", Resource: "deployments"},
	{Group: "apps", Version: "v1", Resource: "statefulsets"},
	{Group: "apps", Version: "v1", Resource: "daemonsets"},
	{Group: "apps", Version: "v1", Resource: "replicasets"},
	{Group: "batch", Version: "v1", Resource: "jobs"},
	{Group: "batch", Version: "v1", Resource: "cronjobs"},
	{Group: "networking.k8s.io", Version: "v1", Resource: "ingresses"},
	{Group: "networking.k8s.io", Version: "v1", Resource: "networkpolicies"},
}

// readsWorkloads reports whether the caller may list and watch at least one
// workload kind, from any binding.
func (rules ruleSet) readsWorkloads() bool {
	for _, gvr := range workloadKinds {
		if rules.readable(gvr) {
			return true
		}
	}
	return false
}

// worksIn reports whether the namespace is one the caller works in: it reads a
// workload kind there, or a binding in the namespace itself lets it list
// something — a rule the cluster-wide baseline does not have (a role on a CRD,
// say). baseline nil (unknown): the workload test alone.
func (rules ruleSet) worksIn(baseline map[string]struct{}) bool {
	if rules.readsWorkloads() {
		return true
	}
	if baseline == nil {
		return false
	}
	for _, rule := range rules {
		if len(rule.ResourceNames) > 0 || !contains(rule.Verbs, "list") || isSelfReview(rule) {
			continue
		}
		if _, clusterWide := baseline[ruleKey(rule)]; !clusterWide {
			return true
		}
	}
	return false
}

// isSelfReview: the self-reviews every authenticated user may create.
func isSelfReview(rule authorizationv1.ResourceRule) bool {
	return len(rule.APIGroups) == 1 && rule.APIGroups[0] == authorizationv1.GroupName
}

// keys indexes the rules by ruleKey.
func (rules ruleSet) keys() map[string]struct{} {
	out := make(map[string]struct{}, len(rules))
	for _, rule := range rules {
		out[ruleKey(rule)] = struct{}{}
	}
	return out
}

// ruleKey is a rule's identity independent of the order of its lists.
func ruleKey(rule authorizationv1.ResourceRule) string {
	part := func(values []string) string {
		sorted := append([]string(nil), values...)
		sort.Strings(sorted)
		return strings.Join(sorted, ",")
	}
	return part(rule.Verbs) + "|" + part(rule.APIGroups) + "|" + part(rule.Resources) + "|" + part(rule.ResourceNames)
}

// baselineNamespace names a namespace that does not exist, so its rules review
// returns only what cluster-wide bindings grant. Random per evaluation: a
// namespace by that name cannot have been made in advance.
func baselineNamespace() string {
	buf := make([]byte, 6)
	if _, err := rand.Read(buf); err != nil {
		return "vorp-access-baseline"
	}
	return "vorp-access-baseline-" + hex.EncodeToString(buf)
}

// rulesReview asks the authorizer which resource rules apply to the caller in
// namespace. incomplete means some authorizer (a webhook) could not enumerate
// its rules, so an absent rule is not proof of a refusal.
func rulesReview(ctx context.Context, client kubernetes.Interface, namespace string) (ruleSet, bool, error) {
	review, err := client.AuthorizationV1().SelfSubjectRulesReviews().Create(ctx, &authorizationv1.SelfSubjectRulesReview{
		Spec: authorizationv1.SelfSubjectRulesReviewSpec{Namespace: namespace},
	}, metav1.CreateOptions{})
	if err != nil {
		return nil, false, err
	}
	return ruleSet(review.Status.ResourceRules), review.Status.Incomplete, nil
}

// canReadAll asks whether the caller may list and watch gvr in namespace ("" =
// across the cluster) — the exact rights an informer needs.
func canReadAll(ctx context.Context, client kubernetes.Interface, namespace string, gvr schema.GroupVersionResource) (bool, error) {
	for _, verb := range []string{"list", "watch"} {
		review, err := client.AuthorizationV1().SelfSubjectAccessReviews().Create(ctx, &authorizationv1.SelfSubjectAccessReview{
			Spec: authorizationv1.SelfSubjectAccessReviewSpec{ResourceAttributes: &authorizationv1.ResourceAttributes{
				Namespace: namespace, Verb: verb, Group: gvr.Group, Version: gvr.Version, Resource: gvr.Resource,
			}},
		}, metav1.CreateOptions{})
		if err != nil {
			return false, err
		}
		if !review.Status.Allowed {
			return false, nil
		}
	}
	return true, nil
}
