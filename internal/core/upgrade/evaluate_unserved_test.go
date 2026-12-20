// evaluate_unserved_test.go: what nothing serves, one Warning per namespace
// of the Services, whatever the target — what is gone, what is broken now,
// what to delete, the objects; webhooks that break nothing (skipped, or
// matching nothing served) counted in the coverage; names past the bound
// counted. Services with no pod ready or failing the API server's calls: fix
// first, the API server's reasons in words, the provider's APIs never
// advised for deletion.
package upgrade

import (
	"testing"

	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

func TestUnserved_Findings(t *testing.T) {
	facts := testFacts(t, "v1.34.2-gke.100", PlatformGKE)
	capi := "capi-system/capi-webhook-service"
	clusters := []string{"clusters.cluster.x-k8s.io", "machines.cluster.x-k8s.io"}
	facts.Unserved = []BackendFacts{
		{Kind: BackendValidating, Names: []string{"capi-validating"}, Service: capi, FailClosed: true, Covers: clusters, Missing: MissingService},
		{Kind: BackendMutating, Names: []string{"capi-mutating"}, Service: capi, Covers: clusters, Missing: MissingService},
		{Kind: BackendConversion, Names: clusters, Service: capi, Missing: MissingService},
		{Kind: BackendConversion, Names: []string{"tenants.minio.min.io"}, MoreNames: 2, Service: "minio/operator", Missing: MissingService},
		{Kind: BackendAPIService, Names: []string{"v1beta1.custom.metrics.k8s.io"}, Service: "monitoring/adapter", Missing: MissingPods},
		{Kind: BackendMutating, Names: []string{"ops-hook"}, Service: "ops/hook", Covers: []string{"pods"}, Missing: MissingPods},
	}
	facts.OutsideBackends = 2
	report := Evaluate(facts, testSupport(t), testNow)
	got := findings(report, CheckUnservedBackends)
	require.Len(t, got, 3, "not ops: its webhook is only skipped")

	capiFinding := got[0]
	require.Equal(t, SeverityWarning, capiFinding.Severity)
	require.Equal(t, TimingBeforeControlPlane, capiFinding.Timing)
	require.True(t, capiFinding.Step.IsZero(), "whatever the target")
	require.Equal(t, "Nothing in capi-system serves 2 webhook configurations and 2 CRD conversions", capiFinding.Title)
	require.Equal(t, "The Service capi-system/capi-webhook-service does not exist. "+
		"Changes to clusters.cluster.x-k8s.io and machines.cluster.x-k8s.io fail now: the webhooks that cover them fail closed. "+
		"Objects of the converted CRDs cannot be read or written in other versions now.", capiFinding.Detail)
	require.Equal(t, "If what served them was removed, delete the webhook configurations, and the CRDs whose objects are no longer needed: "+
		"deleting a CRD deletes its objects. If it should still run, restore it.", capiFinding.Action)
	require.Equal(t, []string{
		"Validating webhooks of capi-validating call capi-system/capi-webhook-service and fail closed on clusters.cluster.x-k8s.io and machines.cluster.x-k8s.io.",
		"Mutating webhooks of capi-mutating call capi-system/capi-webhook-service and are skipped (clusters.cluster.x-k8s.io and machines.cluster.x-k8s.io).",
		"The CRDs clusters.cluster.x-k8s.io and machines.cluster.x-k8s.io convert their versions through capi-system/capi-webhook-service.",
	}, capiFinding.Evidence)
	var objects []string
	for _, ref := range capiFinding.Objects {
		require.Empty(t, ref.Namespace)
		objects = append(objects, ref.Kind+" "+ref.Name)
	}
	require.Equal(t, []string{
		"ValidatingWebhookConfiguration capi-validating", "MutatingWebhookConfiguration capi-mutating",
		"CustomResourceDefinition clusters.cluster.x-k8s.io", "CustomResourceDefinition machines.cluster.x-k8s.io",
	}, objects)

	minio := got[1]
	require.Equal(t, "Nothing in minio serves 3 CRD conversions", minio.Title, "names past the bound counted")
	require.Equal(t, 2, minio.MoreObjects)
	require.Equal(t, "If what served them was removed, delete the CRDs whose objects are no longer needed: deleting a CRD deletes its objects. "+
		"If it should still run, restore it.", minio.Action)

	adapter := got[2]
	require.Equal(t, "Nothing in monitoring serves 1 API", adapter.Title)
	require.Equal(t, "No pods run behind the Service monitoring/adapter. API discovery is incomplete and namespaces cannot be deleted now.", adapter.Detail)
	require.Equal(t, "If what served them was removed, delete the APIService. If it should still run, restore it.", adapter.Action)
	require.Equal(t, []string{"The API v1beta1.custom.metrics.k8s.io is served through monitoring/adapter."}, adapter.Evidence)

	coverage := coverageFor(t, report, CheckUnservedBackends)
	require.Equal(t, CoverageChecked, coverage.State)
	require.Equal(t, "1 webhook configuration nothing serves breaks nothing: skipped when unreachable, or covering nothing the cluster serves. "+
		"2 webhook configurations, APIs or conversions are served from outside the cluster, not followed.", coverage.Note)
}

// Every kind in one namespace; objects linked by their resource types; a
// fail-closed webhook matching nothing the cluster serves breaks nothing,
// alone; a configuration in a finding is not counted as harmless too.
func TestUnserved_KindsTogether(t *testing.T) {
	facts := testFacts(t, "v1.34.2-gke.100", PlatformGKE)
	for gvk, resource := range map[schema.GroupVersionKind]string{
		validatingWebhookGVK: "validatingwebhookconfigurations", mutatingWebhookGVK: "mutatingwebhookconfigurations",
		crdGVK: "customresourcedefinitions", apiServiceGVK: "apiservices",
	} {
		facts.Served.Kinds[gvk] = resourceKey(gvk.Group, resource)
	}
	facts.Unserved = []BackendFacts{
		{Kind: BackendValidating, Names: []string{"w"}, Service: "ops/w", FailClosed: true, Covers: []string{"pods"}, Missing: MissingService},
		{Kind: BackendAPIService, Names: []string{"v1.a.example.com", "v1.b.example.com"}, Service: "ops/w", Missing: MissingService},
		{Kind: BackendConversion, Names: []string{"widgets.example.com"}, Service: "ops/w", Missing: MissingService},
		{Kind: BackendValidating, Names: []string{"w"}, Service: "left/w", Missing: MissingService, Covers: []string{"pods"}},
		{Kind: BackendValidating, Names: []string{"gone-crds"}, Service: "old/w", FailClosed: true, Missing: MissingService},
	}
	report := Evaluate(facts, testSupport(t), testNow)
	got := findings(report, CheckUnservedBackends)
	require.Len(t, got, 1, "not old: its webhook matches nothing the cluster serves")
	ops := got[0]
	require.Equal(t, "Nothing in ops serves 1 webhook configuration, 2 APIs and 1 CRD conversion", ops.Title)
	require.Equal(t, "If what served them was removed, delete the webhook configuration and the APIServices, and the CRD if its objects "+
		"are no longer needed: deleting a CRD deletes its objects. If it should still run, restore it.", ops.Action)
	require.Equal(t, []string{
		"Validating webhooks of w call ops/w and fail closed on pods.",
		"The APIs v1.a.example.com and v1.b.example.com are served through ops/w.",
		"The CRD widgets.example.com converts its versions through ops/w.",
	}, ops.Evidence)
	require.Equal(t, "admissionregistration.k8s.io.validatingwebhookconfigurations", ops.Objects[0].ResourceType)
	require.Equal(t, "apiextensions.k8s.io.customresourcedefinitions", ops.Objects[3].ResourceType)
	require.Equal(t, "1 webhook configuration nothing serves breaks nothing: skipped when unreachable, or covering nothing the cluster serves.",
		coverageFor(t, report, CheckUnservedBackends).Note, "old's gone-crds; w is in the finding, not counted again")

	facts.BackendsCoverage = Coverage{}
	facts.CRDsCoverage = Coverage{State: CoveragePartial}
	facts.Unserved = nil
	require.Equal(t, "The check did not run.", coverageFor(t, Evaluate(facts, testSupport(t), testNow), CheckUnservedBackends).Note,
		"no word on the CRDs for a check that did not run")
}

// Two Services of one namespace, one gone and one without pods; CRDs not
// read whole: the coverage is partial.
func TestUnserved_ServicesAndCoverage(t *testing.T) {
	facts := testFacts(t, "v1.34.2-gke.100", PlatformGKE)
	facts.Unserved = []BackendFacts{
		{Kind: BackendValidating, Names: []string{"a"}, Service: "ops/a", FailClosed: true, Covers: []string{"pods"}, Missing: MissingService},
		{Kind: BackendValidating, Names: []string{"b"}, Service: "ops/b", FailClosed: true, Covers: []string{"pods", "services"}, Missing: MissingPods},
		{Kind: BackendValidating, Names: []string{"c"}, Service: "ops/c", FailClosed: true, Missing: MissingService},
	}
	facts.CRDsCoverage = Coverage{State: CoveragePartial}
	report := Evaluate(facts, testSupport(t), testNow)
	got := findings(report, CheckUnservedBackends)
	require.Len(t, got, 1)
	require.Equal(t, "Nothing in ops serves 3 webhook configurations", got[0].Title)
	require.Equal(t, "The Services ops/a and ops/c do not exist. No pods run behind the Service ops/b. "+
		"Changes to pods and services fail now: the webhooks that cover them fail closed.", got[0].Detail)
	require.Equal(t, "Validating webhooks of c call ops/c and cover nothing the cluster serves.", got[0].Evidence[2])

	coverage := coverageFor(t, report, CheckUnservedBackends)
	require.Equal(t, CoveragePartial, coverage.State)
	require.Equal(t, "Not every CRD was read: conversion webhooks may be missing.", coverage.Note)
}

// Services that run but do not serve: fix first, then delete; the API
// server's reasons in words, an unknown one as it came, past three counted;
// why a conversion cannot be called; a skipped webhook with no pod ready
// breaks nothing.
func TestUnserved_NotReadyAndFailing(t *testing.T) {
	facts := testFacts(t, "v1.34.2-gke.100", PlatformGKE)
	facts.Unserved = []BackendFacts{
		{Kind: BackendValidating, Names: []string{"a-hook"}, Service: "ops/a", FailClosed: true, Covers: []string{"pods"}, Missing: MissingReady},
		{Kind: BackendAPIService, Names: []string{"v1.x.example.com", "v1.y.example.com", "v1.z.example.com", "v1.w.example.com"},
			Service: "ops/b", Missing: MissingUnreachable, Unavailable: []UnavailableAPI{
				{Name: "v1.x.example.com", Reason: "FailedDiscoveryCheck"},
				{Name: "v1.y.example.com", Reason: "Mystery", Message: "it broke"},
				{Name: "v1.z.example.com", Reason: "MissingEndpoints"},
				{Name: "v1.w.example.com", Reason: "ServicePortError"},
			}},
		{Kind: BackendConversion, Names: []string{"widgets.example.com"}, Service: "ops/c", Missing: MissingUnreachable, Unreachable: "the Service is headless"},
		{Kind: BackendMutating, Names: []string{"skipped"}, Service: "quiet/s", Covers: []string{"pods"}, Missing: MissingReady},
	}
	report := Evaluate(facts, testSupport(t), testNow)
	got := findings(report, CheckUnservedBackends)
	require.Len(t, got, 1, "not quiet: its webhook is only skipped")
	ops := got[0]
	require.Equal(t, "Nothing in ops serves 1 webhook configuration, 4 APIs and 1 CRD conversion", ops.Title)
	require.Equal(t, "No pod behind the Service ops/a is ready. Calls from the API server to the Services ops/b and ops/c fail. "+
		"Changes to pods fail now: the webhooks that cover them fail closed. "+
		"API discovery is incomplete and namespaces cannot be deleted now. "+
		"Objects of the converted CRDs cannot be read or written in other versions now.", ops.Detail)
	require.Equal(t, "Fix what serves them: the evidence says what the API server sees. Otherwise delete the webhook configuration "+
		"and the APIServices, and the CRD if its objects are no longer needed: deleting a CRD deletes its objects.", ops.Action)
	require.Equal(t, []string{
		"Validating webhooks of a-hook call ops/a and fail closed on pods.",
		"The APIs v1.x.example.com (its discovery request failed), v1.y.example.com (Mystery: it broke), " +
			"v1.z.example.com (no ready pod is behind its Service) and 1 more are served through ops/b; " +
			"the API server reports them unavailable.",
		"The CRD widgets.example.com converts its versions through ops/c. The API server cannot call it: the Service is headless.",
	}, ops.Evidence)
	require.Equal(t, "1 webhook configuration nothing serves breaks nothing: skipped when unreachable, or covering nothing the cluster serves.",
		coverageFor(t, report, CheckUnservedBackends).Note)
}

// The action answers the causes it has: not ready only (no word from the API
// server, so the evidence is not pointed to), and gone beside not ready.
func TestUnserved_ActionCauses(t *testing.T) {
	facts := testFacts(t, "v1.34.2-gke.100", PlatformGKE)
	hook := BackendFacts{Kind: BackendValidating, Names: []string{"a"}, Service: "ops/a", FailClosed: true, Covers: []string{"pods"}, Missing: MissingReady}
	facts.Unserved = []BackendFacts{hook}
	got := findings(Evaluate(facts, testSupport(t), testNow), CheckUnservedBackends)
	require.Equal(t, "Fix what serves them. Otherwise delete the webhook configuration.", got[0].Action)

	gone := BackendFacts{Kind: BackendValidating, Names: []string{"b"}, Service: "ops/b", FailClosed: true, Covers: []string{"pods"}, Missing: MissingService}
	facts.Unserved = []BackendFacts{hook, gone}
	got = findings(Evaluate(facts, testSupport(t), testNow), CheckUnservedBackends)
	require.Equal(t, "Restore or fix what serves them. Otherwise delete the webhook configurations.", got[0].Action)
}

// The provider's APIs are its to check: never advised for deletion, alone or
// beside what is.
func TestUnserved_ProviderAPIs(t *testing.T) {
	facts := testFacts(t, "v1.34.2-eks-1", PlatformEKS)
	facts.Unserved = []BackendFacts{
		{Kind: BackendAPIService, Names: []string{"v1.metrics.eks.amazonaws.com"}, Service: "kube-system/eks-extension-metrics-api",
			Missing: MissingUnreachable, Provider: true, Unavailable: []UnavailableAPI{{Name: "v1.metrics.eks.amazonaws.com", Reason: "FailedDiscoveryCheck"}}},
		{Kind: BackendAPIService, Names: []string{"v1beta1.metrics.k8s.io"}, Service: "monitoring/metrics", Missing: MissingUnreachable,
			Unavailable: []UnavailableAPI{{Name: "v1beta1.metrics.k8s.io", Reason: "MissingEndpoints"}}},
		{Kind: BackendAPIService, Names: []string{"v1.eks.example.com"}, Service: "monitoring/eks", Missing: MissingUnreachable, Provider: true,
			Unavailable: []UnavailableAPI{{Name: "v1.eks.example.com"}}},
	}
	got := findings(Evaluate(facts, testSupport(t), testNow), CheckUnservedBackends)
	require.Len(t, got, 2)
	require.Equal(t, "The cloud provider manages the API: check the add-on's state.", got[0].Action)
	require.Equal(t, []string{"The API v1.metrics.eks.amazonaws.com is served through kube-system/eks-extension-metrics-api; " +
		"the API server reports: its discovery request failed."}, got[0].Evidence)
	require.Equal(t, "Fix what serves them: the evidence says what the API server sees. Otherwise delete the APIService. "+
		"The cloud provider manages the API: check the add-on's state.", got[1].Action, "only the other API is advised for deletion")
	require.Contains(t, got[1].Evidence[1], "the API server reports: unavailable.")
}
