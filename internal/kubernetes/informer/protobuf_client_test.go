// protobuf_client_test.go — a built-in type is read in protobuf and
// reaches the reflector as the same Unstructured the JSON path gives; a format
// failure switches to JSON; watch ERROR events keep their Status.
package informer

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/runtime/serializer/streaming"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	restfake "k8s.io/client-go/rest/fake"
	restwatch "k8s.io/client-go/rest/watch"
)

// jsonStub stands in for the dynamic client and counts the calls it serves.
type jsonStub struct{ lists, watches atomic.Int32 }

func (s *jsonStub) List(context.Context, metav1.ListOptions) (runtime.Object, error) {
	s.lists.Add(1)
	return &unstructured.UnstructuredList{Object: map[string]interface{}{"kind": "PodList"}}, nil
}

func (s *jsonStub) Watch(context.Context, metav1.ListOptions) (watch.Interface, error) {
	s.watches.Add(1)
	return watch.NewEmptyWatch(), nil
}

func protobufBody(t *testing.T, obj runtime.Object) []byte {
	t.Helper()
	info, ok := runtime.SerializerInfoForMediaType(scheme.Codecs.SupportedMediaTypes(), protobufContentType)
	if !ok {
		t.Fatal("no protobuf serializer")
	}
	body, err := runtime.Encode(scheme.Codecs.EncoderForVersion(info.Serializer, corev1.SchemeGroupVersion), obj)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	return body
}

func protobufWatchBody(t *testing.T, events ...watch.Event) []byte {
	t.Helper()
	info, _ := runtime.SerializerInfoForMediaType(scheme.Codecs.SupportedMediaTypes(), protobufContentType)
	var buf bytes.Buffer
	encoder := restwatch.NewEncoder(
		streaming.NewEncoder(info.StreamSerializer.Framer.NewFrameWriter(&buf), info.StreamSerializer.Serializer),
		scheme.Codecs.EncoderForVersion(info.Serializer, corev1.SchemeGroupVersion),
	)
	for i := range events {
		if err := encoder.Encode(&events[i]); err != nil {
			t.Fatalf("encode watch event: %v", err)
		}
	}
	return buf.Bytes()
}

func response(status int, contentType string, body []byte) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{contentType}},
		Body:       io.NopCloser(bytes.NewReader(body)),
	}
}

func testProtobufClient(serve func(*http.Request) (*http.Response, error)) (*protobufClient, *jsonStub, *atomic.Int32) {
	stub, calls := &jsonStub{}, &atomic.Int32{}
	var refused atomic.Bool
	rest := &restfake.RESTClient{
		NegotiatedSerializer: scheme.Codecs.WithoutConversion(),
		GroupVersion:         corev1.SchemeGroupVersion,
		VersionedAPIPath:     "/api/v1",
		Client: restfake.CreateHTTPClient(func(req *http.Request) (*http.Response, error) {
			calls.Add(1)
			return serve(req)
		}),
	}
	return &protobufClient{
		rest: rest, gv: corev1.SchemeGroupVersion, resource: "pods", json: stub,
		refused: refused.Load, refuse: func(string, error) { refused.Store(true) },
	}, stub, calls
}

func testPod(name string) *corev1.Pod {
	return &corev1.Pod{ObjectMeta: metav1.ObjectMeta{
		Name: name, Namespace: "default", ResourceVersion: "7", Labels: map[string]string{"app": "a"},
		ManagedFields: []metav1.ManagedFieldsEntry{{Manager: "kubectl", Operation: metav1.ManagedFieldsOperationApply}},
	}, Spec: corev1.PodSpec{NodeName: "node-1"}}
}

func TestProtobufList_ConvertsToUnstructured(t *testing.T) {
	list := &corev1.PodList{ListMeta: metav1.ListMeta{ResourceVersion: "42", Continue: "next"}, Items: []corev1.Pod{*testPod("a"), *testPod("b")}}
	client, stub, _ := testProtobufClient(func(*http.Request) (*http.Response, error) {
		return response(http.StatusOK, protobufContentType, protobufBody(t, list)), nil
	})

	obj, err := client.List(context.Background(), metav1.ListOptions{Limit: 500})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	got := obj.(*unstructured.UnstructuredList)
	if got.GetKind() != "PodList" || got.GetAPIVersion() != "v1" || got.GetResourceVersion() != "42" || got.GetContinue() != "next" {
		t.Fatalf("list meta: kind %q apiVersion %q rv %q continue %q", got.GetKind(), got.GetAPIVersion(), got.GetResourceVersion(), got.GetContinue())
	}
	if len(got.Items) != 2 {
		t.Fatalf("items %d, want 2", len(got.Items))
	}
	pod := got.Items[0]
	if pod.GetKind() != "Pod" || pod.GetAPIVersion() != "v1" || pod.GetName() != "a" || pod.GetResourceVersion() != "7" || pod.GetLabels()["app"] != "a" {
		t.Fatalf("pod: %v", pod.Object)
	}
	if node, _, _ := unstructured.NestedString(pod.Object, "spec", "nodeName"); node != "node-1" {
		t.Fatalf("spec.nodeName %q", node)
	}
	if _, found := pod.Object["metadata"].(map[string]interface{})["managedFields"]; found {
		t.Fatal("managedFields must be dropped")
	}
	if stub.lists.Load() != 0 || clientFormat(client) != "protobuf" {
		t.Fatalf("JSON lists %d, format %s", stub.lists.Load(), clientFormat(client))
	}
}

