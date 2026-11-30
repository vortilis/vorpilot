// single_object_test.go — only a selector that is exactly
// one metadata.name=<name> term takes the object informer; anything else keeps
// the namespace informer.
package subscription

import (
	"context"
	"strings"
	"testing"
	"time"

	"vortilis.com/vorpilot/internal/kubernetes/informer"
)

// acquireSource routes a single-object selector to an object entry and any
// other selector to the namespace entry; the subscription's release gives back
// exactly the entry it took, which then starts its short object TTL.
func TestAcquireSource_ObjectEntryAndRelease(t *testing.T) {
	sm, _ := newUnsubscribeTestManager(t)
	newSub := func() *Subscription {
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)
		return &Subscription{ctx: ctx, cancel: cancel, identity: sm.newSubscriptionIdentity(ctx, unsubTestCluster)}
	}
	request := SubscribeRequest{ClusterName: unsubTestCluster, ResourceType: unsubTestResource, Namespace: unsubTestNamespace}

	request.FieldSelector = "metadata.name=probe-3"
	objectSub := newSub()
	source, err := sm.acquireSource(context.Background(), objectSub, request, sourceMode{kind: sourceSingle, releaseScope: func() {}})
	if err != nil {
		t.Fatalf("acquireSource (object): %v", err)
	}
	object := source.(*informer.ManagedInformer)
	if !strings.Contains(object.GetKey(), "/pods/name=probe-3") {
		t.Fatalf("object entry key %q", object.GetKey())
	}

	request.FieldSelector = "spec.nodeName=node-1"
	source, err = sm.acquireSource(context.Background(), newSub(), request, sourceMode{kind: sourceSingle, releaseScope: func() {}})
	if err != nil {
		t.Fatalf("acquireSource (node): %v", err)
	}
	if key := source.(*informer.ManagedInformer).GetKey(); strings.Contains(key, "name=") {
		t.Fatalf("a non-name selector took an object entry: %q", key)
	}

	objectSub.releaseSource()
	if refs := object.GetRefCount(); refs != 0 {
		t.Fatalf("object entry refCount %d after release, want 0", refs)
	}
	if ttl := object.GetTTLRemaining(); ttl <= 0 || ttl > 20*time.Second {
		t.Fatalf("object entry TTL %v, want the short object TTL (≤20s)", ttl)
	}
}

func TestSingleObjectName(t *testing.T) {
	for selector, want := range map[string]string{
		"metadata.name=probe-3":  "probe-3",
		"metadata.name==node-1":  "node-1",
		"":                       "",
		"spec.nodeName=node-1":   "",
		"metadata.name!=probe-3": "",
		"metadata.name=a,metadata.namespace=default": "",
		"metadata.name=a,spec.nodeName=node-1":       "",
		"metadata.name=":                             "",
		"not a selector ===":                         "",
	} {
		got, ok := singleObjectName(selector)
		if got != want || ok != (want != "") {
			t.Errorf("singleObjectName(%q) = %q, %v; want %q", selector, got, ok, want)
		}
	}
}
