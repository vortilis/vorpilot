// Package kubernetes - Connection pooling for Kubernetes clients
// Provides efficient connection reuse and management for Kubernetes API clients.
// Dynamic clients of the pool report API warnings to the request's context
// (see the contract of GetDynamicClient).
package kubernetes

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// ClientPool manages a pool of Kubernetes clients to reuse connections.
type ClientPool struct {
	// Client pools by cluster context
	dynamicClients map[string]*PooledDynamicClient
	typedClients   map[string]*PooledTypedClient

	// Pool configuration
	maxIdleTime          time.Duration // Maximum idle time
	cleanupInterval      time.Duration // Interval for cleaning up inactive clients
	maxClientsPerCluster int           // Maximum clients per cluster

	// Statistics
	stats     *ClientPoolStats
	startTime time.Time

	// Synchronization
	mutex  sync.RWMutex
	ctx    context.Context
	cancel context.CancelFunc
	logger *logpkg.Logger
}

// PooledDynamicClient is a dynamic client with pool metadata.
type PooledDynamicClient struct {
	client     dynamic.Interface
	closeIdle  func()
	restConfig *rest.Config
	createdAt  time.Time
	lastUsed   time.Time
	usageCount int64
	inUse      bool
	retired    bool
	mutex      sync.RWMutex
}

// PooledTypedClient is a typed client with pool metadata.
type PooledTypedClient struct {
	client     kubernetes.Interface
	closeIdle  func()
	restConfig *rest.Config
	createdAt  time.Time
	lastUsed   time.Time
	usageCount int64
	inUse      bool
	retired    bool
	mutex      sync.RWMutex
}

// ClientPoolConfig holds the client pool configuration.
type ClientPoolConfig struct {
	MaxIdleTime          time.Duration // Maximum client idle time
	CleanupInterval      time.Duration // Interval for cleaning up inactive clients
	MaxClientsPerCluster int           // Maximum clients per cluster
}

// DefaultClientPoolConfig returns the default configuration.
func DefaultClientPoolConfig() *ClientPoolConfig {
	return &ClientPoolConfig{
		MaxIdleTime:          30 * time.Minute, // 30 minutes of maximum idle time
		CleanupInterval:      5 * time.Minute,  // Clean up every 5 minutes
		MaxClientsPerCluster: 10,               // At most 10 clients per cluster
	}
}

// ClientPoolStats holds the client pool statistics.
type ClientPoolStats struct {
	// Client creation statistics
	DynamicClientsCreated int64 // Total dynamic clients created
	TypedClientsCreated   int64 // Total typed clients created

	// Usage statistics
	DynamicClientsReused int64 // Dynamic clients reused
	TypedClientsReused   int64 // Typed clients reused

	// Current state
	ActiveDynamicClients int64 // Active dynamic clients
	ActiveTypedClients   int64 // Active typed clients

	// Performance
	DynamicHitRate float64 // Hit rate for dynamic clients
	TypedHitRate   float64 // Hit rate for typed clients

	// Cleanup
	ClientsCleanedUp int64     // Clients cleaned up
	LastCleanupTime  time.Time // Time of the last cleanup

	mutex sync.RWMutex
}

// NewClientPool creates a new Kubernetes client pool with the default configuration.
func NewClientPool(logger *logpkg.Logger) *ClientPool {
	return NewClientPoolWithConfig(nil, logger)
}

// NewClientPoolWithConfig creates a new Kubernetes client pool with the given configuration.
func NewClientPoolWithConfig(config *ClientPoolConfig, logger *logpkg.Logger) *ClientPool {
	// Use the defaults when no config is provided
	if config == nil {
		config = DefaultClientPoolConfig()
	}

	ctx, cancel := context.WithCancel(context.Background())

	pool := &ClientPool{
		dynamicClients:       make(map[string]*PooledDynamicClient),
		typedClients:         make(map[string]*PooledTypedClient),
		maxIdleTime:          config.MaxIdleTime,
		cleanupInterval:      config.CleanupInterval,
		maxClientsPerCluster: config.MaxClientsPerCluster,
		stats:                &ClientPoolStats{LastCleanupTime: time.Now()},
		startTime:            time.Now(),
		ctx:                  ctx,
		cancel:               cancel,
		logger:               logger,
	}

	// Start the goroutine that cleans up inactive clients
	go pool.cleanupRoutine()

	logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"max_idle_time":           pool.maxIdleTime,
		"cleanup_interval":        pool.cleanupInterval,
		"max_clients_per_cluster": pool.maxClientsPerCluster,
	}).Info("Client pool initialized")

	return pool
}