// The real REST client asks for protobuf (JSON still acceptable) on the API
// path of the group, and decodes the protobuf answer.
func TestNewProtobufRESTClient_RequestsProtobuf(t *testing.T) {
	var accept, path string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		accept, path = req.Header.Get("Accept"), req.URL.Path
		w.Header().Set("Content-Type", protobufContentType)
		_, _ = w.Write(protobufBody(t, &corev1.PodList{Items: []corev1.Pod{*testPod("a")}}))
	}))
	defer server.Close()
	restClient, err := newProtobufRESTClient(&rest.Config{Host: server.URL}, server.Client(), corev1.SchemeGroupVersion)
	if err != nil {
		t.Fatalf("newProtobufRESTClient: %v", err)
	}
	client := &protobufClient{rest: restClient, gv: corev1.SchemeGroupVersion, resource: "pods", namespace: "default",
		json: &jsonStub{}, refused: func() bool { return false }, refuse: func(string, error) {}}
	got, err := client.List(context.Background(), metav1.ListOptions{})
	if err != nil || meta.LenList(got) != 1 {
		t.Fatalf("List: %v, %v", got, err)
	}
	if accept != protobufContentType+","+runtime.ContentTypeJSON || path != "/api/v1/namespaces/default/pods" {
		t.Fatalf("Accept %q, path %q", accept, path)
	}
}

func TestProtobufList_FallsBackToJSONForGood(t *testing.T) {
	client, stub, calls := testProtobufClient(func(*http.Request) (*http.Response, error) {
		return response(http.StatusNotAcceptable, "application/json", []byte(`{"kind":"Status","apiVersion":"v1","status":"Failure","code":406,"reason":"NotAcceptable"}`)), nil
	})
	for i := 0; i < 2; i++ {
		if _, err := client.List(context.Background(), metav1.ListOptions{}); err != nil {
			t.Fatalf("List %d: %v", i, err)
		}
	}
	if calls.Load() != 1 || stub.lists.Load() != 2 || clientFormat(client) != "json" {
		t.Fatalf("protobuf requests %d (want 1), JSON lists %d (want 2), format %s", calls.Load(), stub.lists.Load(), clientFormat(client))
	}
}

func TestProtobufList_OtherErrorsAreNotFallbacks(t *testing.T) {
	client, stub, _ := testProtobufClient(func(*http.Request) (*http.Response, error) {
		return response(http.StatusForbidden, "application/json", []byte(`{"kind":"Status","apiVersion":"v1","status":"Failure","code":403,"reason":"Forbidden"}`)), nil
	})
	if _, err := client.List(context.Background(), metav1.ListOptions{}); err == nil {
		t.Fatal("a 403 must reach the reflector")
	}
	if stub.lists.Load() != 0 || clientFormat(client) != "protobuf" {
		t.Fatal("a 403 is not a format failure")
	}
}

func TestProtobufWatch_ConvertsEventsAndKeepsStatus(t *testing.T) {
	status := &metav1.Status{Status: metav1.StatusFailure, Code: 500, Message: "boom"}
	body := protobufWatchBody(t, watch.Event{Type: watch.Added, Object: testPod("a")}, watch.Event{Type: watch.Error, Object: status})
	client, _, _ := testProtobufClient(func(req *http.Request) (*http.Response, error) {
		if req.URL.Query().Get("watch") != "true" {
			t.Errorf("watch query %q", req.URL.RawQuery)
		}
		return response(http.StatusOK, protobufContentType+";stream=watch", body), nil
	})

	w, err := client.Watch(context.Background(), metav1.ListOptions{})
	if err != nil {
		t.Fatalf("Watch: %v", err)
	}
	defer w.Stop()
	added := nextEvent(t, w)
	pod, ok := added.Object.(*unstructured.Unstructured)
	if added.Type != watch.Added || !ok || pod.GetKind() != "Pod" || pod.GetName() != "a" {
		t.Fatalf("first event %s %T", added.Type, added.Object)
	}
	failed := nextEvent(t, w)
	if got, ok := failed.Object.(*metav1.Status); failed.Type != watch.Error || !ok || got.Code != 500 {
		t.Fatalf("second event %s %T", failed.Type, failed.Object)
	}
}

func TestUnstructuredWatch_UnconvertibleEventClosesTheStream(t *testing.T) {
	inner := watch.NewFake()
	var reason error
	w := newConvertingWatch(inner, corev1.SchemeGroupVersion, false, false, func(err error) { reason = err })
	go inner.Add(&runtime.Unknown{})
	select {
	case _, open := <-w.ResultChan():
		if open {
			t.Fatal("an unconvertible event must close the stream, not pass")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("stream not closed")
	}
	if fallbackReason(reason) != fallbackUnconvertible {
		t.Fatalf("reason %v", reason)
	}
}

func TestProtobufBuiltIn(t *testing.T) {
	for gv, want := range map[schema.GroupVersion]bool{
		{Version: "v1"}:                               true,
		{Group: "apps", Version: "v1"}:                true,
		{Group: "metrics.k8s.io", Version: "v1beta1"}: false,
		{Group: "cert-manager.io", Version: "v1"}:     false,
	} {
		if got := protobufBuiltIn(gv); got != want {
			t.Errorf("protobufBuiltIn(%s) = %v, want %v", gv, got, want)
		}
	}
}

func nextEvent(t *testing.T, w watch.Interface) watch.Event {
	t.Helper()
	select {
	case event, ok := <-w.ResultChan():
		if !ok {
			t.Fatal("watch closed")
		}
		return event
	case <-time.After(5 * time.Second):
		t.Fatal("no watch event")
	}
	return watch.Event{}
}
