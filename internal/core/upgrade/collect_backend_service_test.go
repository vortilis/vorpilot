// collect_backend_service_test.go: whether a pod is ready behind a backend's
// Service, from its EndpointSlices: ready, unset, serving while terminating,
// in the second slice of two, past one page; endpoints none ready without a
// pod list; no endpoints, with or without pods, or the pods unreadable; a
// webhook's Service headless, without its port, or ready on another port
// only; EndpointSlices refused or absent, judged by pods, said once; the
// healthy path's two requests. And the APIService's Available condition:
// True not followed, False reported whatever its Service (healthy, gone,
// unread, without a selector: the provider's on EKS), apart from an API
// without the condition on the same Service; the provider by platform;
// a message on one line without addresses.
package upgrade

import (
	"context"
	"errors"
	"io"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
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

// serviceCluster is ops/hook (selecting app=hook, port 443 https) with
// objects, and pods of app hook.
func serviceCluster(t *testing.T, pods int, objects ...runtime.Object) (Sources, *kubefake.Clientset, *metadatafake.FakeMetadataClient) {
	t.Helper()
	core := kubefake.NewClientset(append([]runtime.Object{selectingService("ops", "hook", "hook")}, objects...)...)
	scheme := runtime.NewScheme()
	require.NoError(t, metav1.AddMetaToScheme(scheme))
	var podObjects []runtime.Object
	for i := range pods {
		podObjects = append(podObjects, podOf("ops", "hook-"+string(rune('a'+i)), "hook"))
	}
	meta := metadatafake.NewSimpleMetadataClient(scheme, podObjects...)
	return Sources{Core: core, Metadata: meta}, core, meta
}

// hookVerdict is what a webhook calling port of ops/hook finds.
func hookVerdict(t *testing.T, src Sources, port int32) (BackendMissing, string) {
	t.Helper()
	state, ok := newBackendResolver(context.Background(), src).resolve("ops/hook")
	require.True(t, ok)
	return state.verdict(BackendValidating, port, PlatformKubernetes)
}

func TestFollow_Readiness(t *testing.T) {
	notReady := discoveryv1.EndpointConditions{Ready: ptr(false)}
	cases := []struct {
		name    string
		pods    int
		objects []runtime.Object
		want    BackendMissing
	}{
		{"a ready endpoint", 1, []runtime.Object{sliceOf("ops", "s1", "hook", "https", notReady, ready)}, MissingNone},
		{"ready unset reads as ready", 1, []runtime.Object{sliceOf("ops", "s1", "hook", "https", discoveryv1.EndpointConditions{})}, MissingNone},
		{"serving while terminating", 1, []runtime.Object{sliceOf("ops", "s1", "hook", "https",
			discoveryv1.EndpointConditions{Ready: ptr(false), Serving: ptr(true), Terminating: ptr(true)})}, MissingNone},
		{"terminating, not serving", 1, []runtime.Object{sliceOf("ops", "s1", "hook", "https",
			discoveryv1.EndpointConditions{Ready: ptr(false), Serving: ptr(false), Terminating: ptr(true)})}, MissingReady},
		{"ready only in the second slice (dual-stack)", 1, []runtime.Object{
			sliceOf("ops", "v4", "hook", "https", notReady), sliceOf("ops", "v6", "hook", "https", ready)}, MissingNone},
		{"endpoints, none ready", 0, []runtime.Object{sliceOf("ops", "s1", "hook", "https", notReady)}, MissingReady},
		{"no endpoints, pods", 1, nil, MissingReady},
		{"no endpoints, no pods", 0, nil, MissingPods},
		{"another Service's slice", 0, []runtime.Object{sliceOf("ops", "s1", "other", "https", ready)}, MissingPods},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src, _, meta := serviceCluster(t, tc.pods, tc.objects...)
			missing, _ := hookVerdict(t, src, 443)
			require.Equal(t, tc.want, missing)
			if tc.name == "endpoints, none ready" {
				require.Empty(t, meta.Actions(), "endpoints are pods: no pod list needed")
			}
		})
	}
}