// GetDynamicClient gets a dynamic client from the pool or creates a new one.
//
// Contract: config is resolved with ExecIntentUser — the pool is the user
// operations' (core/operations). A pooled client keeps the exec intent of the
// config it was built from (the token injector's acquireAllowed, the cert-mode
// authenticator), and the pool is keyed by cluster alone, so a background
// caller served from here could open an interactive sign-in, and a user
// operation served a background client could be refused one. Other intents
// take NewRequestDynamicClient. The release function is idempotent.
//
// Contract: every config given here carries the operations' context warning
// handler (rest.Config.WarningHandlerWithContext, set by
// operations.OperationHandler.GetDynamicClient). A pooled client keeps the
// handler of the config it was first built from, so a caller that passed a
// config without it would hand ApplyManifest a client whose warnings never
// reach the response.
func (cp *ClientPool) GetDynamicClient(clusterContext string, config *rest.Config) (dynamic.Interface, func(), error) {
	// An impersonated transport is user-scoped. Reusing it by cluster name would
	// send the previous caller's Impersonate-* headers and can turn a read-only
	// request into an administrator request. Keep these clients request-scoped;
	// cleanup closes their idle connections so the number of user transports is
	// bounded by in-flight operations instead of the identity cardinality.
	if AuthRequestInfoFromConfig(config).IsImpersonated() {
		return createEphemeralDynamicClient(config)
	}
	cp.mutex.Lock()
	defer cp.mutex.Unlock()
	if client, release, ok := cp.reuseDynamicClient(clusterContext, config); ok {
		return client, release, nil
	}
	return cp.createDynamicClient(clusterContext, config)
}

// NewRequestDynamicClient builds a dynamic client owned by one request and
// never pooled: a caller that tunes its config (a bulk operation's own rate
// limiter) must not receive a pooled client built from another config. The
// release closes the idle connections of a private transport; call it once
// the request is over.
func NewRequestDynamicClient(config *rest.Config) (dynamic.Interface, func(), error) {
	return createEphemeralDynamicClient(config)
}

// NewRequestTypedClient is NewRequestDynamicClient for a typed clientset.
func NewRequestTypedClient(config *rest.Config) (kubernetes.Interface, func(), error) {
	return createEphemeralTypedClient(config)
}

func createEphemeralDynamicClient(config *rest.Config) (dynamic.Interface, func(), error) {
	dynamicClient, closeIdle, err := newPooledHTTPClient(config, "dynamic", dynamic.NewForConfigAndClient)
	if err != nil {
		return nil, nil, err
	}
	var once sync.Once
	return dynamicClient, func() {
		if closeIdle != nil {
			once.Do(closeIdle)
		}
	}, nil
}

func (cp *ClientPool) reuseDynamicClient(clusterContext string, config *rest.Config) (dynamic.Interface, func(), bool) {
	pooledClient, exists := cp.dynamicClients[clusterContext]
	if !exists || pooledClient.isInUse() || cp.isClientExpired(pooledClient.lastUsedAt()) {
		return nil, nil, false
	}
	if !cp.sameClientCertificate(clusterContext, "dynamic", pooledClient.restConfig, config) {
		return nil, nil, false
	}
	pooledClient.markInUse()
	atomic.AddInt64(&cp.stats.DynamicClientsReused, 1)
	cp.updateDynamicHitRate()
	cp.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster_context": clusterContext,
		"usage_count":     atomic.LoadInt64(&pooledClient.usageCount),
	}).Debug("Reusing dynamic client from pool")
	return pooledClient.client, pooledClient.releaseFunc(), true
}

