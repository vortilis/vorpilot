// Package backend provides Wails bindings for Scout Discovery API.
//
// WatchApiDiscovery streams API resource information from Scout Discovery cache,
// enabling dynamic navigation and resource type validation in the frontend.
package backend

import (
	"context"
	"fmt"

	"github.com/wailsapp/wails/v2/pkg/runtime"
	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

// ApiDiscoveryEvent represents API discovery snapshot for frontend
type ApiDiscoveryEvent struct {
	ClusterID     string        `json:"clusterId"`
	Resources     []ApiResource `json:"resources"`
	UpdatedAt     string        `json:"updatedAt,omitempty"`
	ResourceCount int32         `json:"resourceCount"`
	ErrorInfo     *ErrorInfo    `json:"errorInfo,omitempty"`
	IsHeartbeat   bool          `json:"isHeartbeat,omitempty"` // true if heartbeat (empty resources)
}

// ApiResource represents a single Kubernetes API resource
type ApiResource struct {
	Group      string   `json:"group"`      // API group (empty for core)
	Version    string   `json:"version"`    // API version
	Kind       string   `json:"kind"`       // Resource kind (singular)
	Name       string   `json:"name"`       // Resource name (plural)
	Namespaced bool     `json:"namespaced"` // true if namespaced
	Verbs      []string `json:"verbs"`      // Supported verbs
	ShortNames []string `json:"shortNames"` // Short names (e.g., "po" for pods)
	Categories []string `json:"categories"` // Categories (e.g., "all")
}

// WatchApiDiscoveryRequest from frontend
type WatchApiDiscoveryRequest struct {
	ClusterID string `json:"clusterId"`
	// subId-scoped lifecycle. See WatchPodLogsRequest comment.
	SubscriptionID  string `json:"subscriptionId"`
	ClientSessionID string `json:"clientSessionId"`
}

// WatchApiDiscovery starts watching API discovery updates for a cluster.
// Per-sub channel "scout:discovery:{subId}" — mirrors WatchPodLogs.
// The G1-channel-G0 buffered dispatch is preserved verbatim (prevents
// EventsEmit from blocking stream.Recv()); only the registry key and event
// channel name change versus the earlier replaceWatcher form.
func (b *ScoutBackend) WatchApiDiscovery(req WatchApiDiscoveryRequest) error {
	if req.SubscriptionID == "" {
		return fmt.Errorf("WatchApiDiscovery: subscriptionId is required")
	}
	if req.ClientSessionID == "" {
		return fmt.Errorf("WatchApiDiscovery: clientSessionId is required")
	}
	channelName := fmt.Sprintf("scout:discovery:%s", req.SubscriptionID)
	watchKey := fmt.Sprintf("discovery:%s", req.SubscriptionID)
	fmt.Printf("[Backend] WatchApiDiscovery starting for %s\n", watchKey)

	ctx, cancel := context.WithCancel(b.serverCtx)
	done := make(chan struct{})
	if err := b.subs.Register(req.SubscriptionID, req.ClientSessionID, "discovery", cancel, done); err != nil {
		cancel()
		close(done)
		return fmt.Errorf("WatchApiDiscovery: registry register failed: %w", err)
	}

	stream, err := b.discoveryClient.WatchKubernetesApiDiscovery(ctx, &scoutv1.WatchApiDiscoveryRequest{
		ClusterId: req.ClusterID,
	})
	if err != nil {
		// Error path: cancel + clean up registry entry, signal done.
		cancel()
		b.subs.RemoveOnExit(req.SubscriptionID)
		close(done)
		return fmt.Errorf("failed to watch API discovery: %w", err)
	}

	go func() {
		defer close(done)
		defer b.subs.RemoveOnExit(req.SubscriptionID)

		// G1 (recv): reads from gRPC stream, sends to channel
		const discoveryChannelSize = 50
		eventCh := make(chan ApiDiscoveryEvent, discoveryChannelSize)
		go func() {
			defer close(eventCh)
			for {
				snapshot, err := stream.Recv()
				if err != nil {
					if ctx.Err() == nil {
						select {
						case eventCh <- ApiDiscoveryEvent{
							ClusterID: req.ClusterID,
							ErrorInfo: &ErrorInfo{
								Code:        "STREAM_ERROR",
								Message:     err.Error(),
								IsRetryable: true,
							},
						}:
						case <-ctx.Done():
						}
					}
					return
				}

				// Convert protobuf snapshot to ApiDiscoveryEvent
				resources := make([]ApiResource, 0, len(snapshot.Resources))
				for _, r := range snapshot.Resources {
					verbs := r.Verbs
					if verbs == nil {
						verbs = []string{}
					}
					shortNames := r.ShortNames
					if shortNames == nil {
						shortNames = []string{}
					}
					categories := r.Categories
					if categories == nil {
						categories = []string{}
					}
					resources = append(resources, ApiResource{
						Group:      r.Group,
						Version:    r.Version,
						Kind:       r.Kind,
						Name:       r.Name,
						Namespaced: r.Namespaced,
						Verbs:      verbs,
						ShortNames: shortNames,
						Categories: categories,
					})
				}
				var updatedAt string
				if snapshot.UpdatedAt != nil {
					updatedAt = snapshot.UpdatedAt.AsTime().Format("2006-01-02T15:04:05Z07:00")
				}
				event := ApiDiscoveryEvent{
					ClusterID:     snapshot.ClusterId,
					Resources:     resources,
					UpdatedAt:     updatedAt,
					ResourceCount: snapshot.ResourceCount,
					IsHeartbeat:   snapshot.IsHeartbeat,
				}

				select {
				case eventCh <- event:
				case <-ctx.Done():
					return
				}
			}
		}()

		// G0 (emit): drains channel into EventsEmit on the per-sub channel.
		// Uses select with ctx.Done for defensive shutdown (matches resources.go pattern).
		// If G1 panics without closing eventCh, G0 still exits on context cancel.
		for {
			select {
			case event, ok := <-eventCh:
				if !ok {
					fmt.Printf("[Backend] Discovery G0: eventCh closed for %s\n", watchKey)
					return
				}
				// Per-sub channel — no key filter needed JS-side.
				runtime.EventsEmit(b.wailsCtx, channelName, event)
			case <-ctx.Done():
				fmt.Printf("[Backend] Discovery G0: context cancelled for %s\n", watchKey)
				return
			}
		}
	}()

	return nil
}

// StopWatchApiDiscovery is the race-free form of the public Stop function.
// An earlier fix had removed Stop because the
// composite watchKey (`discovery:{clusterId}`) could collide between a
// newly-arriving WatchApiDiscovery (after a 60s reconnect watchdog) and a
// lingering StopWatchApiDiscovery from the previous reload — the Stop would
// race in and cancel the new watcher's context milliseconds after the new
// goroutine read it.
//
// Here the subscriptionId is a UUID minted by the JS adapter once per
// `watchKubernetesApiDiscovery` call. Stop targets exactly one subscription
// by ID-equality; no other subscription can share that ID by construction
// (UUID-v4 collision is statistically impossible). The old race therefore
// cannot return — see TestRapidStopWatchCyclesNoEventDrop for the
// pinned regression guard.
func (b *ScoutBackend) StopWatchApiDiscovery(subscriptionID string) {
	fmt.Printf("[Backend] StopWatchApiDiscovery for %s\n", subscriptionID)
	b.subs.CancelBySubID(subscriptionID)
}
