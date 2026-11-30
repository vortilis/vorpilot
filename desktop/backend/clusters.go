// clusters.go — Wails bindings of Scout's ClusterService: the WatchClusters
// stream, the ListClusters snapshot, ForceRevalidate and ProbeCluster, plus the
// single scout→frontend mapping (buildClusterInfo) both cluster paths share.
//
// The Wails transport has no frontend-side mapper: wails.ts hands these structs
// to the store as they are. That makes buildClusterInfo the Wails counterpart of
// grpcWeb-mappers-core.ts (mapClusterInfo / mapClusterInfoFromUpdate), and every
// enum it emits has to stay inside the string unions of types-core.ts.
package backend

import (
	"context"
	"fmt"
	"sync/atomic"

	"github.com/wailsapp/wails/v2/pkg/runtime"
	"google.golang.org/protobuf/types/known/timestamppb"
	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

// ClusterInfo represents cluster data for frontend
// Aligned with Scout API ClusterInfo message
type ClusterInfo struct {
	// Name is the display label only. It is not unique and not stable: a
	// remote cluster carries the display name an extension gives it, which may
	// change on a collision with a direct context — so it can change while the
	// cluster stays the same.
	Name   string `json:"name"`
	Server string `json:"server"`
	// Context is the unique key: the frontend store is keyed by it, and it is
	// the cluster id in URLs, pinned/recent views and every Scout RPC. A
	// kubeconfig context for direct clusters, an extension's key for remote ones.
	Context string `json:"context"`
	// ID is Scout's stable routing key: equal to Context for direct, the
	// extension's key for remote. Empty from an older scout, hence omitempty.
	ID string `json:"id,omitempty"`
	// Provider is "CLUSTER_PROVIDER_DIRECT" or "CLUSTER_PROVIDER_REMOTE" (a
	// remote cluster) — never UNSPECIFIED, see clusterProviderString. omitempty
	// only affects the zero-value ClusterInfo of HEARTBEAT / VALIDATION_PROGRESS events.
	Provider string `json:"provider,omitempty"`
	// Phase is a remote cluster's registration phase, "CLUSTER_PHASE_UNSPECIFIED"
	// for direct clusters. Orthogonal to Status.
	Phase        string `json:"phase,omitempty"`
	Namespace    string `json:"namespace,omitempty"` // Default namespace
	Status       string `json:"status"`              // UNKNOWN, HEALTHY, UNHEALTHY, UNVERIFIED
	Version      string `json:"version,omitempty"`   // K8s version
	ErrorMessage string `json:"errorMessage,omitempty"`
	// Typed sign-in-expired signal:
	// 'CLUSTER_STATUS_REASON_NEEDS_AUTH' / 'CLUSTER_STATUS_REASON_UNSPECIFIED'.
	Reason string `json:"reason,omitempty"`
	// LastCheck is the unix ms of the last health check, omitted when
	// never checked. Scout refreshes it without an event, so on a streamed
	// record it is the time of the last change (types-core.ts lastCheck).
	LastCheck int64 `json:"lastCheck,omitempty"`
	// TunnelReplicas is a partial loss of the server replicas holding a
	// remote cluster's connection; nil — omitted — unless the cluster misses
	// some replica Scout expects it on.
	TunnelReplicas *TunnelReplicas `json:"tunnelReplicas,omitempty"`
}

// TunnelReplicas mirrors types-core.ts TunnelReplicas.
type TunnelReplicas struct {
	Expected  uint32 `json:"expected"`
	Connected uint32 `json:"connected"`
}

// clusterProtoView is the read surface shared by the two near-duplicate Scout
// cluster messages — *scoutv1.Cluster (WatchClusters stream) and
// *scoutv1.ClusterInfo (ListClusters snapshot). Go lacks a union over the two
// generated types, so this local interface (satisfied by both via proto-gen
// getters) keeps the Cluster→frontend mapping in ONE place (parity from a
// single source). reason is mapped here once for both transports' Wails leg.
type clusterProtoView interface {
	GetName() string
	GetServer() string
	GetContext() string
	GetNamespace() string
	GetStatus() scoutv1.ClusterStatus
	GetVersion() string
	GetErrorMessage() string
	GetReason() scoutv1.ClusterStatusReason
	GetId() string
	GetProvider() scoutv1.ClusterProvider
	GetPhase() scoutv1.ClusterPhase
	GetLastCheck() *timestamppb.Timestamp
	GetTunnelReplicas() *scoutv1.TunnelReplicas
}

// buildClusterInfo is the single mapping point for both builders (testable seam).
// All scout→frontend ClusterInfo field copying lives here; every enum is
// normalised here once, for both the snapshot and the stream.
func buildClusterInfo(c clusterProtoView) ClusterInfo {
	return ClusterInfo{
		Name:           c.GetName(),
		Server:         c.GetServer(),
		Context:        c.GetContext(),
		ID:             c.GetId(),
		Provider:       clusterProviderString(c.GetProvider()),
		Phase:          clusterPhaseString(c.GetPhase()),
		Namespace:      c.GetNamespace(),
		Status:         clusterStatusString(c.GetStatus()),
		Version:        c.GetVersion(),
		ErrorMessage:   c.GetErrorMessage(),
		Reason:         clusterStatusReasonString(c.GetReason()),
		LastCheck:      lastCheckMillis(c.GetLastCheck()),
		TunnelReplicas: tunnelReplicas(c.GetTunnelReplicas()),
	}
}

// tunnelReplicas mirrors grpcWeb-mappers-core.ts mapTunnelReplicas: absent, no
// expected replica and a full set are all omitted, so the field always means a
// partial loss.
func tunnelReplicas(replicas *scoutv1.TunnelReplicas) *TunnelReplicas {
	if replicas.GetExpected() == 0 || replicas.GetConnected() >= replicas.GetExpected() {
		return nil
	}
	return &TunnelReplicas{Expected: replicas.GetExpected(), Connected: replicas.GetConnected()}
}

// lastCheckMillis mirrors grpcWeb-mappers-core.ts optionalTimestampMillis: unset and the
// zero instant both mean "never checked" and are omitted.
func lastCheckMillis(timestamp *timestamppb.Timestamp) int64 {
	if timestamp == nil {
		return 0
	}
	if ms := timestamp.AsTime().UnixMilli(); ms > 0 {
		return ms
	}
	return 0
}

// The four enum mappers below are explicit switches rather than bare .String()
// on purpose. .String() of a value the generated Go enum does not name yields
// the number ("5"); and a value it does name can still be missing from the
// hand-maintained string unions of types-core.ts, since the Go enum follows the
// scout in go.mod. Either would reach a store that switches on those unions.
// Each default branch is the one grpcWeb-mappers-core.ts takes, so an unknown
// value lands identically on both transports. A new proto value reaches the
// frontend only once it is added here and to types-core.ts
// (TestClusterEnumMappers_CoverGeneratedValues trips when scout adds one).

// clusterStatusString: unknown → UNKNOWN, parity with gRPC-Web mapClusterStatus.
func clusterStatusString(s scoutv1.ClusterStatus) string {
	switch s {
	case scoutv1.ClusterStatus_CLUSTER_STATUS_HEALTHY,
		scoutv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY,
		scoutv1.ClusterStatus_CLUSTER_STATUS_UNVERIFIED,
		scoutv1.ClusterStatus_CLUSTER_STATUS_DEGRADED: // remote clusters
		return s.String()
	default:
		return scoutv1.ClusterStatus_CLUSTER_STATUS_UNKNOWN.String()
	}
}

// clusterStatusReasonString: unknown → UNSPECIFIED (the auto-clear base),
// parity with gRPC-Web mapClusterStatusReason. The remote clusters' health
// reasons pass through; Desktop never receives them.
func clusterStatusReasonString(r scoutv1.ClusterStatusReason) string {
	switch r {
	case scoutv1.ClusterStatusReason_CLUSTER_STATUS_REASON_NEEDS_AUTH,
		scoutv1.ClusterStatusReason_CLUSTER_STATUS_REASON_TUNNEL_UNAVAILABLE,
		scoutv1.ClusterStatusReason_CLUSTER_STATUS_REASON_GATEWAY_UNAVAILABLE,
		scoutv1.ClusterStatusReason_CLUSTER_STATUS_REASON_API_UNAVAILABLE,
		scoutv1.ClusterStatusReason_CLUSTER_STATUS_REASON_AUTH_REJECTED,
		scoutv1.ClusterStatusReason_CLUSTER_STATUS_REASON_RBAC_MISSING,
		scoutv1.ClusterStatusReason_CLUSTER_STATUS_REASON_ACCESS_REVOKED,
		scoutv1.ClusterStatusReason_CLUSTER_STATUS_REASON_ACCESS_UNAVAILABLE:
		return r.String()
	default:
		return scoutv1.ClusterStatusReason_CLUSTER_STATUS_REASON_UNSPECIFIED.String()
	}
}

// clusterProviderString: only CLUSTER_PROVIDER_REMOTE (a remote cluster) keeps
// that value; UNSPECIFIED
// (an older scout, whose cluster list held kubeconfig clusters only) and any
// value newer than this client become DIRECT. DIRECT is the compatibility
// value of the proto contract: a client that cannot interpret a provider
// treats the record the way an older client does — which is how old clients
// see remote records too.
func clusterProviderString(p scoutv1.ClusterProvider) string {
	if p == scoutv1.ClusterProvider_CLUSTER_PROVIDER_REMOTE {
		return p.String()
	}
	return scoutv1.ClusterProvider_CLUSTER_PROVIDER_DIRECT.String()
}

// clusterPhaseString: unknown → UNSPECIFIED, parity with gRPC-Web
// mapClusterPhase. UNSPECIFIED is also what every direct cluster carries.
func clusterPhaseString(p scoutv1.ClusterPhase) string {
	switch p {
	case scoutv1.ClusterPhase_CLUSTER_PHASE_PENDING,
		scoutv1.ClusterPhase_CLUSTER_PHASE_ACTIVE,
		scoutv1.ClusterPhase_CLUSTER_PHASE_REVOKED,
		scoutv1.ClusterPhase_CLUSTER_PHASE_ERROR:
		return p.String()
	default:
		return scoutv1.ClusterPhase_CLUSTER_PHASE_UNSPECIFIED.String()
	}
}

// ClusterChangeType indicates what changed in MODIFIED event
type ClusterChangeType string

const (
	ChangeTypeUnspecified   ClusterChangeType = "UNSPECIFIED"
	ChangeTypeStatusOnly    ClusterChangeType = "STATUS_ONLY"   // Health status changed
	ChangeTypeMetadata      ClusterChangeType = "METADATA"      // Name, namespace changed
	ChangeTypeConfiguration ClusterChangeType = "CONFIGURATION" // Endpoint, auth changed (critical!)
)

// ValidationProgress mirrors scout's per-pass done/total summary.
//
// The denominator is knowledge only scout has: it is the sum of the four buckets
// validateAllClusters sorts clusters into. Counting UNKNOWN statuses on this side
// would be re-implementing that sort against inputs (auth states, cooldowns) the
// client cannot see.
//
// Done is ABSOLUTE, not an increment: scout's watcher fan-out is non-blocking and
// drops events for a full buffer, so a lost intermediate message has to be
// harmless. Finished is its own field rather than `done == total` because the
// hard-timeout exit ends a pass with work still outstanding.
type ValidationProgress struct {
	Done  int32 `json:"done"`
	Total int32 `json:"total"`
	// Kind is the protobuf enum name: VALIDATION_PASS_KIND_INITIAL / _PERIODIC /
	// _FORCED. The frontend renders only INITIAL; the rest ride along for the
	// "Recheck all" button and for diagnostics.
	Kind     string `json:"kind"`
	Finished bool   `json:"finished"`
	// Skipped is how many REGISTERED clusters the pass did not take at all
	// Before this field the clusters scout drops on
	// the IsBackgroundPaused arm just shrank the denominator, and "49 of 58" was
	// indistinguishable on the wire from "49 of 49".
	//
	// Constant for the whole pass, like Total — both are fixed by the bucket sort
	// before the first worker starts — so ANY event of the pass carries the
	// authoritative value and the terminal one need not be caught.
	//
	// Deliberately NOT folded into Total: Total is what the pass actually does,
	// and done/total has to be able to reach 100%. The identity
	// registered = total + skipped holds WITHIN one pass only.
	Skipped int32 `json:"skipped"`
}

// buildValidationProgress is the single mapping point for scout's per-pass
// progress (testable seam, symmetric with buildClusterInfo above). The struct is
// assembled field by field rather than reusing the proto message, so a new proto
// field reaches the frontend only when it is added HERE — which is how the
// skipped count was once missed.
//
// Caller guarantees p != nil: an event whose action says VALIDATION_PROGRESS but
// carries no payload is a scout-side contract break, and WatchClusters logs it
// rather than forwarding zeroes that would read as a real (empty) pass.
func buildValidationProgress(p *scoutv1.ValidationProgress) *ValidationProgress {
	return &ValidationProgress{
		Done:     p.GetDone(),
		Total:    p.GetTotal(),
		Kind:     p.GetKind().String(),
		Finished: p.GetFinished(),
		Skipped:  p.GetSkipped(),
	}
}

// ClusterEvent represents cluster event for frontend
type ClusterEvent struct {
	Action     string            `json:"action"` // ADDED, MODIFIED, REMOVED, HEARTBEAT, VALIDATION_PROGRESS
	Cluster    ClusterInfo       `json:"cluster"`
	ChangeType ClusterChangeType `json:"changeType,omitempty"` // Only for MODIFIED
	// Progress is set only for VALIDATION_PROGRESS, where Cluster is meaningless.
	Progress *ValidationProgress `json:"progress,omitempty"`
}

// WatchClustersRequest from frontend.
// The legacy `WatchClusters()` had no parameters because the singleton key
// "clusters" was hardcoded; subId-scoping requires the JS caller to mint a
// subId per call, eliminating that singleton entirely.
type WatchClustersRequest struct {
	// subId-scoped lifecycle. See WatchPodLogsRequest comment.
	SubscriptionID  string `json:"subscriptionId"`
	ClientSessionID string `json:"clientSessionId"`
}

// WatchClusters starts watching cluster status changes.
// Per-sub channel "scout:cluster:{subId}" — mirrors WatchPodLogs. The same
// reasoning that made StopWatchApiDiscovery safe to reintroduce applies here
// verbatim (subIds are UUID-unique per call; no key collisions).
func (b *ScoutBackend) WatchClusters(req WatchClustersRequest) error {
	if req.SubscriptionID == "" {
		return fmt.Errorf("WatchClusters: subscriptionId is required")
	}
	if req.ClientSessionID == "" {
		return fmt.Errorf("WatchClusters: clientSessionId is required")
	}
	channelName := fmt.Sprintf("scout:cluster:%s", req.SubscriptionID)
	watchKey := fmt.Sprintf("clusters:%s", req.SubscriptionID)
	fmt.Printf("[Backend] WatchClusters starting for %s\n", watchKey)

	ctx, cancel := context.WithCancel(b.serverCtx)
	done := make(chan struct{})
	if err := b.subs.Register(req.SubscriptionID, req.ClientSessionID, "clusters", cancel, done); err != nil {
		cancel()
		close(done)
		return fmt.Errorf("WatchClusters: registry register failed: %w", err)
	}

	stream, err := b.clusterClient.WatchClusters(ctx, nil)
	if err != nil {
		cancel()
		b.subs.RemoveOnExit(req.SubscriptionID)
		close(done)
		return fmt.Errorf("failed to watch clusters: %w", err)
	}

	go func() {
		defer close(done)
		defer b.subs.RemoveOnExit(req.SubscriptionID)
		defer fmt.Printf("[Backend] WatchClusters goroutine exiting for %s\n", watchKey)

		for {
			event, err := stream.Recv()
			if err != nil {
				if ctx.Err() == nil {
					runtime.EventsEmit(b.wailsCtx, channelName+":error", map[string]string{
						"source":  "clusters",
						"message": err.Error(),
					})
				}
				return
			}

			// HEARTBEAT events don't contain cluster data - send to frontend for zombie detection
			if event.Action == scoutv1.ClusterUpdate_HEARTBEAT {
				runtime.EventsEmit(b.wailsCtx, channelName, ClusterEvent{
					Action: "HEARTBEAT",
				})
				continue
			}

			// Validation-pass progress — no cluster data, like
			// HEARTBEAT. MUST stay ABOVE the nil-Cluster guard below: that guard
			// already discards these events correctly, but it prints a line for
			// each one, and a pass emits one per work item — 59 lines per pass on
			// a 58-cluster kubeconfig, repeating every ValidationInterval forever.
			// It also keeps the read loop free of a synchronous log write per
			// event, which matters because this loop shares scout's 100-slot
			// watcher buffer with the MODIFIED events that carry actual status.
			if event.Action == scoutv1.ClusterUpdate_VALIDATION_PROGRESS {
				p := event.GetProgress()
				if p == nil {
					// Defensive: the action without its payload is a scout-side
					// contract break, not something to forward as zeroes.
					fmt.Printf("[Backend] WatchClusters: VALIDATION_PROGRESS event with nil Progress, skipping\n")
					continue
				}
				runtime.EventsEmit(b.wailsCtx, channelName, ClusterEvent{
					Action:   "VALIDATION_PROGRESS",
					Progress: buildValidationProgress(p),
				})
				continue
			}

			// Guard against nil Cluster in non-HEARTBEAT events
			if event.Cluster == nil {
				fmt.Printf("[Backend] WatchClusters: received %s event with nil Cluster, skipping\n", event.Action)
				continue
			}

			// Convert to frontend-friendly format
			// Map protobuf ChangeType to our ClusterChangeType
			var changeType ClusterChangeType
			switch event.ChangeType {
			case scoutv1.ClusterUpdate_CHANGE_TYPE_STATUS_ONLY:
				changeType = ChangeTypeStatusOnly
			case scoutv1.ClusterUpdate_CHANGE_TYPE_METADATA:
				changeType = ChangeTypeMetadata
			case scoutv1.ClusterUpdate_CHANGE_TYPE_CONFIGURATION:
				changeType = ChangeTypeConfiguration
			default:
				changeType = ChangeTypeUnspecified
			}

			clusterEvent := ClusterEvent{
				Action:     event.Action.String(),
				ChangeType: changeType,
				Cluster:    buildClusterInfo(event.Cluster), // single mapping point (*scoutv1.Cluster)
			}

			runtime.EventsEmit(b.wailsCtx, channelName, clusterEvent)
		}
	}()

	return nil
}

// StopWatchClusters — subId-scoped cancel. Safe against the stale-Stop race —
// see StopWatchApiDiscovery comment in discovery.go for the full rationale
// (subIds eliminate the key-collision race). Was previously a no-arg function
// keyed on the "clusters" singleton; with subId scoping it is now per-call.
func (b *ScoutBackend) StopWatchClusters(subscriptionID string) {
	fmt.Printf("[Backend] StopWatchClusters for %s\n", subscriptionID)
	b.subs.CancelBySubID(subscriptionID)
}

// listClustersTraced guards the E1/E2 startup probes below so they fire for the
// first call only — the one that belongs to boot. ListClusters also runs on
// retry and on revalidation, and a probe on every call would bury the boot line.
var listClustersTraced atomic.Bool

// ListClusters returns current list of clusters (one-shot)
func (b *ScoutBackend) ListClusters() ([]ClusterInfo, error) {
	// E1/E2 — the Go half of the anchor pair. Together with the frontend's
	// D5call/D5resolve these four timestamps split the observed gap between
	// "Scout answered instantly" and "JS handled the answer" into three
	// directions: JS→Go delivery, work in Go, Go→JS delivery. On Windows the
	// last one goes through ExecJS, which marshals onto the UI thread.
	traced := startupFirstCall(&listClustersTraced)
	if traced {
		StartupProbe("E1", "listclusters-enter")
		defer StartupProbe("E2", "listclusters-exit")
	}

	resp, err := b.clusterClient.ListClusters(b.serverCtx, &scoutv1.ListClustersRequest{})
	if err != nil {
		return nil, err
	}

	clusters := make([]ClusterInfo, len(resp.Clusters))
	for i, c := range resp.Clusters {
		clusters[i] = buildClusterInfo(c) // same mapping point as WatchClusters (parity, *scoutv1.ClusterInfo)
	}

	return clusters, nil
}

// ForceRevalidateResult contains the result of a force revalidation request.
type ForceRevalidateResult struct {
	Triggered bool  `json:"triggered"`
	Count     int32 `json:"count"`
}

// ForceRevalidateClusters triggers immediate health revalidation via Scout API.
// clusterName: specific cluster name, or "" to validate all clusters.
// Non-blocking: validation runs in background, results arrive via WatchClusters stream.
func (b *ScoutBackend) ForceRevalidateClusters(clusterName string) (*ForceRevalidateResult, error) {
	resp, err := b.clusterClient.ForceRevalidate(b.serverCtx, &scoutv1.ForceRevalidateRequest{
		ClusterName: clusterName,
	})
	if err != nil {
		return nil, fmt.Errorf("force revalidate failed: %w", err)
	}
	return &ForceRevalidateResult{
		Triggered: resp.ValidationTriggered,
		Count:     resp.ClustersCount,
	}, nil
}

// ProbeCluster — explicit user-initiated probe of a single
// (typically CLUSTER_STATUS_UNVERIFIED) cluster. Synchronous unary RPC;
// Scout enforces a 5s server-side deadline and runs exec credential
// plugins with InteractiveMode=Never. The resulting status (HEALTHY or
// UNHEALTHY) is propagated to all subscribers via the existing
// WatchClusters stream as a MODIFIED event — callers should NOT mutate
// local cluster state from the response here; they only need to know
// whether the probe succeeded so they can clear the per-cluster
// "probing…" UI flag.
//
// We intentionally do NOT proxy the response back to JS (the canonical
// post-probe status arrives via the watch stream). Returning only the
// error keeps the Wails IPC payload minimal and matches the
// frontend-adapter contract: `probeCluster(clusterName): Promise<void>`.
func (b *ScoutBackend) ProbeCluster(clusterName string) error {
	if clusterName == "" {
		return fmt.Errorf("ProbeCluster: clusterName is required")
	}
	resp, err := b.clusterClient.ProbeCluster(b.serverCtx, &scoutv1.ProbeClusterRequest{
		ClusterName: clusterName,
	})
	if err != nil {
		return fmt.Errorf("probe cluster %q: %w", clusterName, err)
	}
	// Scout returns UNHEALTHY + non-empty error_message when the exec
	// plugin fails (auth denied, plugin missing, deadline exceeded, ...).
	// Surface that to JS as an error so the UI can render the message in
	// a tooltip; status itself will also arrive via WatchClusters but the
	// inline error keeps the user feedback tight.
	if resp.Status == scoutv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY && resp.ErrorMessage != "" {
		return fmt.Errorf("%s", resp.ErrorMessage)
	}
	return nil
}
