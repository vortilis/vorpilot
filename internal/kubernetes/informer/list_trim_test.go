// list_trim_test.go — a list entry's cache keeps the keys of a
// Secret's and a ConfigMap's data but not the values, and no
// last-applied-configuration annotation; an object entry and a projection keep
// what they kept. The protobuf client trims what it compacts (List and Watch),
// the transform trims every Unstructured, and the entry decides both.
package informer

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/watch"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/rest"
)

func trimTestAnnotations() map[string]string {
	return map[string]string{lastAppliedAnnotation: `{"big":"manifest"}`, "keep": "me"}
}

func trimTestSecret() *corev1.Secret {
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "s", Namespace: "default", ResourceVersion: "3", Annotations: trimTestAnnotations()},
		Type:       corev1.SecretTypeOpaque,
		Data:       map[string][]byte{"password": []byte("hunter2"), "user": []byte("admin")},
	}
}

func trimTestConfigMap() *corev1.ConfigMap {
	return &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: "c", Namespace: "default", ResourceVersion: "4", Annotations: trimTestAnnotations()},
		Data:       map[string]string{"config.yaml": "a: 1"},
		BinaryData: map[string][]byte{"logo.png": {1, 2, 3}},
	}
}

func unstructuredOf(t *testing.T, obj runtime.Object, apiVersion, kind string) *unstructured.Unstructured {
	t.Helper()
	content, err := runtime.DefaultUnstructuredConverter.ToUnstructured(obj)
	require.NoError(t, err)
	u := &unstructured.Unstructured{Object: content}
	u.SetAPIVersion(apiVersion)
	u.SetKind(kind)
	return u
}

// requireTrimmed asserts a decoded object kept its data keys with empty values
// and lost only last-applied.
func requireTrimmed(t *testing.T, u *unstructured.Unstructured, fields ...string) {
	t.Helper()
	for _, field := range fields {
		values, found, err := unstructured.NestedMap(u.Object, field)
		require.NoError(t, err)
		require.True(t, found, "%s is gone, the DATA column counts its keys", field)
		require.NotEmpty(t, values)
		for key, value := range values {
			assert.Equal(t, "", value, "%s.%s kept its value", field, key)
		}
	}
	assert.Equal(t, map[string]string{"keep": "me"}, u.GetAnnotations())
}

func requireWhole(t *testing.T, u *unstructured.Unstructured) {
	t.Helper()
	data, _, _ := unstructured.NestedMap(u.Object, "data")
	require.NotEmpty(t, data, "data is gone")
	for key, value := range data {
		assert.NotEqual(t, "", value, "data.%s was trimmed", key)
	}
	assert.Contains(t, u.GetAnnotations(), lastAppliedAnnotation)
}

func TestTrimForList_TypedSecretAndConfigMap(t *testing.T) {
	secret := trimTestSecret()
	trimForList(secret)
	assert.Equal(t, map[string][]byte{"password": {}, "user": {}}, secret.Data)
	assert.Equal(t, map[string]string{"keep": "me"}, secret.Annotations)
	assert.Equal(t, corev1.SecretTypeOpaque, secret.Type)

	configMap := trimTestConfigMap()
	trimForList(configMap)
	assert.Equal(t, map[string]string{"config.yaml": ""}, configMap.Data)
	assert.Equal(t, map[string][]byte{"logo.png": {}}, configMap.BinaryData)

	pod := testPod("p")
	pod.Annotations = map[string]string{lastAppliedAnnotation: "{}"}
	trimForList(pod)
	assert.Nil(t, pod.Annotations, "an emptied annotation map is dropped")
	assert.Equal(t, "node-1", pod.Spec.NodeName)
}

func TestTrimForList_Unstructured(t *testing.T) {
	secret := unstructuredOf(t, trimTestSecret(), "v1", "Secret")
	trimForList(secret)
	requireTrimmed(t, secret, "data")

	configMap := unstructuredOf(t, trimTestConfigMap(), "v1", "ConfigMap")
	trimForList(configMap)
	requireTrimmed(t, configMap, "data", "binaryData")

	// A custom resource of the same kind keeps its data; last-applied goes from
	// every object.
	for _, kind := range []string{"Secret", "ConfigMap"} {
		custom := unstructuredOf(t, trimTestSecret(), "example.com/v1", kind)
		trimForList(custom)
		password, _, _ := unstructured.NestedString(custom.Object, "data", "password")
		assert.NotEmpty(t, password, "the %s CRD's data was trimmed", kind)
		assert.Equal(t, map[string]string{"keep": "me"}, custom.GetAnnotations())
	}
}