func (cp *ClientPool) createDynamicClient(clusterContext string, config *rest.Config) (dynamic.Interface, func(), error) {
	dynamicClient, closeIdle, err := newPooledHTTPClient(config, "dynamic", dynamic.NewForConfigAndClient)
	if err != nil {
		return nil, nil, err
	}
	if old := cp.dynamicClients[clusterContext]; old != nil {
		old.retire()
		atomic.AddInt64(&cp.stats.ActiveDynamicClients, -1)
	}

	pooledClient := &PooledDynamicClient{
		client:     dynamicClient,
		closeIdle:  closeIdle,
		restConfig: config,
		createdAt:  time.Now(),
		lastUsed:   time.Now(),
		usageCount: 1,
		inUse:      true,
	}

	cp.dynamicClients[clusterContext] = pooledClient
	cp.recordClientCreated(
		clusterContext, len(cp.dynamicClients),
		&cp.stats.DynamicClientsCreated, &cp.stats.ActiveDynamicClients, "dynamic",
	)
	return dynamicClient, pooledClient.releaseFunc(), nil
}

// GetTypedClient gets a typed client from the pool or creates a new one. Same
// contract as GetDynamicClient: user-intent configs only, idempotent release.
func (cp *ClientPool) GetTypedClient(clusterContext string, config *rest.Config) (kubernetes.Interface, func(), error) {
	// Typed mutation clients carry the same request-scoped impersonation headers
	// as dynamic clients and therefore must not enter the cluster-only cache.
	if AuthRequestInfoFromConfig(config).IsImpersonated() {
		return createEphemeralTypedClient(config)
	}
	cp.mutex.Lock()
	defer cp.mutex.Unlock()
	if client, release, ok := cp.reuseTypedClient(clusterContext, config); ok {
		return client, release, nil
	}
	return cp.createTypedClient(clusterContext, config)
}

func createEphemeralTypedClient(config *rest.Config) (kubernetes.Interface, func(), error) {
	typedClient, closeIdle, err := newPooledHTTPClient(config, "typed", kubernetes.NewForConfigAndClient)
	if err != nil {
		return nil, nil, err
	}
	var once sync.Once
	return typedClient, func() {
		if closeIdle != nil {
			once.Do(closeIdle)
		}
	}, nil
}

func (cp *ClientPool) reuseTypedClient(clusterContext string, config *rest.Config) (kubernetes.Interface, func(), bool) {
	pooledClient, exists := cp.typedClients[clusterContext]
	if !exists || pooledClient.isInUse() || cp.isClientExpired(pooledClient.lastUsedAt()) {
		return nil, nil, false
	}
	if !cp.sameClientCertificate(clusterContext, "typed", pooledClient.restConfig, config) {
		return nil, nil, false
	}
	pooledClient.markInUse()
	atomic.AddInt64(&cp.stats.TypedClientsReused, 1)
	cp.updateTypedHitRate()
	cp.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster_context": clusterContext,
		"usage_count":     atomic.LoadInt64(&pooledClient.usageCount),
	}).Debug("Reusing typed client from pool")
	return pooledClient.client, pooledClient.releaseFunc(), true
}

func (cp *ClientPool) createTypedClient(clusterContext string, config *rest.Config) (kubernetes.Interface, func(), error) {
	typedClient, closeIdle, err := newPooledHTTPClient(config, "typed", kubernetes.NewForConfigAndClient)
	if err != nil {
		return nil, nil, err
	}
	if old := cp.typedClients[clusterContext]; old != nil {
		old.retire()
		atomic.AddInt64(&cp.stats.ActiveTypedClients, -1)
	}

	pooledClient := &PooledTypedClient{
		client:     typedClient,
		closeIdle:  closeIdle,
		restConfig: config,
		createdAt:  time.Now(),
		lastUsed:   time.Now(),
		usageCount: 1,
		inUse:      true,
	}

	cp.typedClients[clusterContext] = pooledClient
	cp.recordClientCreated(
		clusterContext, len(cp.typedClients),
		&cp.stats.TypedClientsCreated, &cp.stats.ActiveTypedClients, "typed",
	)
	return typedClient, pooledClient.releaseFunc(), nil
}

