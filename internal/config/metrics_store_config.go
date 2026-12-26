// Package config - metrics_store_config.go
//
// MetricsStoreConfig drives the metrics-store source of Cluster Dashboard:
// Scout finds a Prometheus-compatible store in a cluster
// (Prometheus, VictoriaMetrics, Thanos / Mimir / Cortex query API), reads node
// CPU / memory / disk and PVC usage from it through the API server's service
// proxy, and keeps one result per cluster for every viewer. The kubelet
// /stats/summary path stays the fallback. The usage history of detail pages
// (MetricsHistoryConfig) reads the same store. Every limit here
// bounds work done against a store Scout does not own.
package config

import (
	"fmt"
	"time"
)

// MetricsStoreConfig — see the package comment.
type MetricsStoreConfig struct {
	// Enabled turns the metrics-store source on. Off: GetClusterUsage answers
	// "disabled" and Cluster Dashboard reads kubelet as before.
	// Default: true. ENV: SCOUT_METRICS_STORE_ENABLED
	Enabled bool `json:"enabled"`

	// CacheTTL: how long one collected result serves every viewer of a cluster.
	// Default: 30s. ENV: SCOUT_METRICS_STORE_CACHE_TTL
	CacheTTL time.Duration `json:"cache_ttl"`

	// IdleTTL: a cluster nobody asked about for this long is forgotten (result,
	// detected store, backoff). Default: 10m. ENV: SCOUT_METRICS_STORE_IDLE_TTL
	IdleTTL time.Duration `json:"idle_ttl"`

	// RedetectInterval: a found store is looked for again after this long, so
	// a store installed, moved or removed meanwhile is noticed.
	// Default: 10m. ENV: SCOUT_METRICS_STORE_REDETECT_INTERVAL
	RedetectInterval time.Duration `json:"redetect_interval"`

	// RetryBackoffMin / RetryBackoffMax: after a detection or collection that
	// found nothing usable, the next attempt waits min, doubling up to max, so
	// a broken store is not probed on every request.
	// Defaults: 30s / 10m. ENV: SCOUT_METRICS_STORE_RETRY_BACKOFF_MIN, SCOUT_METRICS_STORE_RETRY_BACKOFF_MAX
	RetryBackoffMin time.Duration `json:"retry_backoff_min"`
	RetryBackoffMax time.Duration `json:"retry_backoff_max"`

	// DetectWait caps how long a request waits for a detection in progress;
	// past it the request answers "detecting" (the client reads kubelet) and
	// the detection finishes for the next request.
	// Default: 3s. ENV: SCOUT_METRICS_STORE_DETECT_WAIT
	DetectWait time.Duration `json:"detect_wait"`

	// FillTimeout bounds one fill — detection plus collection — as a whole.
	// Default: 60s. ENV: SCOUT_METRICS_STORE_FILL_TIMEOUT
	FillTimeout time.Duration `json:"fill_timeout"`

	// QueryTimeout bounds one query; it is also sent to the store as the
	// query's own timeout. Default: 10s. ENV: SCOUT_METRICS_STORE_QUERY_TIMEOUT
	QueryTimeout time.Duration `json:"query_timeout"`

	// MaxResponseBytes caps the body read from one query answer.
	// Default: 8 MiB. ENV: SCOUT_METRICS_STORE_MAX_RESPONSE_BYTES
	MaxResponseBytes int `json:"max_response_bytes"`

	// MaxCandidates caps the stores probed in one detection.
	// Default: 8. ENV: SCOUT_METRICS_STORE_MAX_CANDIDATES
	MaxCandidates int `json:"max_candidates"`

	// RateWindow is the rate() window of CPU usage. It must cover at least four
	// scrape intervals of the store; 5m does for scrape intervals up to 75s.
	// Default: 5m. ENV: SCOUT_METRICS_STORE_RATE_WINDOW
	RateWindow time.Duration `json:"rate_window"`

	// StaleAfter: a node whose newest sample is older than this is not covered
	// by the store, and the client reads that node from kubelet.
	// Default: 3m. ENV: SCOUT_METRICS_STORE_STALE_AFTER
	StaleAfter time.Duration `json:"stale_after"`

	// QueryTimeoutMargin: the timeout sent to the store is the query's own
	// minus this, so that the store's answer to a query it gave up on (503,
	// 422) still arrives before Scout stops waiting and can be told apart from
	// a store that is down.
	// Default: 2s. ENV: SCOUT_METRICS_STORE_QUERY_TIMEOUT_MARGIN
	QueryTimeoutMargin time.Duration `json:"query_timeout_margin"`

	History MetricsHistoryConfig `json:"history"`
}

