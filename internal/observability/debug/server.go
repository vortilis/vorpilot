// Package debug provides an HTTP server for debugging and monitoring Scout.
//
// Package files:
//   - server.go         (this file): DebugServer struct, Config, constructor,
//     route setup, Start/Shutdown, middleware
//   - server_handlers.go: JSON endpoint handlers (state, pollers, clusters,
//     discovery, kubelet-stats, root) + state types/collectors
//   - server_health.go:   health endpoint + component health probes
//   - server_pprof.go:    pprof profiling endpoints (goroutine, heap, cpu, etc.)
//   - sessions.go:        /debug/sessions handler
package debug

import (
	"context"
	"fmt"
	"net/http"
	_ "net/http/pprof" // Import for pprof endpoints
	"sync"
	"time"

	"github.com/gorilla/mux"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	cmetrics "vortilis.com/vorpilot/internal/core/metrics"
	"vortilis.com/vorpilot/internal/core/session"
	"vortilis.com/vorpilot/internal/core/subscription"
	"vortilis.com/vorpilot/internal/kubernetes"
	"vortilis.com/vorpilot/internal/kubernetes/informer"
	"vortilis.com/vorpilot/internal/observability/metrics"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// DebugServer provides HTTP endpoints for debugging and monitoring Scout.
type DebugServer struct {
	server             *http.Server
	router             *mux.Router
	poolRef            *informer.InformerPool
	pollerPool         *cmetrics.MetricsPollerPool
	clusterManager     *kubernetes.ClusterManager
	subManager         *subscription.SubscriptionManager
	sessionManager     *session.SessionManager
	metricsRegistry    *prometheus.Registry
	metricsCollector   *metrics.MetricsCollector // nil when the application runs without metrics
	ownsCollector      bool                      // built here (no registry passed): start and stop it
	logger             *logpkg.Logger
	port               int
	cpuProfileMutex    sync.Mutex                     // Prevents concurrent CPU profiling
	kubeletStatsClient *kubernetes.KubeletStatsClient // Added 2026-03-05
	metricsStoreState  func() any                     // per-cluster metrics-store state; nil when absent
}

// Config holds the debug server configuration.
type Config struct {
	Port         int           `json:"port" yaml:"port"`
	Enabled      bool          `json:"enabled" yaml:"enabled"`
	ReadTimeout  time.Duration `json:"read_timeout" yaml:"read_timeout"`
	WriteTimeout time.Duration `json:"write_timeout" yaml:"write_timeout"`
	EnableCORS   bool          `json:"enable_cors" yaml:"enable_cors"`
}

// DefaultConfig returns the default configuration.
func DefaultConfig() *Config {
	return &Config{
		Port:         9090,
		Enabled:      true,
		ReadTimeout:  30 * time.Second,
		WriteTimeout: 30 * time.Second,
		EnableCORS:   true,
	}
}

// NewDebugServer creates a new debug server.
func NewDebugServer(
	pool *informer.InformerPool,
	subMgr *subscription.SubscriptionManager,
	logger *logpkg.Logger,
	config *Config,
	pollerPool *cmetrics.MetricsPollerPool,
	clusterMgr *kubernetes.ClusterManager,
	kubeletStatsClient *kubernetes.KubeletStatsClient, // Added 2026-03-05
	sessionMgr *session.SessionManager,
	metricsCollector *metrics.MetricsCollector,
	registry *prometheus.Registry,
) *DebugServer {
	if config == nil {
		config = DefaultConfig()
	}

	router := mux.NewRouter()
	// The application passes its one registry (and collector, nil when
	// metrics are disabled), so /metrics here and on the metrics server are the
	// same. Only a caller without one (tests) gets a registry built here.
	ownsCollector := registry == nil
	if ownsCollector {
		registry = prometheus.NewRegistry()
		metricsCollector = metrics.NewMetricsCollector(pool, subMgr, nil, logger, nil)
	}

	ds := &DebugServer{
		router:             router,
		poolRef:            pool,
		pollerPool:         pollerPool,
		clusterManager:     clusterMgr,
		subManager:         subMgr,
		sessionManager:     sessionMgr,
		metricsRegistry:    registry,
		metricsCollector:   metricsCollector,
		ownsCollector:      ownsCollector,
		logger:             logger,
		port:               config.Port,
		kubeletStatsClient: kubeletStatsClient, // Added 2026-03-05
	}

	// Set up middleware
	if config.EnableCORS {
		router.Use(ds.corsMiddleware)
	}
	router.Use(ds.loggingMiddleware)

	// Register endpoints
	ds.setupRoutes()

	// A registry built here gets its collector registered and the session
	// lifecycle hooks wired to it; with the application's
	// registry the application has done both.
	if ownsCollector {
		if err := metricsCollector.Register(registry); err != nil {
			if logger != nil {
				logger.TypedWithFields(logpkg.LogTypeHTTP, map[string]any{"error": err.Error()}).Error("Failed to register metrics")
			}
		}
		if sm := metricsCollector.GetSessionMetrics(); sm != nil {
			sm.WireSessionHooks()
		}
	}

	ds.server = &http.Server{
		Addr:         fmt.Sprintf(":%d", config.Port),
		Handler:      router,
		ReadTimeout:  config.ReadTimeout,
		WriteTimeout: config.WriteTimeout,
	}

	return ds
}

// setupRoutes sets up the HTTP routes.
func (ds *DebugServer) setupRoutes() {
	// Debug endpoints
	ds.router.HandleFunc("/debug/state", ds.handleState).Methods("GET")
	ds.router.HandleFunc("/debug/pollers", ds.handlePollers).Methods("GET")
	ds.router.HandleFunc("/debug/clusters", ds.handleClusters).Methods("GET")
	ds.router.HandleFunc("/debug/discovery", ds.handleDiscovery).Methods("GET")
	ds.router.HandleFunc("/debug/kubelet-stats", ds.handleKubeletStats).Methods("GET") // Added 2026-03-05
	ds.router.HandleFunc("/debug/metrics-store", ds.handleMetricsStore).Methods("GET")
	ds.router.HandleFunc("/debug/sessions", ds.handleSessions).Methods("GET")
	ds.router.HandleFunc("/health", ds.handleHealth).Methods("GET")
	// /readyz/<name>: added by ConfigureReadiness.

	// Prometheus metrics
	ds.router.Handle("/metrics", promhttp.HandlerFor(ds.metricsRegistry, promhttp.HandlerOpts{}))

	// pprof endpoints with better integration
	ds.setupPprofRoutes()

	// Basic endpoint for liveness checks
	ds.router.HandleFunc("/", ds.handleRoot).Methods("GET")
}

// ConfigureMetricsStore wires /debug/metrics-store. Call before
// serving; without it the endpoint answers "not available".
func (ds *DebugServer) ConfigureMetricsStore(state func() any) {
	if ds != nil {
		ds.metricsStoreState = state
	}
}

// setupPprofRoutes sets up the pprof endpoints.
func (ds *DebugServer) setupPprofRoutes() {
	// Register all standard pprof endpoints
	ds.router.HandleFunc("/debug/pprof/", ds.handlePprofIndex)
	ds.router.HandleFunc("/debug/pprof/cmdline", ds.handlePprofCmdline)
	ds.router.HandleFunc("/debug/pprof/profile", ds.handlePprofProfile)
	ds.router.HandleFunc("/debug/pprof/symbol", ds.handlePprofSymbol)
	ds.router.HandleFunc("/debug/pprof/trace", ds.handlePprofTrace)

	// Extra endpoints for the other profiles - use the standard handlers
	ds.router.Handle("/debug/pprof/goroutine", http.HandlerFunc(ds.handlePprofGoroutine))
	ds.router.Handle("/debug/pprof/heap", http.HandlerFunc(ds.handlePprofHeap))
	ds.router.Handle("/debug/pprof/threadcreate", http.HandlerFunc(ds.handlePprofThreadCreate))
	ds.router.Handle("/debug/pprof/block", http.HandlerFunc(ds.handlePprofBlock))
	ds.router.Handle("/debug/pprof/mutex", http.HandlerFunc(ds.handlePprofMutex))
}

// Start starts the debug server.
func (ds *DebugServer) Start(ctx context.Context) error {
	ds.logger.TypedWithContext(ctx, logpkg.LogTypeHTTP).WithField("port", ds.port).Info("Starting debug server")

	// Our own collector only; the application starts and stops its own.
	if ds.ownsCollector {
		if err := ds.metricsCollector.Start(); err != nil {
			return fmt.Errorf("failed to start metrics collector: %w", err)
		}
	}

	// Run the server in a separate goroutine
	errChan := make(chan error, 1)
	go func() {
		if err := ds.server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			errChan <- fmt.Errorf("debug server failed to start: %w", err)
		}
	}()

	// Wait for the server to start or fail
	select {
	case err := <-errChan:
		return err
	case <-ctx.Done():
		return ds.Shutdown(context.Background())
	case <-time.After(100 * time.Millisecond):
		// The server started successfully
		ds.logger.TypedWithContext(ctx, logpkg.LogTypeHTTP).WithField("port", ds.port).Info("Debug server started successfully")
		return nil
	}
}

