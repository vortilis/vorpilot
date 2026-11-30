// stream_scope_test.go checks that ScopeStream reaches the scope a gate put
// into the context, with the handler's arguments, and reports false whenever
// there is nothing to scope.
package clusteraccess

import (
	"context"
	"errors"
	"testing"
)

func TestScopeStream_CallsTheScopeInTheContext(t *testing.T) {
	refusal := errors.New("cluster not found")
	var gotCluster string
	var gotRefusal error
	ctx := WithStreamScope(context.Background(), func(scopeCtx context.Context, clusterID string, refuse func() error) bool {
		if scopeCtx == nil {
			t.Error("scope got a nil context")
		}
		gotCluster, gotRefusal = clusterID, refuse()
		return true
	})

	if !ScopeStream(ctx, "prod", func() error { return refusal }) {
		t.Fatal("ScopeStream = false, want the scope's answer")
	}
	if gotCluster != "prod" || !errors.Is(gotRefusal, refusal) {
		t.Fatalf("scope got cluster %q, refusal %v", gotCluster, gotRefusal)
	}
}

func TestScopeStream_NothingToScope(t *testing.T) {
	called := false
	scoped := WithStreamScope(context.Background(), func(context.Context, string, func() error) bool {
		called = true
		return true
	})

	cases := map[string]struct {
		ctx       context.Context
		clusterID string
	}{
		"no gate":         {context.Background(), "prod"},
		"nil scope":       {WithStreamScope(context.Background(), nil), "prod"},
		"empty clusterID": {scoped, ""},
		"nil ctx":         {nil, "prod"},
	}
	for name, tc := range cases {
		if ScopeStream(tc.ctx, tc.clusterID, nil) {
			t.Errorf("%s: ScopeStream = true, want false", name)
		}
	}
	if called {
		t.Error("the scope must not be called without a cluster")
	}
}
