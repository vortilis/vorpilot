// denied_source.go — a Source for a cluster-scoped resource RBAC refuses to the
// caller. It holds nothing and is permanently in error,
// so the refusal reaches the client inside the stream as an ordinary informer
// error (ERROR, PERMISSION_DENIED, not retryable) — the slot turns terminal and
// the table can say "no access". Failing Subscribe instead would end the stream
// before any event: Wails surfaces that as a code-less global error and the
// table keeps retrying on its idle timer.
//
// The same shape carries a failure that ends the stream (NewFailedSource):
// the access scope could not be evaluated now. Its error is
// retryable and marked StreamEndingError, so the subscription sends it and
// closes at once — the client reconnects on its own backoff instead of waiting
// out the error timeout.
package informer

import (
	"fmt"

	"k8s.io/client-go/tools/cache"
)

// StreamEndingError marks a source error the source will never recover from
// by itself: the subscription closes right after reporting it.
type StreamEndingError struct{ Err error }

func (e *StreamEndingError) Error() string { return e.Err.Error() }
func (e *StreamEndingError) Unwrap() error { return e.Err }

// NewFailedSource returns a Source that is synced, empty, and in error with
// err marked as StreamEndingError.
func NewFailedSource(err error) Source {
	if err == nil {
		err = fmt.Errorf("source unavailable")
	}
	return &deniedSource{err: &StreamEndingError{Err: err}}
}

// deniedSource — see the file comment.
type deniedSource struct{ err error }

type deniedRegistration struct{}

// HasSynced: nothing to wait for.
func (deniedRegistration) HasSynced() bool { return true }

func (deniedRegistration) HasSyncedChecker() cache.DoneChecker {
	return SyncedChecker("denied source")
}

// NewDeniedSource returns a Source that is synced, empty, and in error with err.
func NewDeniedSource(err error) Source {
	if err == nil {
		err = fmt.Errorf("access denied")
	}
	return &deniedSource{err: err}
}

func (d *deniedSource) HasSynced() bool { return true }
func (d *deniedSource) IsInError() bool { return true }

// AddEventHandlerWithRegistration delivers the refusal as a catch-up OnError,
// like a ManagedInformer registered during an error episode.
func (d *deniedSource) AddEventHandlerWithRegistration(handler EventHandler) (cache.ResourceEventHandlerRegistration, error) {
	if errorAware, ok := handler.(ErrorAwareEventHandler); ok {
		errorAware.OnError(d.err)
	}
	return deniedRegistration{}, nil
}

func (d *deniedSource) RemoveEventHandler(cache.ResourceEventHandlerRegistration) error { return nil }
func (d *deniedSource) ListCachedObjects() []interface{}                                { return nil }
func (d *deniedSource) GetCachedObject(string) (interface{}, bool)                      { return nil, false }
func (d *deniedSource) Exists(string) bool                                              { return false }
func (d *deniedSource) GetCachedFieldByKey(string, ...string) (any, bool, error) {
	return nil, false, nil
}