// MetricsHistoryConfig drives the usage history of detail pages:
// range queries over one object's pods, a node or a claim, built by Scout from
// the object (never a client's PromQL) against the store found for Cluster
// Dashboard.
type MetricsHistoryConfig struct {
	// Points: about this many points per chart; the step is the window divided
	// by it. At most 11000 (Prometheus refuses more points per series).
	// Default: 120 — a chart draws a bar per point, and at 120 a bar is wide
	// enough on a detail page to leave a visible gap to the next.
	// ENV: SCOUT_METRICS_STORE_HISTORY_POINTS
	Points int `json:"points"`

	// MinStep: the step is never shorter than this (one scrape interval or
	// more). Default: 15s. ENV: SCOUT_METRICS_STORE_HISTORY_MIN_STEP
	MinStep time.Duration `json:"min_step"`

	// Timeout bounds one range query; it is longer than QueryTimeout because a
	// week of a large workload is heavier than an instant query.
	// Default: 30s. ENV: SCOUT_METRICS_STORE_HISTORY_TIMEOUT
	Timeout time.Duration `json:"timeout"`

	// CacheEntries caps the cached histories across clusters (LRU). One entry
	// is one object, window and step-aligned end; it lives one step.
	// Default: 256. ENV: SCOUT_METRICS_STORE_HISTORY_CACHE_ENTRIES
	CacheEntries int `json:"cache_entries"`

	// MaxConcurrent caps the histories computed at once per cluster; a request
	// past it waits up to BusyWait, then is refused as busy. MaxWaiting caps
	// the histories waiting so per cluster; past it a request is refused at
	// once. Defaults: 4 / 2s / 16. ENV: SCOUT_METRICS_STORE_HISTORY_MAX_CONCURRENT,
	// SCOUT_METRICS_STORE_HISTORY_BUSY_WAIT, SCOUT_METRICS_STORE_HISTORY_MAX_WAITING
	MaxConcurrent int           `json:"max_concurrent"`
	BusyWait      time.Duration `json:"busy_wait"`
	MaxWaiting    int           `json:"max_waiting"`

	// ReadTimeout bounds the reads of an object for its history: the caller's
	// get of it and the lists its pods are found from.
	// Default: 10s. ENV: SCOUT_METRICS_STORE_HISTORY_READ_TIMEOUT
	ReadTimeout time.Duration `json:"read_timeout"`

	// PodSetTTL / PodSetEntries: how long the pods of an object (its ReplicaSets,
	// current pods, their requests) are reused, and how many objects are kept.
	// Defaults: 30s / 256. ENV: SCOUT_METRICS_STORE_HISTORY_PODSET_TTL, SCOUT_METRICS_STORE_HISTORY_PODSET_ENTRIES
	PodSetTTL     time.Duration `json:"podset_ttl"`
	PodSetEntries int           `json:"podset_entries"`

	// NodeLabelsTTL: how long the labels of a cluster's nodes, and which of them
	// the store has, are reused. A read lists every node, so it is kept longer
	// than a history lives; a label just exported shows this much later at most.
	// Default: 2m. ENV: SCOUT_METRICS_STORE_HISTORY_NODE_LABELS_TTL
	NodeLabelsTTL time.Duration `json:"node_labels_ttl"`

	// MaxRevisions caps the ReplicaSets of a Deployment whose pods are named in
	// one query, newest first. Default: 20. ENV: SCOUT_METRICS_STORE_HISTORY_MAX_REVISIONS
	MaxRevisions int `json:"max_revisions"`

	// MaxPatternBytes caps the pod name pattern of an object, counted as
	// quoted in the query. The pattern appears up to ten times in one query
	// (requests / limits with their phase and sidecar joins), the namespace
	// twenty times, and VictoriaMetrics refuses queries longer than 16 KiB by
	// default (-search.maxQueryLen): 1100 keeps such a query under it even in a
	// 63-character namespace. Past it, older ReplicaSets are left out.
	// Default: 1100. ENV: SCOUT_METRICS_STORE_HISTORY_MAX_PATTERN_BYTES
	MaxPatternBytes int `json:"max_pattern_bytes"`

	// MaxRestartSeries / MaxEvents: restart counters read per history (one per
	// pod and container) and restart marks returned, newest kept.
	// Defaults: 500 / 200. ENV: SCOUT_METRICS_STORE_HISTORY_MAX_RESTART_SERIES, SCOUT_METRICS_STORE_HISTORY_MAX_EVENTS
	MaxRestartSeries int `json:"max_restart_series"`
	MaxEvents        int `json:"max_events"`

	// ForecastWindow: the slope of a claim's free space is taken over this long.
	// ForecastHorizon: a claim filling later than this gets no forecast.
	// Defaults: 6h / 2160h (90 days). ENV: SCOUT_METRICS_STORE_HISTORY_FORECAST_WINDOW, SCOUT_METRICS_STORE_HISTORY_FORECAST_HORIZON
	ForecastWindow  time.Duration `json:"forecast_window"`
	ForecastHorizon time.Duration `json:"forecast_horizon"`
}