// The wire form of a trimmed typed Secret: the keys survive protobuf, the
// values come back empty, and the DATA column (it counts keys) is unchanged.
func TestToCompact_TrimmedSecretKeepsItsKeysThroughProtobuf(t *testing.T) {
	c, err := toCompact(trimTestSecret(), corev1.SchemeGroupVersion, true)
	require.NoError(t, err)
	u, err := c.unstructured()
	require.NoError(t, err)
	requireTrimmed(t, u, "data")

	c, err = toCompact(trimTestConfigMap(), corev1.SchemeGroupVersion, true)
	require.NoError(t, err)
	u, err = c.unstructured()
	require.NoError(t, err)
	requireTrimmed(t, u, "data", "binaryData")

	c, err = toCompact(trimTestSecret(), corev1.SchemeGroupVersion, false)
	require.NoError(t, err)
	u, err = c.unstructured()
	require.NoError(t, err)
	requireWhole(t, u)
}

func trimTestProtobufClient(t *testing.T, compact, trim bool, serve func(*http.Request) (*http.Response, error)) *protobufClient {
	t.Helper()
	client, _, _ := testProtobufClient(serve)
	client.resource, client.compact, client.trim = "secrets", compact, trim
	return client
}

func TestProtobufList_TrimsWhatItCompacts(t *testing.T) {
	list := &corev1.SecretList{ListMeta: metav1.ListMeta{ResourceVersion: "9"}, Items: []corev1.Secret{*trimTestSecret()}}
	serve := func(*http.Request) (*http.Response, error) {
		return response(http.StatusOK, protobufContentType, protobufBody(t, list)), nil
	}
	for _, trim := range []bool{true, false} {
		obj, err := trimTestProtobufClient(t, true, trim, serve).List(context.Background(), metav1.ListOptions{})
		require.NoError(t, err)
		items := obj.(*compactList).Items
		require.Len(t, items, 1)
		u, err := items[0].(*compactObject).unstructured()
		require.NoError(t, err)
		if trim {
			requireTrimmed(t, u, "data")
		} else {
			requireWhole(t, u)
		}
	}

	// Without the compact form the client hands out the whole object: the
	// transform trims it (toUnstructured also materializes every cache read).
	obj, err := trimTestProtobufClient(t, false, true, serve).List(context.Background(), metav1.ListOptions{})
	require.NoError(t, err)
	requireWhole(t, &obj.(*unstructured.UnstructuredList).Items[0])
}

func TestProtobufWatch_TrimsWhatItCompacts(t *testing.T) {
	modified := trimTestSecret()
	modified.ResourceVersion = "5"
	body := protobufWatchBody(t,
		watch.Event{Type: watch.Added, Object: trimTestSecret()},
		watch.Event{Type: watch.Modified, Object: modified},
	)
	for _, trim := range []bool{true, false} {
		client := trimTestProtobufClient(t, true, trim, func(*http.Request) (*http.Response, error) {
			return response(http.StatusOK, protobufContentType, body), nil
		})
		w, err := client.Watch(context.Background(), metav1.ListOptions{})
		require.NoError(t, err)
		for _, want := range []watch.EventType{watch.Added, watch.Modified} {
			var event watch.Event
			select {
			case event = <-w.ResultChan():
			case <-time.After(5 * time.Second):
				t.Fatalf("no %s event", want)
			}
			require.Equal(t, want, event.Type)
			u, err := event.Object.(*compactObject).unstructured()
			require.NoError(t, err)
			if trim {
				requireTrimmed(t, u, "data")
			} else {
				requireWhole(t, u)
			}
		}
		w.Stop()
	}
}

