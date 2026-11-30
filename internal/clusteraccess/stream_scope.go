// stream_scope.go lets a cluster-bound stream be closed when access to its
// cluster is lost without the core knowing who closes it.
// An extension's stream gate puts a scope
// function into each stream's context (WithStreamScope); the handler binds the
// stream to its cluster with ScopeStream before its entry visibility check.
// Without an extension's gate ScopeStream reports false.
package clusteraccess

import "context"

// StreamScopeFunc binds the stream of ctx to clusterID. ctx is the handler's
// stream context (the caller's identity is read from it), refusal builds the
// status the stream ends with when it is closed for that cluster (nil: a
// generic NotFound). It reports whether the stream was scoped.
type StreamScopeFunc func(ctx context.Context, clusterID string, refusal func() error) bool

type streamScopeKey struct{}

// WithStreamScope returns ctx carrying scope. The stream gate interceptor calls
// it for every stream it tracks; nil leaves ctx as it is.
func WithStreamScope(ctx context.Context, scope StreamScopeFunc) context.Context {
	if scope == nil {
		return ctx
	}
	return context.WithValue(ctx, streamScopeKey{}, scope)
}

// ScopeStream binds the current stream to clusterID so a visibility change can
// close it. Call it before the handler's entry visibility check; a repeated
// call re-scopes the stream. It reports false when there is nothing to scope:
// a nil ctx, an empty clusterID, or no gate (none installed, or a stream the
// gate does not track).
func ScopeStream(ctx context.Context, clusterID string, refusal func() error) bool {
	if ctx == nil || clusterID == "" {
		return false
	}
	scope, ok := ctx.Value(streamScopeKey{}).(StreamScopeFunc)
	if !ok {
		return false
	}
	return scope(ctx, clusterID, refusal)
}
