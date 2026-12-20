// collect_backends_test.go: the Services webhooks, APIServices and
// conversions call, kept when nothing serves them (gone, selecting no pods,
// none ready) with what each webhook covers; an address and a Service
// without a selector are outside, counted; one Service behind Fail and Ignore
// webhooks is two backends; names and resources each once, past the bound
// counted; a refused list or Service costs only itself. Readiness, ports and
// the APIService condition: collect_backend_service_test.go.
package upgrade

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	admissionregistrationv1 "k8s.io/api/admissionregistration/v1"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	kubefake "k8s.io/client-go/kubernetes/fake"
	metadatafake "k8s.io/client-go/metadata/fake"
	k8stesting "k8s.io/client-go/testing"
)

func webhookService(namespace, name string) admissionregistrationv1.WebhookClientConfig {
	return admissionregistrationv1.WebhookClientConfig{Service: &admissionregistrationv1.ServiceReference{Namespace: namespace, Name: name}}
}

// selectingService selects app's pods (none: no selector), on port 443
// named https.
func selectingService(namespace, name, app string) *corev1.Service {
	service := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name}}
	service.Spec.Ports = []corev1.ServicePort{{Name: "https", Port: 443}}
	if app != "" {
		service.Spec.Selector = map[string]string{"app": app}
	}
	return service
}

// sliceOf is an EndpointSlice of service with one endpoint per conditions,
// for its port named port.
func sliceOf(namespace, name, service, port string, conditions ...discoveryv1.EndpointConditions) *discoveryv1.EndpointSlice {
	slice := &discoveryv1.EndpointSlice{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name, Labels: map[string]string{discoveryv1.LabelServiceName: service}},
		Ports:      []discoveryv1.EndpointPort{{Name: ptr(port)}},
	}
	for _, condition := range conditions {
		slice.Endpoints = append(slice.Endpoints, discoveryv1.Endpoint{Addresses: []string{"10.0.0.1"}, Conditions: condition})
	}
	return slice
}

// ready is a ready endpoint's conditions.
var ready = discoveryv1.EndpointConditions{Ready: ptr(true)}

// podOf is a pod of app.
func podOf(namespace, name, app string) *metav1.PartialObjectMetadata {
	return &metav1.PartialObjectMetadata{
		TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "Pod"},
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name, Labels: map[string]string{"app": app}},
	}
}

// rulesOn is one rule over group's resources.
func rulesOn(group string, resources ...string) []admissionregistrationv1.RuleWithOperations {
	return []admissionregistrationv1.RuleWithOperations{{
		Operations: []admissionregistrationv1.OperationType{admissionregistrationv1.Create, admissionregistrationv1.Update},
		Rule:       admissionregistrationv1.Rule{APIGroups: []string{group}, APIVersions: []string{"*"}, Resources: resources},
	}}
}

const apiServicesPage = `{"items":[
	{"metadata":{"name":"v1beta1.custom.metrics.k8s.io"},"spec":{"service":{"namespace":"monitoring","name":"adapter"}}},
	{"metadata":{"name":"v1beta1.external.metrics.k8s.io"},"spec":{"service":{"namespace":"keda","name":"metrics-api"}}},
	{"metadata":{"name":"v1.metrics.eks.amazonaws.com"},"spec":{"service":{"namespace":"kube-system","name":"eks-extension-metrics-api"}}},
	{"metadata":{"name":"v2.metrics.eks.amazonaws.com"},"spec":{"service":{"namespace":"kube-system","name":"eks-extension-metrics-api"}}},
	{"metadata":{"name":"v1.apps"},"spec":{}}]}`

