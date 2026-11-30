// Package perf holds Scout's performance metrics: the always-on
// level A counters and the level B timings that only exist when enabled.
//
// Level A is cheap enough for production: atomic counter increments, no clock
// reads on hot paths, labels bounded by resource type and operation (never by
// object, and by cluster only where noted). Level B (SCOUT_PERF_DETAIL) adds
// duration histograms and a per-cluster breakdown; when it is off the
// histograms are not registered and nothing is timed.
//
// The metrics are package-level so the informer, subscription and metrics
// packages can count without importing observability/metrics (that package
// imports them). Register adds them to the process registry once.
package perf

import (
	"sync/atomic"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

// Formats of an informer's LIST and WATCH.
const (
	FormatJSON     = "json"
	FormatProtobuf = "protobuf"
)

// Cache read operations.
const (
	ReadListCopies = "list_copies"
	// pod records for the aggregators' recalculations; a compact pod is decoded
	// once per version for its summary
	ReadPodSummaries = "pod_summaries"
	// node and phase of every pod for the per-poll passes; a compact pod is
	// not decoded
	ReadPodPlacements = "pod_placements"
	ReadGetObject     = "get_object"
	ReadGetField      = "get_field"
	ReadExists        = "exists" // key lookup, nothing decoded
	ReadHandlerCall   = "handler_delivery"
)

// Consumers and stages of scout_event_object_copies_total.
const (
	CopyConsumerTypedPod     = "typed_pod"    // a TypedPodHandler: the metrics aggregators
	CopyConsumerHandler      = "handler"      // any other handler the bridge copies for
	CopyConsumerSubscription = "subscription" // a subscription decoding a stored object itself

	CopyStageAdd       = "add"
	CopyStageUpdateOld = "update_old"
	CopyStageUpdateNew = "update_new"
	CopyStageResync    = "resync" // an update handing the same stored object as old and new
	CopyStageDelete    = "delete"
	CopyStageFilter    = "filter" // decoded to evaluate a label or field selector
	// A subscription's live event (informer.DecodedShared): send is a decode
	// this subscription made, decode_failed one that failed; shared and
	// shared_failed are not copies — the decode (or failure) of another
	// subscription, taken as it is; collected counts a remembered decode found
	// already freed (the decode that replaces it counts as send or shared).
	CopyStageSend         = "send"
	CopyStageDecodeFailed = "decode_failed"
	CopyStageShared       = "shared"
	CopyStageSharedFailed = "shared_failed"
	CopyStageCollected    = "collected"
	// Decodes outside the live path, each the subscription's own: the replay of
	// a source in error, the drain of the initial send's buffer.
	CopyStageSendReplay = "send_replay"
	CopyStageSendDrain  = "send_drain"
)

// Reasons an informer's reflector is rebuilt.
const (
	RebuildRevive  = "revive"
	RebuildRefresh = "refresh"
	RebuildSwap    = "swap"
)

var (
	// InformerLists counts LIST calls of informer reflectors (first list and relists).
	InformerLists = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "scout_informer_list_total",
		Help: "Successful LIST calls of informer reflectors, by resource type and wire format.",
	}, []string{"resource", "format"})

	// InformerListErrors counts the LIST calls that failed (timeouts included):
	// a relist loop against a slow API server shows up here, not in InformerLists.
	InformerListErrors = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "scout_informer_list_errors_total",
		Help: "Failed LIST calls of informer reflectors, timeouts included, by resource type and wire format.",
	}, []string{"resource", "format"})

	// InformerProtobufFallbacks counts the cluster/resource pairs switched from
	// protobuf to JSON: a built-in type the server or client-go cannot
	// carry in protobuf. Each pair counts once per process.
	InformerProtobufFallbacks = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "scout_informer_protobuf_fallbacks_total",
		Help: "Informer cluster/resource pairs switched from protobuf to JSON, by resource type and reason.",
	}, []string{"resource", "reason"})

	// InformerListObjects counts the objects those LIST calls returned.
	InformerListObjects = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "scout_informer_list_objects_total",
		Help: "Objects returned by informer LIST calls, by resource type and wire format.",
	}, []string{"resource", "format"})

	// InformerWatchEvents counts watch events received by informers.
	InformerWatchEvents = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "scout_informer_watch_events_total",
		Help: "Watch events received by informers, by resource type and event type.",
	}, []string{"resource", "type"})

	// InformerRebuilds counts reflector rebuilds and client swaps.
	InformerRebuilds = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "scout_informer_rebuilds_total",
		Help: "Informer reflector rebuilds (revive, credential refresh) and client swaps, by resource type.",
	}, []string{"resource", "reason"})

	// CacheReads counts reads of informer caches.
	CacheReads = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "scout_cache_reads_total",
		Help: "Reads of informer caches, by resource type and operation.",
	}, []string{"resource", "op"})

	// CacheReadObjects counts the objects those reads handed out.
	CacheReadObjects = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "scout_cache_read_objects_total",
		Help: "Objects handed out by informer cache reads, by resource type and operation.",
	}, []string{"resource", "op"})

	// EventObjectCopies counts the objects the informer event path decoded or
	// copied for its consumers: exact, one per object built.
	EventObjectCopies = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "scout_event_object_copies_total",
		Help: "Objects decoded or copied for informer event consumers, by resource type, consumer and stage; the stages shared, shared_failed and collected count a reuse, not a copy.",
	}, []string{"resource", "consumer", "stage"})

	// PodSummaryComputes counts pod summaries computed for the aggregators'
	// recalculations: result ok, or failed (the pod does not
	// decode). A compact pod's summary is computed once per version; with the
	// compact cache off, on every pass.
	PodSummaryComputes = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "scout_pod_summary_computes_total",
		Help: "Pod summaries computed for the metrics aggregators' recalculations, by result (ok, failed).",
	}, []string{"result"})

	// BulkSyncPasses counts subscription bulk sync passes.
	BulkSyncPasses = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "scout_bulk_sync_passes_total",
		Help: "Subscription bulk sync passes, by resource type.",
	}, []string{"resource"})

	// BulkSyncObjects counts objects a bulk sync pass sent or skipped.
	BulkSyncObjects = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "scout_bulk_sync_objects_total",
		Help: "Objects in subscription bulk sync passes, by resource type and result (sent, skipped).",
	}, []string{"resource", "result"})

	// SubscriptionEventsDropped counts events a subscription failed to deliver:
	// path live, enrichment, bulk_buffer, send_error.
	SubscriptionEventsDropped = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "scout_subscription_events_dropped_total",
		Help: "Events a subscription failed to deliver, by where they were lost.",
	}, []string{"path"})

	// SubscriptionRepairs counts subscription repairs against the informer
	// cache: trigger periodic, dropped; outcome clean, repaired,
	// resync, skipped.
	SubscriptionRepairs = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "scout_subscription_repair_total",
		Help: "Subscription repairs against the informer cache, by trigger and outcome.",
	}, []string{"trigger", "outcome"})

	// InformerIdentityFallbacks counts subscriptions whose informers do not
	// read as an identity chosen from the grants: read with every group of the
	// caller, by the reason the grant source gave
	// (access.IdentityDecision.Fallback), or refused for now because the grants
	// could not be read yet (reason index_cold, the core's own).
	InformerIdentityFallbacks = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "scout_informer_identity_fallbacks_total",
		Help: "Subscriptions not read as an identity chosen from the grants: read with every group of the caller (reason from the grant source) or refused for now (index_cold).",
	}, []string{"reason"})

	// SubscriptionRekeys counts informer identity changes of open subscriptions
	// after a binding change: result swapped, member_swapped, kept
	// (the swap could not be made now), superseded.
	SubscriptionRekeys = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "scout_subscription_rekeys_total",
		Help: "Informer identity changes of open subscriptions after a binding change, by result.",
	}, []string{"result"})

	// AccessPersonalLayers is the number of personal layers of access scopes:
	// callers whose own bindings add to their groups set's scope.
	AccessPersonalLayers = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "scout_access_personal_layers",
		Help: "Personal layers of access scopes: callers whose own bindings add to their groups' scope.",
	})

	// AccessScopeEvaluations counts access scope evaluations: kind
	// group (a groups set's) or personal (a caller's layer); result ok (every
	// review answered), partial (some failed), failed.
	AccessScopeEvaluations = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "scout_access_scope_evaluations_total",
		Help: "Access scope evaluations, by kind (group, personal) and result.",
	}, []string{"kind", "result"})

	// AccessScopeCarriedNamespaces counts namespaces whose review failed and
	// whose last known state an evaluation carried over instead, by
	// kind (group, personal).
	AccessScopeCarriedNamespaces = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "scout_access_scope_carried_namespaces_total",
		Help: "Namespaces whose review failed and whose last known state an access scope evaluation carried over, by kind.",
	}, []string{"kind"})

	// SubscriptionRepairObjects counts objects a repair sent again: action
	// added, modified, deleted.
	SubscriptionRepairObjects = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "scout_subscription_repair_objects_total",
		Help: "Objects a subscription repair sent again, by action.",
	}, []string{"action"})
)

