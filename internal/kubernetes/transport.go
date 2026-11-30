// Package kubernetes — contextual HTTP transport wrapper for Kubernetes API requests.
//
// Wraps http.RoundTripper to add cluster context (cluster_id, method, URL) to
// HTTP error logs. On error, logs via Scout structured logger only: a second
// raw copy on stderr would reach a log collector as a duplicate without a level.
// Every round trip also counts in the per-cluster Kubernetes API metrics
// (ops.ObserveKubeAPI): each config Scout builds for a cluster carries this
// transport exactly once.
//
// Usage:
//
//	restConfig.WrapTransport = func(rt http.RoundTripper) http.RoundTripper {
//	    return NewContextualTransport(rt, clusterID, logger)
//	}
package kubernetes

import (
	"net/http"
	"time"

	"vortilis.com/vorpilot/internal/observability/ops"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// contextualTransport wraps http.RoundTripper with cluster context for error logging.
// Transparent: successful requests pass through unchanged.
type contextualTransport struct {
	base      http.RoundTripper
	clusterID string
	logger    *logpkg.Logger
}

// NewContextualTransport creates a transport wrapper that logs HTTP errors with cluster context.
// The wrapper is transparent for successful requests — only errors trigger logging.
func NewContextualTransport(base http.RoundTripper, clusterID string, logger *logpkg.Logger) http.RoundTripper {
	return &contextualTransport{
		base:      base,
		clusterID: clusterID,
		logger:    logger,
	}
}

// RoundTrip executes the HTTP request and logs errors with cluster context.
func (t *contextualTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	start := time.Now()
	resp, err := t.base.RoundTrip(req)
	ops.ObserveKubeAPI(t.clusterID, req, resp, err, time.Since(start))
	if err != nil {
		method := req.Method
		url := req.URL.String()

		// Log via Scout structured logger
		t.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster_id": t.clusterID,
			"method":     method,
			"url":        url,
			"error":      err.Error(),
		}).Error("HTTP request failed")
	}

	return resp, err
}