func backendCluster(t *testing.T) Sources {
	t.Helper()
	ignore := admissionregistrationv1.Ignore
	core := kubefake.NewClientset(
		&admissionregistrationv1.ValidatingWebhookConfiguration{ObjectMeta: metav1.ObjectMeta{Name: "affinity-injector"},
			Webhooks: []admissionregistrationv1.ValidatingWebhook{{Name: "a.example.com", ClientConfig: webhookService("kube-system", "affinity"),
				Rules: rulesOn("", "pods")}}},
		&admissionregistrationv1.ValidatingWebhookConfiguration{ObjectMeta: metav1.ObjectMeta{Name: "pod-identity"},
			Webhooks: []admissionregistrationv1.ValidatingWebhook{{Name: "p.example.com", ClientConfig: admissionregistrationv1.WebhookClientConfig{URL: ptr("https://127.0.0.1:23443/mutate")}}}},
		&admissionregistrationv1.ValidatingWebhookConfiguration{ObjectMeta: metav1.ObjectMeta{Name: "capi-validating"},
			Webhooks: []admissionregistrationv1.ValidatingWebhook{
				{Name: "c1.example.com", ClientConfig: webhookService("capi-system", "capi-webhook-service"), Rules: rulesOn("cluster.x-k8s.io", "clusters", "machines")},
				{Name: "c2.example.com", ClientConfig: webhookService("capi-system", "capi-webhook-service"), Rules: rulesOn("cluster.x-k8s.io", "clusters", "machinesets")},
			}},
		&admissionregistrationv1.MutatingWebhookConfiguration{ObjectMeta: metav1.ObjectMeta{Name: "capi-mutating"},
			Webhooks: []admissionregistrationv1.MutatingWebhook{{Name: "cm.example.com", ClientConfig: webhookService("capi-system", "capi-webhook-service"),
				FailurePolicy: &ignore, Rules: rulesOn("cluster.x-k8s.io", "clusters")}}},
		selectingService("kube-system", "affinity", "affinity"),
		selectingService("monitoring", "adapter", "adapter"),
		selectingService("keda", "metrics-api", "keda"),
		selectingService("kube-system", "eks-extension-metrics-api", ""),
		selectingService("ops", "widget-webhook", "widgets"),
		sliceOf("kube-system", "affinity-abc", "affinity", "https", ready),
		sliceOf("monitoring", "adapter-abc", "adapter", "https", ready),
	)
	scheme := runtime.NewScheme()
	require.NoError(t, metav1.AddMetaToScheme(scheme))
	meta := metadatafake.NewSimpleMetadataClient(scheme,
		podOf("kube-system", "affinity-x", "affinity"),
		podOf("monitoring", "adapter-0", "adapter"),
	)
	raw := func(_ context.Context, path string, _ url.Values, _ string) (io.ReadCloser, error) {
		if path == apiServicesPath {
			return io.NopCloser(strings.NewReader(apiServicesPage)), nil
		}
		return nil, apierrors.NewNotFound(schema.GroupResource{}, path)
	}
	return Sources{Core: core, Metadata: meta, Raw: raw}
}

func ptr[T any](v T) *T { return &v }

// backendServed serves what the fixture's webhooks cover: pods, and Cluster
// API's clusters, machines and machinesets.
func backendServed() ServedAPIs {
	served := testServed()
	served.Groups["cluster.x-k8s.io"] = true
	for kind, resource := range map[string]string{"Cluster": "clusters", "Machine": "machines", "MachineSet": "machinesets"} {
		served.resources[schema.GroupVersionKind{Group: "cluster.x-k8s.io", Version: "v1beta1", Kind: kind}] = servedResource{name: resource}
	}
	return served
}

func TestCollectBackends(t *testing.T) {
	conversions := []ConversionFacts{
		{CRD: "clusters.cluster.x-k8s.io", Service: "capi-system/capi-webhook-service"},
		{CRD: "widgets.example.com", Service: "ops/widget-webhook"},
		{CRD: "gadgets.example.com"},
	}
	unserved, outside, coverage := collectBackends(context.Background(), backendCluster(t), backendServed(), PlatformKubernetes, conversions, Options{}.withDefaults())
	require.Equal(t, CoverageChecked, coverage.State, coverage.Note)
	require.Equal(t, 6, coverage.Total, "each Service followed once")
	require.Equal(t, 4, outside, "pod-identity calls an address, the two APIs of EKS's selector-less Service, gadgets converts by address")

	var got []string
	for _, backend := range unserved {
		got = append(got, fmt.Sprintf("%s %s %v %s %v", backend.Kind, backend.Service, backend.FailClosed, backend.Missing, backend.Names))
	}
	require.Equal(t, []string{
		"validating-webhook capi-system/capi-webhook-service true service [capi-validating]",
		"mutating-webhook capi-system/capi-webhook-service false service [capi-mutating]",
		"api-service keda/metrics-api false pods [v1beta1.external.metrics.k8s.io]",
		"conversion capi-system/capi-webhook-service false service [clusters.cluster.x-k8s.io]",
		"conversion ops/widget-webhook false pods [widgets.example.com]",
	}, got, "not what pods serve; an unset failure policy is Fail; a configuration once for its two webhooks")
	require.Equal(t, []string{"clusters.cluster.x-k8s.io", "machines.cluster.x-k8s.io", "machinesets.cluster.x-k8s.io"}, unserved[0].Covers,
		"the configuration's webhooks together, each resource once")

	_, _, coverage = collectBackends(context.Background(), backendCluster(t), testServed(), PlatformKubernetes, conversions, Options{}.withDefaults())
	unserved, _, _ = collectBackends(context.Background(), backendCluster(t), testServed(), PlatformKubernetes, conversions, Options{}.withDefaults())
	require.Empty(t, unserved[0].Covers, "Cluster API's CRDs gone: the rules match nothing")
	require.Equal(t, CoverageChecked, coverage.State)
}