// The transform trims an Unstructured of a list entry — JSON, both fallbacks
// from protobuf, the kill switch — and never an object entry's or a
// projection's.
func TestCachedForm_TrimsOnlyAListEntrysUnstructured(t *testing.T) {
	for _, compact := range []bool{true, false} {
		stored, err := cachedForm(unstructuredOf(t, trimTestSecret(), "v1", "Secret"), nil, compact, true)
		require.NoError(t, err)
		requireTrimmed(t, storedAsUnstructured(t, stored), "data")

		stored, err = cachedForm(unstructuredOf(t, trimTestSecret(), "v1", "Secret"), nil, compact, false)
		require.NoError(t, err)
		requireWhole(t, storedAsUnstructured(t, stored))
	}

	identity := func(u *unstructured.Unstructured) *unstructured.Unstructured { return u }
	stored, err := cachedForm(unstructuredOf(t, trimTestSecret(), "v1", "Secret"), identity, true, true)
	require.NoError(t, err)
	requireWhole(t, stored.(*unstructured.Unstructured))
}

func storedAsUnstructured(t *testing.T, stored interface{}) *unstructured.Unstructured {
	t.Helper()
	if c, ok := stored.(*compactObject); ok {
		u, err := c.unstructured()
		require.NoError(t, err)
		return u
	}
	return stored.(*unstructured.Unstructured)
}

func TestManagedInformer_TrimsForAListEntryOnly(t *testing.T) {
	assert.True(t, (&ManagedInformer{}).trimsForList(), "a list entry")
	assert.False(t, (&ManagedInformer{fieldSelector: "metadata.name=s"}).trimsForList(), "an object entry")
	assert.False(t, (&ManagedInformer{projection: func(u *unstructured.Unstructured) *unstructured.Unstructured { return u }}).trimsForList(), "a projection")
}

// The whole pool, on a fake (JSON) client: the list entry's store holds the
// Secret trimmed, the object entry's — a detail page — holds it whole.
func TestPool_ListEntryTrimsObjectEntryKeepsTheWholeSecret(t *testing.T) {
	pool := suspendTestPool(t)
	t.Cleanup(func() { _ = pool.Stop(2 * time.Second) })
	pool.SetDynamicClientForTesting("c1", dynamicfake.NewSimpleDynamicClientWithCustomListKinds(
		runtime.NewScheme(),
		map[schema.GroupVersionResource]string{{Version: "v1", Resource: "secrets"}: "SecretList"},
		unstructuredOf(t, trimTestSecret(), "v1", "Secret"),
	))

	list, err := pool.GetOrCreate(context.Background(), "c1", "secrets", "default")
	require.NoError(t, err)
	object, err := pool.GetOrCreateObject(context.Background(), "c1", "secrets", "default", "s")
	require.NoError(t, err)
	for _, entry := range []*ManagedInformer{list, object} {
		require.Eventually(t, entry.HasSynced, 5*time.Second, 10*time.Millisecond)
	}

	stored, ok := list.StoredObjectForTest("default/s")
	require.True(t, ok)
	requireTrimmed(t, storedAsUnstructured(t, stored), "data")
	stored, ok = object.StoredObjectForTest("default/s")
	require.True(t, ok)
	requireWhole(t, storedAsUnstructured(t, stored))
}

// The protobuf client informerResourceInterface builds trims for a list entry
// and not for an object entry. Both builders of a reflector's client — the
// informer build (revives and refreshes included) and the credential swap —
// pass it the entry; the compiler holds them to it.
func TestInformerResourceInterface_TheEntryDecidesTheTrim(t *testing.T) {
	pool := suspendTestPool(t)
	clients := informerClients{
		dynamic:    dynamicfake.NewSimpleDynamicClient(runtime.NewScheme()),
		restConfig: &rest.Config{Host: "https://127.0.0.1:1"},
		httpClient: http.DefaultClient,
	}
	for _, tc := range []struct {
		entry *ManagedInformer
		trim  bool
	}{
		{&ManagedInformer{}, true},
		{&ManagedInformer{fieldSelector: "metadata.name=s"}, false},
	} {
		client, err := pool.informerResourceInterface(context.Background(), clients, tc.entry, "c1", "secrets", "default")
		require.NoError(t, err)
		protobuf, ok := client.(*protobufClient)
		require.True(t, ok, "a built-in type reads protobuf")
		assert.Equal(t, tc.trim, protobuf.trim)
	}
}