func newPooledHTTPClient[T any](config *rest.Config, kind string, factory func(*rest.Config, *http.Client) (T, error)) (T, func(), error) {
	var zero T
	buildConfig := config
	var closeIdle func()
	if isPrivateClientTransport(config) {
		buildConfig = rest.CopyConfig(config)
		closeIdle = CapturePrivateTransport(buildConfig)
	}
	httpClient, err := rest.HTTPClientFor(buildConfig)
	if err != nil {
		return zero, nil, fmt.Errorf("failed to create %s HTTP client: %w", kind, err)
	}
	client, err := factory(buildConfig, httpClient)
	if err != nil {
		if closeIdle != nil {
			closeIdle()
		}
		return zero, nil, fmt.Errorf("failed to create %s client: %w", kind, err)
	}
	return client, closeIdle, nil
}

func isPrivateClientTransport(config *rest.Config) bool {
	return config != nil && config.Transport == nil && (config.Proxy != nil || config.Dial != nil)
}

func (cp *ClientPool) recordClientCreated(
	clusterContext string,
	total int,
	created, active *int64,
	clientType string,
) {
	createdCount := atomic.AddInt64(created, 1)
	atomic.AddInt64(active, 1)
	cp.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster_context": clusterContext,
		"total_clients":   total,
		"clients_created": createdCount,
	}).Debug("Created new " + clientType + " client")
}

// isClientExpired reports whether the client's idle lifetime has expired.
func (cp *ClientPool) isClientExpired(lastUsed time.Time) bool {
	return time.Since(lastUsed) >= cp.maxIdleTime
}

// sameClientCertificate reports whether fresh presents the client certificate the
// pooled client was built with. Callers hand the pool a config resolved for this
// call, with the certificate as bytes: read from its files on every resolve, or
// issued by an exec plugin in cert mode. client-go bakes those bytes into the
// transport, so a pooled client kept past a renewal would present the old
// certificate, and neither the idle expiry (an active cluster never idles) nor
// the kubeconfig watch (the paths do not change) would replace it. Comparing
// bytes the caller already holds costs no I/O. On the cached path a rebuild adds
// no transport either: the new bytes key the tlsTransportCache entry that the
// cluster's other per-call clients build for them anyway.
//
// A nil config on either side is served as before (reuse): it carries nothing to
// compare.
func (cp *ClientPool) sameClientCertificate(clusterContext, clientType string, pooled, fresh *rest.Config) bool {
	if pooled == nil || fresh == nil {
		return true
	}
	if bytes.Equal(pooled.CertData, fresh.CertData) && bytes.Equal(pooled.KeyData, fresh.KeyData) {
		return true
	}
	cp.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster_context": clusterContext,
		"client_type":     clientType,
	}).Info("Client certificate differs from the pooled client's; rebuilding it")
	return false
}

// cleanupRoutine periodically cleans up inactive clients.
func (cp *ClientPool) cleanupRoutine() {
	ticker := time.NewTicker(cp.cleanupInterval)
	defer ticker.Stop()

	for {
		select {
		case <-cp.ctx.Done():
			return
		case <-ticker.C:
			cp.performCleanup()
		}
	}
}

// performCleanup cleans up inactive clients.
func (cp *ClientPool) performCleanup() {
	cp.mutex.Lock()
	defer cp.mutex.Unlock()

	now := time.Now()
	cleanedUp := 0

	// Clean up dynamic clients
	for context, client := range cp.dynamicClients {
		if !client.isInUse() && cp.isClientExpired(client.lastUsedAt()) {
			client.retire()
			delete(cp.dynamicClients, context)
			atomic.AddInt64(&cp.stats.ActiveDynamicClients, -1)
			cleanedUp++
		}
	}

	// Clean up typed clients
	for context, client := range cp.typedClients {
		if !client.isInUse() && cp.isClientExpired(client.lastUsedAt()) {
			client.retire()
			delete(cp.typedClients, context)
			atomic.AddInt64(&cp.stats.ActiveTypedClients, -1)
			cleanedUp++
		}
	}

	if cleanedUp > 0 {
		atomic.AddInt64(&cp.stats.ClientsCleanedUp, int64(cleanedUp))
		cp.stats.mutex.Lock()
		cp.stats.LastCleanupTime = now
		cp.stats.mutex.Unlock()

		cp.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"clients_cleaned":     cleanedUp,
			"active_dynamic":      atomic.LoadInt64(&cp.stats.ActiveDynamicClients),
			"active_typed":        atomic.LoadInt64(&cp.stats.ActiveTypedClients),
			"cleanup_duration_ms": time.Since(now).Milliseconds(),
		}).Debug("Client pool cleanup completed")
	}
}