// The healthy path costs what it did: a GET and one list.
func TestFollow_HealthyPathRequests(t *testing.T) {
	src, core, meta := serviceCluster(t, 1, sliceOf("ops", "s1", "hook", "https", ready))
	missing, _ := hookVerdict(t, src, 443)
	require.Equal(t, MissingNone, missing)
	var requests []string
	for _, action := range core.Actions() {
		requests = append(requests, action.GetVerb()+" "+action.GetResource().Resource)
	}
	require.Equal(t, []string{"get services", "list endpointslices"}, requests)
	require.Empty(t, meta.Actions())
}

// No endpoint and the pods unreadable: still nothing serves it.
func TestFollow_PodsUnreadable(t *testing.T) {
	src, _, meta := serviceCluster(t, 0)
	meta.PrependReactor("list", "pods", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "pods"}, "", errors.New("no"))
	})
	missing, _ := hookVerdict(t, src, 443)
	require.Equal(t, MissingReady, missing)
}

// More slices than one page: taken as served.
func TestFollow_PastOnePage(t *testing.T) {
	src, core, _ := serviceCluster(t, 0)
	core.PrependReactor("list", "endpointslices", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, &discoveryv1.EndpointSliceList{ListMeta: metav1.ListMeta{Continue: "more"}}, nil
	})
	missing, _ := hookVerdict(t, src, 443)
	require.Equal(t, MissingNone, missing)
}

func TestFollow_Ports(t *testing.T) {
	src, _, _ := serviceCluster(t, 1, sliceOf("ops", "s1", "hook", "https", ready))
	missing, why := hookVerdict(t, src, 8443)
	require.Equal(t, MissingUnreachable, missing)
	require.Equal(t, "the Service has no port 8443", why)

	src, _, _ = serviceCluster(t, 1, sliceOf("ops", "s1", "hook", "metrics", ready))
	missing, why = hookVerdict(t, src, 443)
	require.Equal(t, MissingUnreachable, missing, "ready, but not on the port the webhook calls")
	require.Equal(t, "no ready pod serves the Service's port 443", why)
	state, _ := newBackendResolver(context.Background(), src).resolve("ops/hook")
	missing, _ = state.verdict(BackendAPIService, 443, PlatformKubernetes)
	require.Equal(t, MissingNone, missing, "an APIService's port is the API server's to judge")

	headless := selectingService("ops", "hook", "hook")
	headless.Spec.ClusterIP = corev1.ClusterIPNone
	core := kubefake.NewClientset(headless, sliceOf("ops", "s1", "hook", "https", ready))
	src.Core = core
	missing, why = hookVerdict(t, src, 443)
	require.Equal(t, MissingUnreachable, missing)
	require.Equal(t, "the Service is headless", why)
	state, _ = newBackendResolver(context.Background(), src).resolve("ops/hook")
	for _, platform := range []Platform{PlatformK3s, PlatformRKE2} {
		missing, _ = state.verdict(BackendValidating, 443, platform)
		require.Equal(t, MissingNone, missing, "%s routes to endpoints: a headless Service works", platform)
	}
}

// EndpointSlices refused in a namespace: its Services judged by their pods,
// the slices asked once, the coverage saying it once; absent alike.
func TestFollow_NoSlices(t *testing.T) {
	for _, tc := range []struct {
		err  error
		note string
	}{
		{apierrors.NewForbidden(schema.GroupResource{Resource: "endpointslices"}, "", errors.New("no")),
			"No permission to list EndpointSlices: pods that are not ready count as serving."},
		{apierrors.NewNotFound(schema.GroupResource{Resource: "endpointslices"}, ""),
			"The cluster serves no EndpointSlices: pods that are not ready count as serving."},
	} {
		src, core, _ := serviceCluster(t, 1, selectingService("ops", "empty", "nobody"))
		asked := 0
		core.PrependReactor("list", "endpointslices", func(k8stesting.Action) (bool, runtime.Object, error) {
			asked++
			return true, nil, tc.err
		})
		resolver := newBackendResolver(context.Background(), src)
		hook, ok := resolver.resolve("ops/hook")
		require.True(t, ok)
		missing, _ := hook.verdict(BackendValidating, 443, PlatformKubernetes)
		require.Equal(t, MissingNone, missing, "a pod serves, ready or not")
		empty, ok := resolver.resolve("ops/empty")
		require.True(t, ok)
		require.Equal(t, MissingPods, empty.missing)
		require.Equal(t, 1, asked, "asked once per namespace")
		coverage := resolver.coverage(nil, true)
		require.Equal(t, CoveragePartial, coverage.State)
		require.Equal(t, tc.note, coverage.Note)
	}
}

