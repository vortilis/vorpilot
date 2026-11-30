// Package healthserver serves the readiness checks an extension registers
// (/readyz/<name>) on a port of its own — nothing else: no pprof, no debug
// state, no metrics — so a probe needs neither the debug server nor the
// metrics port. Off unless SCOUT_HEALTH_PORT is set.
package healthserver

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"sync"
	"time"

	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// readHeaderTimeout bounds a slow client; a probe is one short GET.
const readHeaderTimeout = 10 * time.Second

// Server serves the registered readiness checks.
type Server struct {
	server *http.Server
	logger *logpkg.Logger

	mu     sync.RWMutex
	checks map[string]func() string
}

// New returns a server on port; nil when port is 0 (disabled).
func New(port int, logger *logpkg.Logger) *Server {
	if port == 0 {
		return nil
	}
	s := &Server{logger: logger, checks: make(map[string]func() string)}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /readyz/{name}", s.handleReadiness)
	s.server = &http.Server{
		Addr:              fmt.Sprintf(":%d", port),
		Handler:           mux,
		ReadHeaderTimeout: readHeaderTimeout,
	}
	return s
}

// ConfigureReadiness serves /readyz/<name> from check, a non-blocking snapshot
// that answers "READY" (200) or a stable, non-secret reason code (503) — the
// same contract as the debug server's. A name configured twice keeps its first
// check. Safe while serving.
func (s *Server) ConfigureReadiness(name string, check func() string) {
	if s == nil || check == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.checks[name]; !exists {
		s.checks[name] = check
	}
}

func (s *Server) handleReadiness(w http.ResponseWriter, r *http.Request) {
	s.mu.RLock()
	check := s.checks[r.PathValue("name")]
	s.mu.RUnlock()
	if check == nil {
		http.NotFound(w, r)
		return
	}
	reason := check()
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	if reason == "READY" {
		w.WriteHeader(http.StatusOK)
	} else {
		w.WriteHeader(http.StatusServiceUnavailable)
	}
	_, _ = w.Write([]byte(reason + "\n"))
}

// Start listens and serves until ctx ends; it returns once the listener is
// closed. A listen error is returned at once.
func (s *Server) Start(ctx context.Context) error {
	listener, err := net.Listen("tcp", s.server.Addr)
	if err != nil {
		return fmt.Errorf("health server listen on %s: %w", s.server.Addr, err)
	}
	s.logger.TypedWithFields(logpkg.LogTypeHTTP, map[string]any{"addr": s.server.Addr}).Info("Health server started")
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

// Stop shuts the server down, waiting briefly for a probe in flight.
func (s *Server) Stop() error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return s.server.Shutdown(ctx)
}