// Shutdown stops the debug server gracefully.
func (ds *DebugServer) Shutdown(ctx context.Context) error {
	ds.logger.TypedWithContext(ctx, logpkg.LogTypeHTTP).Info("Shutting down debug server")

	if ds.ownsCollector {
		if err := ds.metricsCollector.Stop(); err != nil {
			ds.logger.TypedWithContext(ctx, logpkg.LogTypeHTTP).WithField("error", err.Error()).Error("Error stopping metrics collector")
		}
	}

	// Allow 30 seconds for graceful shutdown
	shutdownCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	if err := ds.server.Shutdown(shutdownCtx); err != nil {
		ds.logger.TypedWithContext(ctx, logpkg.LogTypeHTTP).WithField("error", err.Error()).Error("Error during debug server shutdown")
		return fmt.Errorf("debug server shutdown failed: %w", err)
	}

	ds.logger.TypedWithContext(ctx, logpkg.LogTypeHTTP).Info("Debug server shutdown completed")
	return nil
}

// corsMiddleware adds CORS headers.
func (ds *DebugServer) corsMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Accept, Content-Type, Content-Length, Accept-Encoding, X-CSRF-Token, Authorization")

		if r.Method == "OPTIONS" {
			w.WriteHeader(http.StatusOK)
			return
		}

		next.ServeHTTP(w, r)
	})
}

// loggingMiddleware logs HTTP requests.
func (ds *DebugServer) loggingMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()

		// Wrapper to capture the status code
		wrapped := &responseWriter{ResponseWriter: w, statusCode: http.StatusOK}

		next.ServeHTTP(wrapped, r)

		duration := time.Since(start)

		ds.logger.TypedWithFields(logpkg.LogTypeHTTP, map[string]any{
			"method":      r.Method,
			"path":        r.URL.Path,
			"status":      wrapped.statusCode,
			"duration_ms": duration.Milliseconds(),
			"remote_addr": r.RemoteAddr,
			"user_agent":  r.UserAgent(),
		}).Debug("Debug HTTP request")
	})
}

// responseWriter wraps ResponseWriter to capture the status code.
type responseWriter struct {
	http.ResponseWriter
	statusCode int
}

func (rw *responseWriter) WriteHeader(code int) {
	rw.statusCode = code
	rw.ResponseWriter.WriteHeader(code)
}