// What a webhook covers and what calls a backend, each once; past the bound
// counted.
func TestBackendSet(t *testing.T) {
	served := testServed()
	served.resources[schema.GroupVersionKind{Group: "example.com", Version: "v1", Kind: "Widget"}] = servedResource{name: "widgets"}
	set := newBackendSet(served, PlatformKubernetes)
	widgets := rulesOn("example.com", "widgets", "widgets/status", "gadgets")
	set.addHook(BackendValidating, "w", webhookService("ops", "w"), nil, widgets)
	set.addHook(BackendValidating, "w", webhookService("ops", "w"), nil, widgets) // a second webhook of the configuration
	backend := set.byKey[set.order[0]]
	require.Equal(t, []string{"w"}, backend.Names)
	require.Equal(t, []string{"widgets.example.com", "widgets.example.com/status"}, backend.Covers, "not gadgets: not served")
	ignore := admissionregistrationv1.Ignore
	set.addHook(BackendValidating, "x", webhookService("ops", "w"), &ignore, widgets)
	require.Len(t, set.order, 2, "Fail and Ignore apart")

	key := backendKey{kind: BackendConversion, service: "ops/c", port: defaultServicePort}
	for i := range maxObjects + 2 {
		set.add(key, fmt.Sprintf("c%d.example.com", i))
	}
	set.add(key, "c0.example.com")
	set.add(key, fmt.Sprintf("c%d.example.com", maxObjects))
	conversions := set.byKey[key]
	require.Len(t, conversions.Names, maxObjects)
	require.Equal(t, 2, conversions.MoreNames, "each name once, listed or counted")
}

func TestResourceText(t *testing.T) {
	for _, tc := range []struct{ group, resource, want string }{
		{"", "pods", "pods"},
		{"", "pods/exec", "pods/exec"},
		{"apps", "deployments", "deployments.apps"},
		{"apps", "deployments/scale", "deployments.apps/scale"},
		{"*", "*", "every resource"},
		{"*", "pods", "pods of every group"},
		{"", "*", "every core resource"},
		{"example.com", "*/*", "every resource of example.com"},
		{"apps", "*/status", "status of every resource of apps"},
		{"*", "*/scale", "scale of every resource"},
	} {
		require.Equal(t, tc.want, resourceText(tc.group, tc.resource), tc)
	}
}

func TestServesResource(t *testing.T) {
	served := backendServed()
	require.True(t, served.servesResource("", "pods/exec"))
	require.True(t, served.servesResource("cluster.x-k8s.io", "*"))
	require.True(t, served.servesResource("*", "anything"))
	require.False(t, served.servesResource("cluster.x-k8s.io", "machinepools"))
	require.False(t, served.servesResource("example.com", "*"))
	served.Failed[schema.GroupVersion{Group: "example.com", Version: "v1"}] = true
	require.True(t, served.servesResource("example.com", "widgets"), "discovery failed: may be served")
}