// apiServicesWith is an APIService list of items.
func apiServicesWith(items ...string) RawGetter {
	return func(_ context.Context, path string, _ url.Values, _ string) (io.ReadCloser, error) {
		if path == apiServicesPath {
			return io.NopCloser(strings.NewReader(`{"items":[` + strings.Join(items, ",") + `]}`)), nil
		}
		return nil, apierrors.NewNotFound(schema.GroupResource{}, path)
	}
}

// apiService is an APIService through ops/hook; status is its Available
// condition's ("" none), labels and manager its metadata's.
func apiService(name, service, status, reason, message, labels, manager string) string {
	item := `{"metadata":{"name":"` + name + `"`
	if labels != "" {
		item += `,"labels":` + labels
	}
	if manager != "" {
		item += `,"managedFields":[{"manager":"` + manager + `"}]`
	}
	item += `},"spec":{"service":{"namespace":"ops","name":"` + service + `"}}`
	if status != "" {
		item += `,"status":{"conditions":[{"type":"Available","status":"` + status + `","reason":"` + reason + `","message":"` + message + `"}]}`
	}
	return item + "}"
}

func TestAPIServices_Available(t *testing.T) {
	src, core, _ := serviceCluster(t, 1, sliceOf("ops", "s1", "hook", "https", ready), selectingService("ops", "plain", ""))
	src.Raw = apiServicesWith(
		apiService("v1.ok.example.com", "gone", "True", "Passed", "", "", ""),
		apiService("v1.broken.example.com", "hook", "False", "FailedDiscoveryCheck", "failing or missing response from https://10.0.0.1:443/apis", "", ""),
		apiService("v2.broken.example.com", "hook", "False", "Mystery", "it\\nbroke at https://10.0.0.1:443/x", "", ""),
		apiService("v1.fine.example.com", "hook", "", "", "", "", ""),
		apiService("v1.plain.example.com", "plain", "False", "MissingEndpoints", "", "", ""),
	)
	unserved, outside, coverage := collectBackends(context.Background(), src, testServed(), PlatformKubernetes, nil, Options{}.withDefaults())
	require.Equal(t, CoverageChecked, coverage.State, coverage.Note)
	require.Equal(t, 2, coverage.Total, "ops/hook and ops/plain; the available API's Service not followed")
	require.Equal(t, 0, outside, "an unavailable API behind a Service without a selector is reported, not counted outside")
	for _, action := range core.Actions() {
		if get, isGet := action.(k8stesting.GetAction); isGet {
			require.NotEqual(t, "gone", get.GetName(), "the available API's Service was read")
		}
	}
	require.Len(t, unserved, 2, "not v1.fine: no condition, and its Service is healthy")
	hook := unserved[0]
	require.Equal(t, MissingUnreachable, hook.Missing)
	require.Equal(t, []string{"v1.broken.example.com", "v2.broken.example.com"}, hook.Names)
	require.Equal(t, []UnavailableAPI{
		{Name: "v1.broken.example.com", Reason: "FailedDiscoveryCheck"},
		{Name: "v2.broken.example.com", Reason: "Mystery", Message: "it broke at"},
	}, hook.Unavailable, "a known reason keeps no message; an unknown one on one line, without its address")
	require.False(t, unserved[1].Provider, "a Service without a selector is the provider's on EKS only")
}

