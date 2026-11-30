// fetch.go reads group-version documents for GetResourceSchema with bounded
// work: at most MaxConcurrent documents at once, each at most MaxDocument
// bytes and Timeout long, and one read per document however many callers want
// it at the same moment.
//
// Sharing one read between users is safe: /openapi/* is open to every
// authenticated user by the default system:discovery binding and the document
// does not depend on who reads it, while access to the cluster and the
// document path were checked for each caller before it got here. Nothing is
// kept after the read: there is no schema cache.
package resourceschema

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"time"

	"golang.org/x/sync/singleflight"

	"vortilis.com/vorpilot/internal/observability/ops"
)

// Limits bounds the work of a Fetcher.
type Limits struct {
	Timeout       time.Duration // one shared read of a document
	MaxDocument   int64         // bytes read from one document
	MaxConcurrent int           // documents read at once
}

// OpenFunc opens the body of a document. It runs on the shared read's
// context, detached from any one caller.
type OpenFunc func(ctx context.Context) (io.ReadCloser, error)

// Fetcher deduplicates and bounds document reads. The zero value is not
// usable; build it with NewFetcher.
type Fetcher struct {
	limits Limits
	slots  chan struct{}
	group  singleflight.Group
}

// NewFetcher returns a Fetcher with the given limits.
func NewFetcher(limits Limits) *Fetcher {
	if limits.MaxConcurrent < 1 {
		limits.MaxConcurrent = 1
	}
	return &Fetcher{limits: limits, slots: make(chan struct{}, limits.MaxConcurrent)}
}

// Schemas returns components.schemas of the document identified by key (the
// cluster and the document URL with its hash). Callers that ask for the same
// key while a read runs share it. The read runs on a context detached from
// the callers and bounded by Limits.Timeout, so a caller that leaves (its
// dialog closed) returns at once with its own ctx error and does not cancel
// the read for the others.
//
// The returned map is shared between the callers of one read and must not be
// modified.
func (f *Fetcher) Schemas(ctx context.Context, key string, open OpenFunc) (map[string]json.RawMessage, error) {
	ch := f.group.DoChan(key, func() (any, error) {
		readCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), f.limits.Timeout)
		defer cancel()
		return f.read(readCtx, open)
	})
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case res := <-ch:
		if res.Err != nil {
			return nil, res.Err
		}
		return res.Val.(map[string]json.RawMessage), nil
	}
}

// read takes a slot (inside the shared read, so callers waiting for one
// document hold one slot between them) and streams the document. It runs in
// singleflight's own goroutine, outside the gRPC recovery interceptor, so a
// panic becomes an error here instead of ending the process.
func (f *Fetcher) read(ctx context.Context, open OpenFunc) (schemas map[string]json.RawMessage, err error) {
	defer func() {
		if r := recover(); r != nil {
			ops.CountRecoveredPanic("openapi_read")
			schemas, err = nil, fmt.Errorf("reading the OpenAPI document panicked: %v", r)
		}
	}()
	select {
	case f.slots <- struct{}{}:
	case <-ctx.Done():
		return nil, fmt.Errorf("waiting for a free document read: %w", ctx.Err())
	}
	defer func() { <-f.slots }()

	body, err := open(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = body.Close() }()
	return ReadSchemas(newLimitedReader(body, f.limits.MaxDocument))
}