// updateDynamicHitRate updates the hit rate for dynamic clients.
func (cp *ClientPool) updateDynamicHitRate() {
	created := atomic.LoadInt64(&cp.stats.DynamicClientsCreated)
	reused := atomic.LoadInt64(&cp.stats.DynamicClientsReused)

	if created > 0 {
		hitRate := float64(reused) / float64(created+reused)
		cp.stats.mutex.Lock()
		cp.stats.DynamicHitRate = hitRate
		cp.stats.mutex.Unlock()
	}
}

// updateTypedHitRate updates the hit rate for typed clients.
func (cp *ClientPool) updateTypedHitRate() {
	created := atomic.LoadInt64(&cp.stats.TypedClientsCreated)
	reused := atomic.LoadInt64(&cp.stats.TypedClientsReused)

	if created > 0 {
		hitRate := float64(reused) / float64(created+reused)
		cp.stats.mutex.Lock()
		cp.stats.TypedHitRate = hitRate
		cp.stats.mutex.Unlock()
	}
}

// GetStats returns a snapshot of the pool statistics.
func (cp *ClientPool) GetStats() ClientPoolStats {
	cp.stats.mutex.RLock()
	defer cp.stats.mutex.RUnlock()

	return ClientPoolStats{
		DynamicClientsCreated: atomic.LoadInt64(&cp.stats.DynamicClientsCreated),
		TypedClientsCreated:   atomic.LoadInt64(&cp.stats.TypedClientsCreated),
		DynamicClientsReused:  atomic.LoadInt64(&cp.stats.DynamicClientsReused),
		TypedClientsReused:    atomic.LoadInt64(&cp.stats.TypedClientsReused),
		ActiveDynamicClients:  atomic.LoadInt64(&cp.stats.ActiveDynamicClients),
		ActiveTypedClients:    atomic.LoadInt64(&cp.stats.ActiveTypedClients),
		DynamicHitRate:        cp.stats.DynamicHitRate,
		TypedHitRate:          cp.stats.TypedHitRate,
		ClientsCleanedUp:      atomic.LoadInt64(&cp.stats.ClientsCleanedUp),
		LastCleanupTime:       cp.stats.LastCleanupTime,
	}
}

// InvalidateCluster removes all cached clients for a cluster.
//
// Called on:
// - Critical changes (endpoint, certs)
// - Removal of a cluster from kubeconfig
func (cp *ClientPool) InvalidateCluster(clusterName string) error {
	cp.mutex.Lock()
	defer cp.mutex.Unlock()

	// Remove dynamic clients
	if client := cp.dynamicClients[clusterName]; client != nil {
		client.retire()
		delete(cp.dynamicClients, clusterName)
		atomic.AddInt64(&cp.stats.ActiveDynamicClients, -1)
	}

	// Remove typed clients
	if client := cp.typedClients[clusterName]; client != nil {
		client.retire()
		delete(cp.typedClients, clusterName)
		atomic.AddInt64(&cp.stats.ActiveTypedClients, -1)
	}

	cp.logger.TypedInfof(logpkg.LogTypeKubernetes,
		"Invalidated ClientPool for cluster: %s", clusterName)

	return nil
}

// Stop stops the client pool.
func (cp *ClientPool) Stop() {
	cp.cancel()

	cp.mutex.Lock()
	totalClients := len(cp.dynamicClients) + len(cp.typedClients)
	for key, client := range cp.dynamicClients {
		client.retire()
		delete(cp.dynamicClients, key)
		atomic.AddInt64(&cp.stats.ActiveDynamicClients, -1)
	}
	for key, client := range cp.typedClients {
		client.retire()
		delete(cp.typedClients, key)
		atomic.AddInt64(&cp.stats.ActiveTypedClients, -1)
	}
	uptimeSeconds := time.Since(cp.startTime).Seconds()

	// Get stats fields without copying the mutex
	statsFields := map[string]any{
		"dynamic_clients_created": cp.stats.DynamicClientsCreated,
		"typed_clients_created":   cp.stats.TypedClientsCreated,
		"dynamic_clients_reused":  cp.stats.DynamicClientsReused,
		"typed_clients_reused":    cp.stats.TypedClientsReused,
		"active_dynamic_clients":  cp.stats.ActiveDynamicClients,
		"active_typed_clients":    cp.stats.ActiveTypedClients,
		"dynamic_hit_rate":        cp.stats.DynamicHitRate,
		"typed_hit_rate":          cp.stats.TypedHitRate,
		"clients_cleaned_up":      cp.stats.ClientsCleanedUp,
		"total_clients":           totalClients,
		"uptime_seconds":          uptimeSeconds,
	}
	cp.mutex.Unlock()

	cp.logger.TypedWithFields(logpkg.LogTypeKubernetes, statsFields).Info("Client pool stopped")
}

