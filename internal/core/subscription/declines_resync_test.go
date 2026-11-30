// declines_resync_test.go — a subscription declines the informer's
// resync only when the periodic repair covers what the resync would: repair
// on a timer and no filters (the repair does not check unsent objects of a
// filtered subscription).
package subscription

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"vortilis.com/vorpilot/internal/kubernetes/informer"
)

func TestSubscriptionHandler_DeclinesResync(t *testing.T) {
	var _ informer.ResyncDecliner = (*subscriptionEventHandler)(nil)
	for _, tc := range []struct {
		name     string
		repair   time.Duration
		filtered bool
		declines bool
	}{
		{"repair on a timer, no filters", 5 * time.Minute, false, true},
		{"repair on a timer, filtered", 5 * time.Minute, true, false},
		{"repair only after a loss", 0, false, false},
		{"repair only after a loss, filtered", 0, true, false},
	} {
		sub := &Subscription{repairInterval: tc.repair}
		if tc.filtered {
			sub.filters = makeFilters(t, "app=a", "")
		}
		handler := &subscriptionEventHandler{subscription: sub}
		assert.Equal(t, tc.declines, handler.DeclinesResync(), tc.name)
	}
}
