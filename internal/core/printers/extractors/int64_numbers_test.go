// int64_numbers_test.go — objects from informers carry integers as
// int64 (runtime.DefaultUnstructuredConverter, the unstructured JSON decoder),
// JSON decoded into map[string]any as float64. Extractors asserted float64 and
// printed every port as 0. These tests feed typed objects converted the
// informer's way and pin that both shapes give the same cells.
package extractors

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	certificatesv1 "k8s.io/api/certificates/v1"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	flowcontrolv1 "k8s.io/api/flowcontrol/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"

	"vortilis.com/vorpilot/internal/core/printers"
)

func ptr[T any](v T) *T { return &v }

// informerShape is obj as an informer hands it over: integers as int64.
func informerShape(t *testing.T, obj runtime.Object) map[string]any {
	t.Helper()
	m, err := runtime.DefaultUnstructuredConverter.ToUnstructured(obj)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// jsonShape is obj decoded from JSON into a map: integers as float64.
func jsonShape(t *testing.T, obj runtime.Object) map[string]any {
	t.Helper()
	raw, err := json.Marshal(obj)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

type extractor interface {
	Extract(obj map[string]any) printers.ExtractionResult
}

func TestExtractors_IntegersFromInformersAreNotZero(t *testing.T) {
	meta := metav1.ObjectMeta{Name: "x", Namespace: "default"}
	cases := []struct {
		name      string
		extractor extractor
		obj       runtime.Object
		want      []string
	}{
		{"service ClusterIP", NewServiceExtractor(), &corev1.Service{ObjectMeta: meta, Spec: corev1.ServiceSpec{
			Type: corev1.ServiceTypeClusterIP,
			Ports: []corev1.ServicePort{
				{Port: 53, Protocol: corev1.ProtocolUDP}, {Port: 443, Protocol: corev1.ProtocolTCP},
			},
		}}, []string{"53/UDP,443/TCP"}},
		{"service NodePort", NewServiceExtractor(), &corev1.Service{ObjectMeta: meta, Spec: corev1.ServiceSpec{
			Type:  corev1.ServiceTypeNodePort,
			Ports: []corev1.ServicePort{{Port: 80, NodePort: 30080, Protocol: corev1.ProtocolTCP}},
		}}, []string{"80:30080/TCP"}},
		{"endpoints", NewEndpointsExtractor(), &corev1.Endpoints{ObjectMeta: meta, Subsets: []corev1.EndpointSubset{{
			Addresses: []corev1.EndpointAddress{{IP: "10.0.0.1"}},
			Ports:     []corev1.EndpointPort{{Port: 8443}},
		}}}, []string{"10.0.0.1:8443"}},
		{"endpointslice", NewEndpointSliceExtractor(), &discoveryv1.EndpointSlice{ObjectMeta: meta,
			AddressType: discoveryv1.AddressTypeIPv4,
			Ports:       []discoveryv1.EndpointPort{{Name: ptr("https"), Port: ptr(int32(6443))}},
		}, []string{"https/6443"}},
		// The backend port goes to the structured data, not a cell.
		{"ingress backend port", NewIngressExtractor(), &networkingv1.Ingress{ObjectMeta: meta, Spec: networkingv1.IngressSpec{
			DefaultBackend: &networkingv1.IngressBackend{Service: &networkingv1.IngressServiceBackend{
				Name: "web", Port: networkingv1.ServiceBackendPort{Number: 8080},
			}},
		}}, nil},
		{"pod exit code", NewPodExtractor(), &corev1.Pod{ObjectMeta: meta, Status: corev1.PodStatus{
			Phase: corev1.PodRunning,
			ContainerStatuses: []corev1.ContainerStatus{{Name: "app", State: corev1.ContainerState{
				Terminated: &corev1.ContainerStateTerminated{ExitCode: 137},
			}}},
		}}, []string{"ExitCode:137"}},
		{"pod signal", NewPodExtractor(), &corev1.Pod{ObjectMeta: meta, Status: corev1.PodStatus{
			Phase: corev1.PodRunning,
			ContainerStatuses: []corev1.ContainerStatus{{Name: "app", State: corev1.ContainerState{
				Terminated: &corev1.ContainerStateTerminated{ExitCode: 137, Signal: 9},
			}}},
		}}, []string{"Signal:9"}},
		{"pod failed init container", NewPodExtractor(), &corev1.Pod{ObjectMeta: meta,
			Spec: corev1.PodSpec{InitContainers: []corev1.Container{{Name: "init"}}},
			Status: corev1.PodStatus{
				Phase: corev1.PodPending,
				InitContainerStatuses: []corev1.ContainerStatus{{Name: "init", State: corev1.ContainerState{
					Terminated: &corev1.ContainerStateTerminated{ExitCode: 1},
				}}},
			}}, []string{"Init:ExitCode:1"}},
		{"csr expiration", NewCertificateSigningRequestExtractor(), &certificatesv1.CertificateSigningRequest{ObjectMeta: meta,
			Spec: certificatesv1.CertificateSigningRequestSpec{SignerName: "example.com/s", ExpirationSeconds: ptr(int32(3600))},
		}, []string{"1h0m0s"}},
		{"priority level", NewPriorityLevelConfigurationExtractor(), &flowcontrolv1.PriorityLevelConfiguration{ObjectMeta: meta,
			Spec: flowcontrolv1.PriorityLevelConfigurationSpec{
				Type: flowcontrolv1.PriorityLevelEnablementLimited,
				Limited: &flowcontrolv1.LimitedPriorityLevelConfiguration{
					NominalConcurrencyShares: ptr(int32(30)),
					LimitResponse: flowcontrolv1.LimitResponse{
						Type:    flowcontrolv1.LimitResponseTypeQueue,
						Queuing: &flowcontrolv1.QueuingConfiguration{Queues: 64, HandSize: 6, QueueLengthLimit: 50},
					},
				},
			},
		}, []string{"30", "64", "6", "50"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fromInformer := tc.extractor.Extract(informerShape(t, tc.obj))
			fromJSON := tc.extractor.Extract(jsonShape(t, tc.obj))
			if !reflect.DeepEqual(fromInformer.Cells, fromJSON.Cells) {
				t.Fatalf("int64 and float64 objects differ:\n int64:   %q\n float64: %q", fromInformer.Cells, fromJSON.Cells)
			}
			// Structured data may carry raw object parts in their own number
			// shape (a pod's status), so it is not compared whole; the Ingress
			// backend port is the number it computes.
			if tc.name == "ingress backend port" && !strings.Contains(fmt.Sprint(fromInformer.StructuredData), "8080") {
				t.Errorf("backend port 8080 missing from %v", fromInformer.StructuredData)
			}
			for _, want := range tc.want {
				if !slices.Contains(fromInformer.Cells, want) {
					t.Errorf("no cell %q in %q", want, fromInformer.Cells)
				}
			}
		})
	}
}