// Methods for PooledDynamicClient

// isInUse reports whether the client is in use.
func (pdc *PooledDynamicClient) isInUse() bool {
	pdc.mutex.RLock()
	defer pdc.mutex.RUnlock()
	return pdc.inUse
}

// markInUse marks the client as in use.
func (pdc *PooledDynamicClient) markInUse() {
	pdc.mutex.Lock()
	defer pdc.mutex.Unlock()
	pdc.inUse = true
	pdc.lastUsed = time.Now()
	atomic.AddInt64(&pdc.usageCount, 1)
}

// lastUsedAt reads lastUsed under the client's mutex: a holder's release
// writes it without the pool's.
func (pdc *PooledDynamicClient) lastUsedAt() time.Time {
	pdc.mutex.RLock()
	defer pdc.mutex.RUnlock()
	return pdc.lastUsed
}

// markNotInUse marks the client as free.
func (pdc *PooledDynamicClient) markNotInUse() {
	pdc.mutex.Lock()
	defer pdc.mutex.Unlock()
	pdc.inUse = false
	pdc.lastUsed = time.Now()
	if pdc.retired && pdc.closeIdle != nil {
		pdc.closeIdle()
	}
}

// releaseFunc is the release function of one checkout. It frees the client
// once: a holder's second call must not mark it free while the pool has
// handed it to the next caller, who would then share it with a third.
func (pdc *PooledDynamicClient) releaseFunc() func() {
	var once sync.Once
	return func() { once.Do(pdc.markNotInUse) }
}

func (pdc *PooledDynamicClient) retire() {
	pdc.mutex.Lock()
	pdc.retired = true
	if pdc.closeIdle != nil {
		pdc.closeIdle()
	}
	pdc.mutex.Unlock()
}

// Methods for PooledTypedClient

// isInUse reports whether the client is in use.
func (ptc *PooledTypedClient) isInUse() bool {
	ptc.mutex.RLock()
	defer ptc.mutex.RUnlock()
	return ptc.inUse
}

// markInUse marks the client as in use.
func (ptc *PooledTypedClient) markInUse() {
	ptc.mutex.Lock()
	defer ptc.mutex.Unlock()
	ptc.inUse = true
	ptc.lastUsed = time.Now()
	atomic.AddInt64(&ptc.usageCount, 1)
}

// lastUsedAt reads lastUsed under the client's mutex (see PooledDynamicClient).
func (ptc *PooledTypedClient) lastUsedAt() time.Time {
	ptc.mutex.RLock()
	defer ptc.mutex.RUnlock()
	return ptc.lastUsed
}

// markNotInUse marks the client as free.
func (ptc *PooledTypedClient) markNotInUse() {
	ptc.mutex.Lock()
	defer ptc.mutex.Unlock()
	ptc.inUse = false
	ptc.lastUsed = time.Now()
	if ptc.retired && ptc.closeIdle != nil {
		ptc.closeIdle()
	}
}

// releaseFunc is the release function of one checkout, freeing the client once
// (see PooledDynamicClient).
func (ptc *PooledTypedClient) releaseFunc() func() {
	var once sync.Once
	return func() { once.Do(ptc.markNotInUse) }
}

func (ptc *PooledTypedClient) retire() {
	ptc.mutex.Lock()
	ptc.retired = true
	if ptc.closeIdle != nil {
		ptc.closeIdle()
	}
	ptc.mutex.Unlock()
}