func defaultMetricsStoreConfig() MetricsStoreConfig {
	return MetricsStoreConfig{
		Enabled:          true,
		CacheTTL:         30 * time.Second,
		IdleTTL:          10 * time.Minute,
		RedetectInterval: 10 * time.Minute,
		RetryBackoffMin:  30 * time.Second,
		RetryBackoffMax:  10 * time.Minute,
		DetectWait:       3 * time.Second,
		FillTimeout:      60 * time.Second,
		QueryTimeout:     10 * time.Second,
		MaxResponseBytes: 8 << 20,
		MaxCandidates:    8,
		RateWindow:       5 * time.Minute,
		StaleAfter:       3 * time.Minute,

		QueryTimeoutMargin: 2 * time.Second,
		History: MetricsHistoryConfig{
			Points:           120,
			MinStep:          15 * time.Second,
			Timeout:          30 * time.Second,
			CacheEntries:     256,
			MaxConcurrent:    4,
			BusyWait:         2 * time.Second,
			MaxWaiting:       16,
			ReadTimeout:      10 * time.Second,
			PodSetTTL:        30 * time.Second,
			PodSetEntries:    256,
			NodeLabelsTTL:    2 * time.Minute,
			MaxRevisions:     20,
			MaxPatternBytes:  1100,
			MaxRestartSeries: 500,
			MaxEvents:        200,
			ForecastWindow:   6 * time.Hour,
			ForecastHorizon:  90 * 24 * time.Hour,
		},
	}
}

func (env envSource) loadMetricsStoreConfig(config *MetricsStoreConfig) {
	config.Enabled = env.getEnvBool("SCOUT_METRICS_STORE_ENABLED", config.Enabled)
	env.loadPositiveDurationEnv("SCOUT_METRICS_STORE_CACHE_TTL", &config.CacheTTL)
	env.loadPositiveDurationEnv("SCOUT_METRICS_STORE_IDLE_TTL", &config.IdleTTL)
	env.loadPositiveDurationEnv("SCOUT_METRICS_STORE_REDETECT_INTERVAL", &config.RedetectInterval)
	env.loadPositiveDurationEnv("SCOUT_METRICS_STORE_RETRY_BACKOFF_MIN", &config.RetryBackoffMin)
	env.loadPositiveDurationEnv("SCOUT_METRICS_STORE_RETRY_BACKOFF_MAX", &config.RetryBackoffMax)
	env.loadPositiveDurationEnv("SCOUT_METRICS_STORE_DETECT_WAIT", &config.DetectWait)
	env.loadPositiveDurationEnv("SCOUT_METRICS_STORE_FILL_TIMEOUT", &config.FillTimeout)
	env.loadPositiveDurationEnv("SCOUT_METRICS_STORE_QUERY_TIMEOUT", &config.QueryTimeout)
	env.loadPositiveIntEnv("SCOUT_METRICS_STORE_MAX_RESPONSE_BYTES", &config.MaxResponseBytes)
	env.loadPositiveIntEnv("SCOUT_METRICS_STORE_MAX_CANDIDATES", &config.MaxCandidates)
	env.loadPositiveDurationEnv("SCOUT_METRICS_STORE_RATE_WINDOW", &config.RateWindow)
	env.loadPositiveDurationEnv("SCOUT_METRICS_STORE_STALE_AFTER", &config.StaleAfter)
	env.loadNonNegativeDurationEnv("SCOUT_METRICS_STORE_QUERY_TIMEOUT_MARGIN", &config.QueryTimeoutMargin)

	history := &config.History
	env.loadPositiveIntEnv("SCOUT_METRICS_STORE_HISTORY_POINTS", &history.Points)
	env.loadPositiveDurationEnv("SCOUT_METRICS_STORE_HISTORY_MIN_STEP", &history.MinStep)
	env.loadPositiveDurationEnv("SCOUT_METRICS_STORE_HISTORY_TIMEOUT", &history.Timeout)
	env.loadPositiveIntEnv("SCOUT_METRICS_STORE_HISTORY_CACHE_ENTRIES", &history.CacheEntries)
	env.loadPositiveIntEnv("SCOUT_METRICS_STORE_HISTORY_MAX_CONCURRENT", &history.MaxConcurrent)
	env.loadPositiveDurationEnv("SCOUT_METRICS_STORE_HISTORY_BUSY_WAIT", &history.BusyWait)
	env.loadPositiveIntEnv("SCOUT_METRICS_STORE_HISTORY_MAX_WAITING", &history.MaxWaiting)
	env.loadPositiveDurationEnv("SCOUT_METRICS_STORE_HISTORY_READ_TIMEOUT", &history.ReadTimeout)
	env.loadPositiveDurationEnv("SCOUT_METRICS_STORE_HISTORY_PODSET_TTL", &history.PodSetTTL)
	env.loadPositiveIntEnv("SCOUT_METRICS_STORE_HISTORY_PODSET_ENTRIES", &history.PodSetEntries)
	env.loadPositiveDurationEnv("SCOUT_METRICS_STORE_HISTORY_NODE_LABELS_TTL", &history.NodeLabelsTTL)
	env.loadPositiveIntEnv("SCOUT_METRICS_STORE_HISTORY_MAX_REVISIONS", &history.MaxRevisions)
	env.loadPositiveIntEnv("SCOUT_METRICS_STORE_HISTORY_MAX_PATTERN_BYTES", &history.MaxPatternBytes)
	env.loadPositiveIntEnv("SCOUT_METRICS_STORE_HISTORY_MAX_RESTART_SERIES", &history.MaxRestartSeries)
	env.loadPositiveIntEnv("SCOUT_METRICS_STORE_HISTORY_MAX_EVENTS", &history.MaxEvents)
	env.loadPositiveDurationEnv("SCOUT_METRICS_STORE_HISTORY_FORECAST_WINDOW", &history.ForecastWindow)
	env.loadPositiveDurationEnv("SCOUT_METRICS_STORE_HISTORY_FORECAST_HORIZON", &history.ForecastHorizon)
}