// Level B histograms; registered only when detail is enabled.
var (
	InformerListDuration = prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "scout_informer_list_duration_seconds",
		Help:    "Duration of informer LIST calls including decoding, by cluster name, resource type and format.",
		Buckets: prometheus.ExponentialBuckets(0.005, 2, 12),
	}, []string{"target_cluster", "resource", "format"})

	BulkSyncDuration = prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "scout_bulk_sync_duration_seconds",
		Help:    "Duration of subscription bulk sync passes, by resource type.",
		Buckets: prometheus.ExponentialBuckets(0.001, 2, 14),
	}, []string{"resource"})

	AggregatorPassDuration = prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "scout_aggregator_pass_duration_seconds",
		Help:    "Duration of metrics aggregator recalculation passes over the cache, by aggregator.",
		Buckets: prometheus.ExponentialBuckets(0.001, 2, 14),
	}, []string{"aggregator"})
)

var detail atomic.Bool

// SetDetail turns level B on or off; call once at startup, before Register.
func SetDetail(on bool) { detail.Store(on) }

// Detail reports whether level B is on.
func Detail() bool { return detail.Load() }

// Start returns the start of a level B timing, or the zero time when level B
// is off (no clock read). Pair it with ObserveSince.
func Start() time.Time {
	if !detail.Load() {
		return time.Time{}
	}
	return time.Now()
}

// ObserveSince records the time since start in vec under labels, if start came
// from Start with level B on. The label lookup happens only then.
func ObserveSince(vec *prometheus.HistogramVec, start time.Time, labels ...string) {
	if start.IsZero() {
		return
	}
	vec.WithLabelValues(labels...).Observe(time.Since(start).Seconds())
}

// Collectors returns the metrics to register: level A always, level B only
// when detail is on.
func Collectors() []prometheus.Collector {
	out := []prometheus.Collector{
		InformerLists, InformerListErrors, InformerProtobufFallbacks, InformerListObjects, InformerWatchEvents, InformerRebuilds,
		CacheReads, CacheReadObjects, EventObjectCopies, PodSummaryComputes, BulkSyncPasses, BulkSyncObjects,
		SubscriptionEventsDropped, SubscriptionRepairs, SubscriptionRepairObjects,
		InformerIdentityFallbacks, SubscriptionRekeys, AccessPersonalLayers, AccessScopeEvaluations,
		AccessScopeCarriedNamespaces,
	}
	if detail.Load() {
		out = append(out, InformerListDuration, BulkSyncDuration, AggregatorPassDuration)
	}
	return out
}
