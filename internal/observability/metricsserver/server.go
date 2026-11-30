// Package metricsserver serves the process's Prometheus registry on a port of
// its own: /metrics only — no pprof, no debug state — so a Server
// hub can be scraped without turning the debug server on (that is a restart and
// exposes far more). Off unless SCOUT_METRICS_PORT is set.
package metricsserver

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// readHeaderTimeout bounds a slow client; a scrape is one short GET.
const readHeaderTimeout = 10 * time.Second

// Server serves /metrics of one registry.
type Server struct {
	server *http.Server
	logger *logpkg.Logger
}

// New returns a server for gatherer on port (a registry, usually through
// metrics.WithRole); nil when port is 0 (disabled).
func New(port int, gatherer prometheus.Gatherer, logger *logpkg.Logger) *Server {
	if port == 0 || gatherer == nil {
		return nil
	}
	mux := http.NewServeMux()
	mux.Handle("/metrics", promhttp.HandlerFor(gatherer, promhttp.HandlerOpts{}))
	return &Server{
		server: &http.Server{
			Addr:              fmt.Sprintf(":%d", port),
			Handler:           mux,
			ReadHeaderTimeout: readHeaderTimeout,
		},
		logger: logger,
	}
}

// Start listens and serves until ctx ends; it returns once the listener is
// closed. A listen error is returned at once.
func (s *Server) Start(ctx context.Context) error {
	listener, err := net.Listen("tcp", s.server.Addr)
	if err != nil {
		return fmt.Errorf("metrics server listen on %s: %w", s.server.Addr, err)
	}
	s.logger.TypedWithFields(logpkg.LogTypeHTTP, map[string]any{"addr": s.server.Addr}).Info("Metrics server started")
	done := make(chan error, 1)
	go func() { done <- s.server.Serve(listener) }()
	select {
	case <-ctx.Done():
		return s.Stop()
	case err := <-done:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	}
}

// Stop shuts the server down, waiting briefly for a scrape in flight.
func (s *Server) Stop() error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return s.server.Shutdown(ctx)
}