// maxHistoryPoints is Prometheus' limit of points per series of a range query.
const maxHistoryPoints = 11000

// Validate refuses relations that would make the source misbehave: a backoff
// whose ceiling is below its floor, a query that may outlast its fill, a
// request that waits longer than a fill may run.
func (c MetricsStoreConfig) Validate() error {
	if c.RetryBackoffMax < c.RetryBackoffMin {
		return fmt.Errorf("SCOUT_METRICS_STORE_RETRY_BACKOFF_MAX (%s) is below SCOUT_METRICS_STORE_RETRY_BACKOFF_MIN (%s)",
			c.RetryBackoffMax, c.RetryBackoffMin)
	}
	if c.QueryTimeout >= c.FillTimeout {
		return fmt.Errorf("SCOUT_METRICS_STORE_QUERY_TIMEOUT (%s) must be below SCOUT_METRICS_STORE_FILL_TIMEOUT (%s)",
			c.QueryTimeout, c.FillTimeout)
	}
	if c.DetectWait >= c.FillTimeout {
		return fmt.Errorf("SCOUT_METRICS_STORE_DETECT_WAIT (%s) must be below SCOUT_METRICS_STORE_FILL_TIMEOUT (%s)",
			c.DetectWait, c.FillTimeout)
	}
	if c.QueryTimeoutMargin >= c.QueryTimeout {
		return fmt.Errorf("SCOUT_METRICS_STORE_QUERY_TIMEOUT_MARGIN (%s) must be below SCOUT_METRICS_STORE_QUERY_TIMEOUT (%s)",
			c.QueryTimeoutMargin, c.QueryTimeout)
	}
	if c.QueryTimeout >= c.History.Timeout {
		return fmt.Errorf("SCOUT_METRICS_STORE_QUERY_TIMEOUT (%s) must be below SCOUT_METRICS_STORE_HISTORY_TIMEOUT (%s)",
			c.QueryTimeout, c.History.Timeout)
	}
	if c.History.Points > maxHistoryPoints {
		return fmt.Errorf("SCOUT_METRICS_STORE_HISTORY_POINTS (%d) is above %d, the most points a store returns per series",
			c.History.Points, maxHistoryPoints)
	}
	return nil
}
