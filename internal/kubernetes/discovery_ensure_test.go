// discovery_ensure_test.go covers EnsureDiscoveryCache: an empty cache is
// filled with one discovery read, a fresh one is returned as is, a stale one
// is read again, and a failed refresh keeps the last snapshot.
package kubernetes

import (
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"k8s.io/client-go/rest"
)

// discoveryRoundTripper serves a legacy discovery document (core v1 with
// pods) and counts the reads of /api/v1; fail makes every request fail.
type discoveryRoundTripper struct {
	mu        sync.Mutex
	resources atomic.Int32
	fail      bool
}

func (rt *discoveryRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	rt.mu.Lock()
	fail := rt.fail
	rt.mu.Unlock()
	respond := func(code int, body string) (*http.Response, error) {
		return &http.Response{
			StatusCode: code,
			Header:     http.Header{"Content-Type": {"application/json"}},
			Body:       io.NopCloser(strings.NewReader(body)),
			Request:    req,
		}, nil
	}
	if fail {
		return respond(http.StatusServiceUnavailable, `{"kind":"Status","apiVersion":"v1","status":"Failure","code":503}`)
	}
	switch req.URL.Path {
	case "/api":
		return respond(http.StatusOK, `{"kind":"APIVersions","versions":["v1"]}`)
	case "/apis":
		return respond(http.StatusOK, `{"kind":"APIGroupList","apiVersion":"v1","groups":[]}`)
	case "/api/v1":
		rt.resources.Add(1)
		return respond(http.StatusOK, `{"kind":"APIResourceList","groupVersion":"v1",`+
			`"resources":[{"name":"pods","namespaced":true,"kind":"Pod","verbs":["list"]}]}`)
	}
	return respond(http.StatusNotFound, `{"kind":"Status","apiVersion":"v1","status":"Failure","code":404}`)
}

func TestEnsureDiscoveryCache(t *testing.T) {
	const cluster = "ensure"
	rt := &discoveryRoundTripper{}
	cm, err := NewClusterManagerWithConfig(&rest.Config{Host: "https://kubernetes.invalid", Transport: rt}, cluster)
	if err != nil {
		t.Fatalf("NewClusterManagerWithConfig: %v", err)
	}
	t.Cleanup(func() { _ = cm.Stop() })

	// The constructor may create the cache; it must still be empty.
	if existing, ok := cm.LookupDiscoveryCache(cluster); ok && !existing.IsEmpty() {
		t.Fatal("cache filled before EnsureDiscoveryCache")
	}

	cache, err := cm.EnsureDiscoveryCache(t.Context(), cluster)
	if err != nil {
		t.Fatalf("EnsureDiscoveryCache (empty): %v", err)
	}
	if cache.IsEmpty() || rt.resources.Load() != 1 {
		t.Fatalf("empty cache not filled once: empty=%v reads=%d", cache.IsEmpty(), rt.resources.Load())
	}

	if _, err := cm.EnsureDiscoveryCache(t.Context(), cluster); err != nil {
		t.Fatalf("EnsureDiscoveryCache (fresh): %v", err)
	}
	if rt.resources.Load() != 1 {
		t.Fatalf("fresh cache read again: reads=%d", rt.resources.Load())
	}

	cache.mu.Lock()
	cache.lastUpdated = time.Now().Add(-discoveryStaleAfter - time.Second)
	cache.mu.Unlock()
	if _, err := cm.EnsureDiscoveryCache(t.Context(), cluster); err != nil {
		t.Fatalf("EnsureDiscoveryCache (stale): %v", err)
	}
	if rt.resources.Load() != 2 {
		t.Fatalf("stale cache not read again: reads=%d", rt.resources.Load())
	}

	cache.mu.Lock()
	cache.lastUpdated = time.Now().Add(-discoveryStaleAfter - time.Second)
	cache.mu.Unlock()
	rt.mu.Lock()
	rt.fail = true
	rt.mu.Unlock()
	kept, err := cm.EnsureDiscoveryCache(t.Context(), cluster)
	if err != nil || kept != cache || kept.IsEmpty() {
		t.Fatalf("failed refresh did not keep the last snapshot: err=%v same=%v", err, kept == cache)
	}
}
