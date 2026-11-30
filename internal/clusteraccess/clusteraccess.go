// Package clusteraccess names what the core needs to know when access to a
// cluster fails, without knowing where the access comes from.
//
// The core's watchers and the gRPC code mapper (k8sstatus) act on three
// meanings only: access is gone for good (a watcher stops), access is
// temporarily unavailable (a watcher retries), or a capacity is spent. The
// packages that grant access to remote clusters — an extension's — mark their
// own errors with these
// categories (Mark), so errors.Is(err, clusteraccess.ErrRevoked) holds for
// their sentinels while their messages and their own errors.Is identity stay
// as they were.
//
// The package also carries the stream scope (stream_scope.go): the
// hook through which a cluster-bound stream is closed when its caller loses
// access to the cluster, again without the core knowing who closes it; and the
// neutral vocabulary of cluster visibility (visibility.go): the
// refusals, the decision key, the outcome and the caller identity.
package clusteraccess

import "errors"

var (
	// ErrRevoked: access to the cluster is gone for good (a revoked or deleted
	// credential). Work against the cluster ends instead of retrying.
	ErrRevoked = errors.New("cluster access revoked")
	// ErrUnavailable: no usable access right now; it may come back (a credential
	// being rotated or not yet delivered). Work retries later.
	ErrUnavailable = errors.New("cluster access unavailable")
	// ErrExhausted: a capacity bounding access is spent (no free credential
	// slot, a connection or stream limit).
	ErrExhausted = errors.New("cluster access capacity exhausted")
)

// Mark returns an error with its own message that also belongs to category:
// errors.Is(err, category) is true, errors.Is(err, err) too, and its text is
// message alone. The result is meant to be a package-level sentinel compared by
// identity; category should be one of the sentinels above.
func Mark(category error, message string) error {
	return &marked{category: category, message: message}
}

type marked struct {
	category error
	message  string
}

func (m *marked) Error() string { return m.message }

// Is reports membership in the category; identity with the sentinel itself is
// checked by errors.Is before it calls Is.
func (m *marked) Is(target error) bool { return target == m.category }