// One list refused: the other still read, and what was read is not "no
// access"; nothing read at all is.
func TestCollectBackends_Coverage(t *testing.T) {
	src := backendCluster(t)
	core := src.Core.(*kubefake.Clientset)
	core.PrependReactor("list", "validatingwebhookconfigurations", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "validatingwebhookconfigurations"}, "", errors.New("no"))
	})
	unserved, _, coverage := collectBackends(context.Background(), src, backendServed(), PlatformKubernetes, nil, Options{}.withDefaults())
	require.Equal(t, CoveragePartial, coverage.State)
	require.Contains(t, coverage.Note, "No permission to list validating webhook configurations.")
	require.Len(t, unserved, 2, "the mutating list still read: capi-mutating; keda's API")

	core.PrependReactor("list", "mutatingwebhookconfigurations", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "mutatingwebhookconfigurations"}, "", errors.New("no"))
	})
	src.Raw = func(context.Context, string, url.Values, string) (io.ReadCloser, error) {
		return io.NopCloser(strings.NewReader(`{"items":[{"metadata":{"name":"v1.apps"},"spec":{}}]}`)), nil
	}
	_, _, coverage = collectBackends(context.Background(), src, backendServed(), PlatformKubernetes, nil, Options{}.withDefaults())
	require.Equal(t, CoveragePartial, coverage.State, "the APIServices were read, with nothing to follow")

	src.Raw = func(context.Context, string, url.Values, string) (io.ReadCloser, error) {
		return nil, apierrors.NewForbidden(schema.GroupResource{Resource: "apiservices"}, "", errors.New("no"))
	}
	_, _, coverage = collectBackends(context.Background(), src, backendServed(), PlatformKubernetes, nil, Options{}.withDefaults())
	require.Equal(t, CoverageNoAccess, coverage.State, "nothing read")

	src.Raw = func(context.Context, string, url.Values, string) (io.ReadCloser, error) {
		return io.NopCloser(strings.NewReader(`{"items":`)), nil
	}
	_, _, coverage = collectBackends(context.Background(), src, backendServed(), PlatformKubernetes, nil, Options{}.withDefaults())
	require.Contains(t, coverage.Note, "Could not list APIServices")

	src.Raw = func(_ context.Context, path string, _ url.Values, _ string) (io.ReadCloser, error) {
		return nil, apierrors.NewNotFound(schema.GroupResource{}, path)
	}
	_, _, coverage = collectBackends(context.Background(), src, backendServed(), PlatformKubernetes, nil, Options{}.withDefaults())
	require.NotContains(t, coverage.Note, "APIServices", "no aggregation layer: nothing to read, not a failure")
}

// A list past the object limit, and Services past the bound, are said.
func TestCollectBackends_Bounds(t *testing.T) {
	set := newBackendSet(testServed(), PlatformKubernetes)
	pages := 0
	err := listPages(Options{ObjectLimit: 2, PageSize: 1}, set, func(metav1.ListOptions) (string, int, error) {
		pages++
		return "next", 1, nil
	})
	require.NoError(t, err)
	require.Equal(t, 2, pages, "stopped at the object limit")
	require.True(t, set.truncated)
	_, _, coverage := set.follow(context.Background(), Sources{}, nil, true)
	require.Equal(t, CoveragePartial, coverage.State)
	require.Equal(t, "Too many webhook configurations to read them all.", coverage.Note)

	resolver := newBackendResolver(context.Background(), Sources{})
	for i := range maxBackendServices {
		resolver.cache[fmt.Sprintf("ns/s%d", i)] = serviceState{}
	}
	_, ok := resolver.resolve("ns/one-more")
	require.False(t, ok)
	coverage = resolver.coverage(nil, true)
	require.Equal(t, CoveragePartial, coverage.State)
	require.Equal(t, "Only the first 200 Services were followed.", coverage.Note)
}

func TestCollectBackends_RefusalsCostThemselves(t *testing.T) {
	src := backendCluster(t)
	src.Core.(*kubefake.Clientset).PrependReactor("get", "services", func(action k8stesting.Action) (bool, runtime.Object, error) {
		if action.(k8stesting.GetAction).GetNamespace() == "keda" {
			return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "services"}, "metrics-api", errors.New("no"))
		}
		return false, nil, nil
	})
	unserved, _, coverage := collectBackends(context.Background(), src, backendServed(), PlatformKubernetes, nil, Options{}.withDefaults())
	require.Equal(t, CoveragePartial, coverage.State)
	require.Equal(t, "1 Service was not followed: no permission to follow the Service keda/metrics-api.", coverage.Note)
	require.Len(t, unserved, 2, "the capi Service's two backends")
}
