// visibility.go names what the core needs to know about cluster visibility
// without the policy itself: the two outcomes a refused caller can get, the
// key a decision is made for and the outcome type. The policy model, its store,
// the identity it decides by and the decision live with an extension, which
// aliases the outcomes and errors and builds keys of its own on Key; the core's
// gate (kubernetes.AccessGate), the service layer and k8sstatus read only this
// file.
package clusteraccess

import "errors"

var (
	// ErrVisibilityNotLoaded means the visibility policy has not been read yet
	// (or could not be read since start-up). Visibility is never widened while
	// it is unknown, so a caller the policy judges is refused with a
	// distinguishable state; k8sstatus maps it to Unavailable.
	ErrVisibilityNotLoaded = errors.New("visibility policy not loaded")

	// ErrNotVisible is the generic "this identity may not see the cluster"
	// outcome. Callers that must look like a missing cluster translate it into
	// their own not-found sentinel instead of returning it verbatim.
	ErrNotVisible = errors.New("cluster not visible")
)

// Key describes the cluster being decided. Remote is how it is reached NOW: a
// key an extension's remote provider serves and no kubeconfig context has
// (false: a kubeconfig context, which wins over a remote key of the same
// name). Whatever else a policy reads from the ID (its own key formats) is
// the policy's.
type Key struct {
	ID     string
	Remote bool
}

// Outcome is the result of a visibility decision. The zero value is
// OutcomeInvisible so an uninitialised outcome fails closed.
type Outcome uint8

const (
	// OutcomeInvisible: the identity may not see the cluster.
	OutcomeInvisible Outcome = iota
	// OutcomeVisible: the identity may see the cluster.
	OutcomeVisible
	// OutcomeNotLoaded: the policy is not loaded yet; a caller it judges is
	// refused with ErrVisibilityNotLoaded (→ Unavailable), never widened.
	OutcomeNotLoaded
)

// Visible reports whether the outcome grants visibility.
func (o Outcome) Visible() bool { return o == OutcomeVisible }

// Err maps the outcome to nil, ErrNotVisible or ErrVisibilityNotLoaded.
func (o Outcome) Err() error {
	switch o {
	case OutcomeVisible:
		return nil
	case OutcomeNotLoaded:
		return ErrVisibilityNotLoaded
	default:
		return ErrNotVisible
	}
}