// False is reported whatever its Service: gone, unread, or (on EKS) without
// a selector, then the provider's.
func TestAPIServices_UnavailableWhateverItsService(t *testing.T) {
	src, core, _ := serviceCluster(t, 1, selectingService("ops", "plain", ""))
	src.Raw = apiServicesWith(
		apiService("v1.gone.example.com", "gone", "False", "ServiceNotFound", "", "", ""),
		apiService("v1.hook.example.com", "hook", "False", "MissingEndpoints", "", "", ""),
		apiService("v1.metrics.eks.amazonaws.com", "plain", "False", "FailedDiscoveryCheck", "", "", ""),
	)
	core.PrependReactor("get", "services", func(action k8stesting.Action) (bool, runtime.Object, error) {
		if action.(k8stesting.GetAction).GetName() == "hook" {
			return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "services"}, "hook", errors.New("no"))
		}
		return false, nil, nil
	})
	unserved, _, _ := collectBackends(context.Background(), src, testServed(), PlatformEKS, nil, Options{}.withDefaults())
	got := map[string]BackendFacts{}
	for _, backend := range unserved {
		got[backend.Names[0]] = backend
	}
	require.Len(t, got, 3)
	require.Equal(t, MissingService, got["v1.gone.example.com"].Missing, "the Service's own reason says it better")
	require.Equal(t, MissingUnreachable, got["v1.hook.example.com"].Missing, "reported though its Service was not read")
	require.True(t, got["v1.metrics.eks.amazonaws.com"].Provider, "EKS serves an API behind a Service without a selector")
}

func TestProviderAPIService(t *testing.T) {
	item := func(labels map[string]string, manager string) *apiServiceItem {
		var i apiServiceItem
		i.Metadata.Labels = labels
		if manager != "" {
			i.Metadata.ManagedFields = append(i.Metadata.ManagedFields, managedField{Manager: manager})
		}
		return &i
	}
	reconcile := map[string]string{labelAddonManager: addonManagerReconcile}
	require.True(t, providerAPIService(item(reconcile, ""), PlatformGKE))
	require.True(t, providerAPIService(item(nil, managerGKEIngress), PlatformGKE))
	require.True(t, providerAPIService(item(map[string]string{labelAKSManagedBy: "aks"}, ""), PlatformAKS))
	require.True(t, providerAPIService(item(nil, "eks"), PlatformEKS))
	require.False(t, providerAPIService(item(reconcile, ""), PlatformKubernetes), "a copied manifest's label elsewhere")
	require.False(t, providerAPIService(item(reconcile, ""), PlatformEKS))
	require.False(t, providerAPIService(item(nil, "helm"), PlatformGKE))
}

// Ready pods whose slice lacks the port a webhook calls (no named targetPort
// on them): the port is the cause, not readiness; an APIService is served.
func TestFollow_ReadyWithoutThePort(t *testing.T) {
	portless := sliceOf("ops", "s1", "hook", "https", ready)
	portless.Ports = nil
	src, _, _ := serviceCluster(t, 1, portless)
	missing, why := hookVerdict(t, src, 443)
	require.Equal(t, MissingUnreachable, missing)
	require.Equal(t, "no ready pod serves the Service's port 443", why)
	state, _ := newBackendResolver(context.Background(), src).resolve("ops/hook")
	missing, _ = state.verdict(BackendAPIService, 443, PlatformKubernetes)
	require.Equal(t, MissingNone, missing)
}

// An unnamed Service port matches a slice port without a name; a port number
// twice (TCP and UDP) is the first's; an ExternalName Service is outside.
func TestFollow_PortNamesAndTypes(t *testing.T) {
	unnamed := selectingService("ops", "hook", "hook")
	unnamed.Spec.Ports = []corev1.ServicePort{{Port: 443}}
	slice := sliceOf("ops", "s1", "hook", "", ready)
	slice.Ports = []discoveryv1.EndpointPort{{}}
	src, _, _ := serviceCluster(t, 1)
	src.Core = kubefake.NewClientset(unnamed, slice)
	missing, _ := hookVerdict(t, src, 443)
	require.Equal(t, MissingNone, missing, "unnamed on both sides")

	twice := selectingService("ops", "hook", "hook")
	twice.Spec.Ports = []corev1.ServicePort{{Name: "https", Port: 443}, {Name: "quic", Port: 443, Protocol: corev1.ProtocolUDP}}
	src.Core = kubefake.NewClientset(twice, sliceOf("ops", "s1", "hook", "https", ready))
	missing, _ = hookVerdict(t, src, 443)
	require.Equal(t, MissingNone, missing, "the first port of the number, as the API server takes it")

	external := selectingService("ops", "hook", "hook")
	external.Spec.Type = corev1.ServiceTypeExternalName
	src.Core = kubefake.NewClientset(external)
	state, ok := newBackendResolver(context.Background(), src).resolve("ops/hook")
	require.True(t, ok)
	require.True(t, state.outside, "called at its name, not in the cluster")
}

// Judged by pods with the pods refused: not followed, so no finding from a
// refusal.
func TestFollow_FallbackPodsRefused(t *testing.T) {
	src, core, meta := serviceCluster(t, 0)
	core.PrependReactor("list", "endpointslices", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "endpointslices"}, "", errors.New("no"))
	})
	meta.PrependReactor("list", "pods", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "pods"}, "", errors.New("no"))
	})
	_, ok := newBackendResolver(context.Background(), src).resolve("ops/hook")
	require.False(t, ok)
}

// The EndpointSlices note comes once, however many namespaces refuse them.
func TestFollow_NoSlicesNoteOnce(t *testing.T) {
	src, core, _ := serviceCluster(t, 1, selectingService("other", "hook", "hook"))
	core.PrependReactor("list", "endpointslices", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "endpointslices"}, "", errors.New("no"))
	})
	resolver := newBackendResolver(context.Background(), src)
	resolver.resolve("ops/hook")
	resolver.resolve("other/hook")
	require.Equal(t, 1, strings.Count(resolver.coverage(nil, true).Note, "EndpointSlices"))
}

// An APIService judged by its condition is checked: its Service refused, the
// coverage is partial, not "no access". Unknown is followed as no condition.
func TestAPIServices_CoverageAndUnknown(t *testing.T) {
	src, core, _ := serviceCluster(t, 0)
	core.PrependReactor("get", "services", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "services"}, "", errors.New("no"))
	})
	src.Raw = apiServicesWith(apiService("v1.broken.example.com", "hook", "False", "MissingEndpoints", "", "", ""))
	unserved, _, coverage := collectBackends(context.Background(), src, testServed(), PlatformKubernetes, nil, Options{}.withDefaults())
	require.Len(t, unserved, 1)
	require.Equal(t, CoveragePartial, coverage.State, coverage.Note)

	src, _, _ = serviceCluster(t, 0)
	src.Raw = apiServicesWith(apiService("v1.unknown.example.com", "hook", "Unknown", "", "", "", ""))
	unserved, _, _ = collectBackends(context.Background(), src, testServed(), PlatformKubernetes, nil, Options{}.withDefaults())
	require.Len(t, unserved, 1)
	require.Equal(t, MissingPods, unserved[0].Missing, "Unknown: its Service followed")
	require.Empty(t, unserved[0].Unavailable)
}

// Available behind a Service without a selector: not followed, not counted
// outside; the provider by its labels whatever the condition.
func TestAPIServices_AvailableNotOutside(t *testing.T) {
	src, _, _ := serviceCluster(t, 0, selectingService("ops", "plain", ""))
	src.Raw = apiServicesWith(
		apiService("v1.plain.example.com", "plain", "True", "Passed", "", "", ""),
		apiService("v1.gke.example.com", "hook", "", "", "", `{"addonmanager.kubernetes.io/mode":"Reconcile"}`, ""),
	)
	unserved, outside, _ := collectBackends(context.Background(), src, testServed(), PlatformGKE, nil, Options{}.withDefaults())
	require.Equal(t, 0, outside)
	require.Len(t, unserved, 1)
	require.True(t, unserved[0].Provider, "the provider's without the condition too")
}

// A reason that is not one word is shown as a message: one line, no address.
func TestAPIServices_OddReason(t *testing.T) {
	item := apiServiceItem{}
	item.Metadata.Name = "v1.x.example.com"
	item.Status.Conditions = append(item.Status.Conditions, struct {
		Type    string `json:"type"`
		Status  string `json:"status"`
		Reason  string `json:"reason"`
		Message string `json:"message"`
	}{Type: "Available", Status: "False", Reason: "see https://10.0.0.1/x\nnow", Message: "broken"})
	_, why := item.availability()
	require.Equal(t, UnavailableAPI{Name: "v1.x.example.com", Message: "see now broken"}, why)
}

func TestOneLineMessage(t *testing.T) {
	require.Equal(t, "Get dial tcp: refused", oneLineMessage("Get https://10.0.0.1:443/apis/x:\n dial tcp:\trefused"))
	long := strings.Repeat("\u00e9", maxMessageRunes+10)
	got := oneLineMessage(long)
	require.Equal(t, strings.Repeat("\u00e9", maxMessageRunes)+"\u2026", got, "cut by runes, not bytes")
}
