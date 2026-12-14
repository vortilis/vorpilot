package kubernetes

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/rest"

	logpkg "vortilis.com/vorpilot/pkg/logger"
)

func TestPooledClientRetireClosesOnlyPrivateTransport(t *testing.T) {
	factory := func(*rest.Config, *http.Client) (int, error) { return 1, nil }
	_, directClose, err := newPooledHTTPClient(&rest.Config{Host: "https://example.invalid"}, "test", factory)
	if err != nil || directClose != nil {
		t.Fatalf("direct config unexpectedly owns transport: close=%v err=%v", directClose != nil, err)
	}
	_, remoteClose, err := newPooledHTTPClient(&rest.Config{Host: "https://example.invalid", Proxy: http.ProxyFromEnvironment}, "test", factory)
	if err != nil || remoteClose == nil {
		t.Fatalf("remote config did not own private transport: close=%v err=%v", remoteClose != nil, err)
	}
	remoteClose()
	remoteCloses := 0
	remote := &PooledDynamicClient{closeIdle: func() { remoteCloses++ }}
	remote.retire()
	if remoteCloses != 1 {
		t.Fatalf("private transport closes = %d, want 1", remoteCloses)
	}
}

func TestClientPool_ImpersonatedClientsAreRequestScoped(t *testing.T) {
	var (
		mu    sync.Mutex
		users []string
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		users = append(users, r.Header.Get("Impersonate-User"))
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"apiVersion":"v1","kind":"PodList","metadata":{},"items":[]}`))
	}))
	defer server.Close()

	pool := NewClientPool(createTestLogger(t))
	defer pool.Stop()

	gvr := schema.GroupVersionResource{Version: "v1", Resource: "pods"}
	for _, user := range []string{"admin@example.com", "viewer@example.com"} {
		cfg := &rest.Config{
			Host:        server.URL,
			Impersonate: rest.ImpersonationConfig{UserName: user},
		}
		client, release, err := pool.GetDynamicClient("shared-cluster", cfg)
		if err != nil {
			t.Fatalf("GetDynamicClient(%q): %v", user, err)
		}
		if _, err := client.Resource(gvr).List(context.Background(), metav1.ListOptions{}); err != nil {
			t.Fatalf("List(%q): %v", user, err)
		}
		release()
		release() // cleanup is deliberately idempotent
	}

	mu.Lock()
	gotUsers := append([]string(nil), users...)
	mu.Unlock()
	if len(gotUsers) != 2 || gotUsers[0] != "admin@example.com" || gotUsers[1] != "viewer@example.com" {
		t.Fatalf("Impersonate-User sequence = %q, want distinct request identities", gotUsers)
	}
	if len(pool.dynamicClients) != 0 {
		t.Fatalf("impersonated dynamic clients entered cluster cache: %d", len(pool.dynamicClients))
	}

	typedConfig := &rest.Config{
		Host:        server.URL,
		Impersonate: rest.ImpersonationConfig{UserName: "viewer@example.com"},
	}
	typed, releaseTyped, err := pool.GetTypedClient("shared-cluster", typedConfig)
	if err != nil {
		t.Fatalf("GetTypedClient: %v", err)
	}
	if _, err := typed.CoreV1().Pods("").List(context.Background(), metav1.ListOptions{}); err != nil {
		t.Fatalf("typed List: %v", err)
	}
	releaseTyped()
	if len(pool.typedClients) != 0 {
		t.Fatalf("impersonated typed clients entered cluster cache: %d", len(pool.typedClients))
	}
}

func TestClientPool_InvalidateClusterRetiresOnlySelectedClients(t *testing.T) {
	pool := NewClientPool(createTestLogger(t))
	defer pool.Stop()
	cfg := &rest.Config{Host: "https://example.invalid"}
	old, releaseOld, err := pool.GetDynamicClient("remote-a", cfg)
	if err != nil {
		t.Fatal(err)
	}
	retired := pool.dynamicClients["remote-a"]
	direct, releaseDirect, err := pool.GetDynamicClient("direct", cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := pool.InvalidateCluster("remote-a"); err != nil {
		t.Fatal(err)
	}
	if !retired.retired || pool.dynamicClients["remote-a"] != nil {
		t.Fatal("invalidated client was not retired and removed")
	}
	if got := pool.dynamicClients["direct"]; got == nil || got.retired {
		t.Fatal("unrelated direct client was retired")
	}
	fresh, releaseFresh, err := pool.GetDynamicClient("remote-a", cfg)
	if err != nil {
		t.Fatal(err)
	}
	if fresh == old || fresh == direct {
		t.Fatal("rotated client reused old or unrelated transport")
	}
	releaseOld()
	releaseDirect()
	releaseFresh()
	if stats := pool.GetStats(); stats.ActiveDynamicClients != 2 {
		t.Fatalf("active dynamic clients = %d, want 2", stats.ActiveDynamicClients)
	}
}

// A pooled client is reused only while the caller's config presents the client
// certificate it was built with: renewed bytes (a file rewritten in place, an exec
// plugin's new certificate) get a new client and the old one is retired. Before,
// the pool kept presenting the old certificate until the process restarted.
func TestClientPool_RebuildsWhenClientCertificateChanges(t *testing.T) {
	pool := NewClientPool(createTestLogger(t))
	defer pool.Stop()
	certA, keyA := genSelfSignedClientCert(t)
	certB, keyB := genSelfSignedClientCert(t)
	withCert := func(cert, key []byte) *rest.Config {
		return &rest.Config{
			Host:            "https://example.invalid",
			TLSClientConfig: rest.TLSClientConfig{CertData: cert, KeyData: key},
		}
	}

	first, release, err := pool.GetDynamicClient("c1", withCert(certA, keyA))
	if err != nil {
		t.Fatal(err)
	}
	release()
	pooled := pool.dynamicClients["c1"]
	same, release, err := pool.GetDynamicClient("c1", withCert(certA, keyA))
	if err != nil {
		t.Fatal(err)
	}
	release()
	if same != first {
		t.Fatal("the same certificate bytes in a fresh config must reuse the pooled dynamic client")
	}
	renewed, release, err := pool.GetDynamicClient("c1", withCert(certB, keyB))
	if err != nil {
		t.Fatal(err)
	}
	release()
	if renewed == first || !pooled.retired || pool.dynamicClients["c1"] == pooled {
		t.Fatal("a renewed certificate must build a new dynamic client and retire the old one")
	}
	if stats := pool.GetStats(); stats.DynamicClientsCreated != 2 || stats.DynamicClientsReused != 1 || stats.ActiveDynamicClients != 1 {
		t.Fatalf("dynamic created=%d reused=%d active=%d, want 2/1/1",
			stats.DynamicClientsCreated, stats.DynamicClientsReused, stats.ActiveDynamicClients)
	}

	typedFirst, release, err := pool.GetTypedClient("c1", withCert(certA, keyA))
	if err != nil {
		t.Fatal(err)
	}
	release()
	typedPooled := pool.typedClients["c1"]
	typedSame, release, err := pool.GetTypedClient("c1", withCert(certA, keyA))
	if err != nil {
		t.Fatal(err)
	}
	release()
	if typedSame != typedFirst {
		t.Fatal("the same certificate bytes in a fresh config must reuse the pooled typed client")
	}
	// The key alone changing is a change too: certA with another key does not
	// load, so the build fails instead of serving the client built for the old
	// pair, and the pooled client stays.
	_, keyC := genSelfSignedClientCert(t)
	if _, _, err := pool.GetTypedClient("c1", withCert(certA, keyC)); err == nil {
		t.Fatal("a pair that does not load must not be served from the pool")
	}
	if typedPooled.retired {
		t.Fatal("a failed build must leave the pooled typed client in place")
	}
	typedRenewed, release, err := pool.GetTypedClient("c1", withCert(certB, keyB))
	if err != nil {
		t.Fatal(err)
	}
	release()
	if typedRenewed == typedFirst || !typedPooled.retired {
		t.Fatal("a renewed certificate must build a new typed client and retire the old one")
	}
}

// A checkout's release frees the client once. Before, a holder's second call
// marked the client free while the pool had handed it to the next caller, and
// a third caller then shared it — and the release's write of lastUsed raced
// with the pool's read of it.
func TestClientPool_ReleaseFreesTheClientOnce(t *testing.T) {
	pool := NewClientPool(createTestLogger(t))
	defer pool.Stop()
	cfg := &rest.Config{Host: "https://example.invalid"}

	first, releaseFirst, err := pool.GetDynamicClient("c1", cfg)
	if err != nil {
		t.Fatal(err)
	}
	releaseFirst()
	second, releaseSecond, err := pool.GetDynamicClient("c1", cfg)
	if err != nil || second != first {
		t.Fatalf("the released client must be reused: same=%v err=%v", second == first, err)
	}
	releaseFirst() // the first holder's stray second call
	third, releaseThird, err := pool.GetDynamicClient("c1", cfg)
	if err != nil {
		t.Fatal(err)
	}
	if third == second {
		t.Fatal("a stray release freed a dynamic client another caller holds")
	}
	releaseSecond()
	releaseThird()

	typedFirst, releaseTypedFirst, err := pool.GetTypedClient("c1", cfg)
	if err != nil {
		t.Fatal(err)
	}
	releaseTypedFirst()
	typedSecond, releaseTypedSecond, err := pool.GetTypedClient("c1", cfg)
	if err != nil || typedSecond != typedFirst {
		t.Fatalf("the released typed client must be reused: same=%v err=%v", typedSecond == typedFirst, err)
	}
	releaseTypedFirst()
	typedThird, releaseTypedThird, err := pool.GetTypedClient("c1", cfg)
	if err != nil {
		t.Fatal(err)
	}
	if typedThird == typedSecond {
		t.Fatal("a stray release freed a typed client another caller holds")
	}
	releaseTypedSecond()
	releaseTypedThird()
}

// Checkout, release (twice, as a careless caller might) and cleanup of one
// cluster in parallel; run with -race. Expiry is immediate, so cleanup and
// checkout read lastUsed on every pass.
func TestClientPool_ParallelCheckoutReleaseAndCleanup(t *testing.T) {
	pool := NewClientPoolWithConfig(&ClientPoolConfig{
		MaxIdleTime: time.Microsecond, CleanupInterval: time.Hour, MaxClientsPerCluster: 10,
	}, createTestLogger(t))
	defer pool.Stop()
	cfg := &rest.Config{Host: "https://example.invalid"}

	stop := make(chan struct{})
	cleaned := make(chan struct{})
	go func() {
		defer close(cleaned)
		for {
			select {
			case <-stop:
				return
			default:
				pool.performCleanup()
			}
		}
	}()
	var workers sync.WaitGroup
	for w := 0; w < 8; w++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for i := 0; i < 200; i++ {
				if _, release, err := pool.GetDynamicClient("c1", cfg); err == nil {
					release()
					release()
				}
				if _, release, err := pool.GetTypedClient("c1", cfg); err == nil {
					release()
					release()
				}
			}
		}()
	}
	workers.Wait()
	close(stop)
	<-cleaned
}

// TestClientPool_BasicOperations tests the basic client pool operations.
func TestClientPool_BasicOperations(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  "ERROR",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}

	pool := NewClientPool(logger)
	defer pool.Stop()

	// Test configuration (does not connect to a real cluster)
	config := &rest.Config{
		Host: "https://test-cluster:6443",
	}

	// Test: get a dynamic client
	dynamicClient1, release1, err := pool.GetDynamicClient("test-cluster-1", config)
	if err != nil {
		t.Fatalf("Failed to get dynamic client: %v", err)
	}
	if dynamicClient1 == nil {
		t.Fatal("Dynamic client is nil")
	}
	if release1 == nil {
		t.Fatal("Release function is nil")
	}

	// Test: get a typed client
	typedClient1, release2, err := pool.GetTypedClient("test-cluster-1", config)
	if err != nil {
		t.Fatalf("Failed to get typed client: %v", err)
	}
	if typedClient1 == nil {
		t.Fatal("Typed client is nil")
	}
	if release2 == nil {
		t.Fatal("Release function is nil")
	}

	// Check the statistics after creating the clients
	stats := pool.GetStats()
	if stats.DynamicClientsCreated != 1 {
		t.Errorf("Expected 1 dynamic client created, got %d", stats.DynamicClientsCreated)
	}
	if stats.TypedClientsCreated != 1 {
		t.Errorf("Expected 1 typed client created, got %d", stats.TypedClientsCreated)
	}

	// Release the clients
	release1()
	release2()

	// Test: client reuse
	_, release3, err := pool.GetDynamicClient("test-cluster-1", config)
	if err != nil {
		t.Fatalf("Failed to reuse dynamic client: %v", err)
	}

	// The statistics should show the reuse
	stats = pool.GetStats()
	if stats.DynamicClientsReused != 1 {
		t.Errorf("Expected 1 dynamic client reused, got %d", stats.DynamicClientsReused)
	}
	if stats.DynamicHitRate == 0 {
		t.Error("Expected non-zero hit rate")
	}

	release3()

	t.Logf("Pool stats:")
	t.Logf("- Dynamic clients created: %d", stats.DynamicClientsCreated)
	t.Logf("- Dynamic clients reused: %d", stats.DynamicClientsReused)
	t.Logf("- Typed clients created: %d", stats.TypedClientsCreated)
	t.Logf("- Dynamic hit rate: %.2f%%", stats.DynamicHitRate*100)
	t.Logf("- Typed hit rate: %.2f%%", stats.TypedHitRate*100)
}

// TestClientPool_Cleanup tests the automatic cleanup of inactive clients.
func TestClientPool_Cleanup(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  "DEBUG",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}

	// Create a pool with a custom configuration for fast testing
	poolConfig := &ClientPoolConfig{
		MaxIdleTime:          100 * time.Millisecond,
		CleanupInterval:      50 * time.Millisecond,
		MaxClientsPerCluster: 10,
	}
	pool := NewClientPoolWithConfig(poolConfig, logger)
	defer pool.Stop()

	config := &rest.Config{Host: "https://test-cleanup:6443"}

	// Create the clients
	_, release1, err := pool.GetDynamicClient("cleanup-test-1", config)
	if err != nil {
		t.Fatalf("Failed to get dynamic client: %v", err)
	}
	_, release2, err := pool.GetTypedClient("cleanup-test-2", config)
	if err != nil {
		t.Fatalf("Failed to get typed client: %v", err)
	}

	// Release the clients
	release1()
	release2()

	// Check that the clients were created
	stats := pool.GetStats()
	if stats.ActiveDynamicClients != 1 || stats.ActiveTypedClients != 1 {
		t.Errorf("Expected 1 dynamic and 1 typed client active, got %d dynamic, %d typed",
			stats.ActiveDynamicClients, stats.ActiveTypedClients)
	}

	// Wait for the cleanup
	time.Sleep(200 * time.Millisecond)

	// Check that the clients were cleaned up
	stats = pool.GetStats()
	if stats.ClientsCleanedUp == 0 {
		t.Error("Expected clients to be cleaned up")
	}

	t.Logf("Cleanup test results:")
	t.Logf("- Clients cleaned up: %d", stats.ClientsCleanedUp)
	t.Logf("- Active dynamic clients: %d", stats.ActiveDynamicClients)
	t.Logf("- Active typed clients: %d", stats.ActiveTypedClients)
}

// TestClientPool_ConcurrentAccess tests concurrent access.
func TestClientPool_ConcurrentAccess(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  "ERROR",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}

	pool := NewClientPool(logger)
	defer pool.Stop()

	const (
		numWorkers          = 20
		operationsPerWorker = 100
	)

	config := &rest.Config{Host: "https://concurrent-test:6443"}

	var wg sync.WaitGroup
	var successfulOps int64
	var mu sync.Mutex

	// Start many goroutines
	for worker := 0; worker < numWorkers; worker++ {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()

			for op := 0; op < operationsPerWorker; op++ {
				clusterContext := "concurrent-cluster"

				// Alternate dynamic and typed clients
				if op%2 == 0 {
					client, release, err := pool.GetDynamicClient(clusterContext, config)
					if err == nil && client != nil && release != nil {
						// Simulate usage
						time.Sleep(time.Microsecond)
						release()

						mu.Lock()
						successfulOps++
						mu.Unlock()
					}
				} else {
					client, release, err := pool.GetTypedClient(clusterContext, config)
					if err == nil && client != nil && release != nil {
						// Simulate usage
						time.Sleep(time.Microsecond)
						release()

						mu.Lock()
						successfulOps++
						mu.Unlock()
					}
				}
			}
		}(worker)
	}

	wg.Wait()

	stats := pool.GetStats()
	expectedOps := int64(numWorkers * operationsPerWorker)

	t.Logf("Concurrent access results:")
	t.Logf("- Successful operations: %d/%d", successfulOps, expectedOps)
	t.Logf("- Dynamic clients created: %d", stats.DynamicClientsCreated)
	t.Logf("- Dynamic clients reused: %d", stats.DynamicClientsReused)
	t.Logf("- Typed clients created: %d", stats.TypedClientsCreated)
	t.Logf("- Typed clients reused: %d", stats.TypedClientsReused)
	t.Logf("- Dynamic hit rate: %.2f%%", stats.DynamicHitRate*100)
	t.Logf("- Typed hit rate: %.2f%%", stats.TypedHitRate*100)

	// Check that most operations succeeded
	if successfulOps < expectedOps*8/10 { // 80% of operations succeeded
		t.Errorf("Low success rate: %d/%d operations successful", successfulOps, expectedOps)
	}

	// Clients should be reused
	totalReused := stats.DynamicClientsReused + stats.TypedClientsReused
	totalCreated := stats.DynamicClientsCreated + stats.TypedClientsCreated
	if totalReused == 0 && totalCreated > 2 {
		t.Error("Expected client reuse in concurrent scenario")
	}
}

// BenchmarkClientPool_GetDynamicClient benchmarks getting dynamic clients.
func BenchmarkClientPool_GetDynamicClient(b *testing.B) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  "ERROR",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		b.Fatalf("Failed to create logger: %v", err)
	}

	pool := NewClientPool(logger)
	defer pool.Stop()

	config := &rest.Config{Host: "https://benchmark:6443"}

	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			client, release, err := pool.GetDynamicClient("benchmark-cluster", config)
			if err == nil && client != nil && release != nil {
				release()
			}
		}
	})
}

// BenchmarkClientPool_GetTypedClient benchmarks getting typed clients.
func BenchmarkClientPool_GetTypedClient(b *testing.B) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  "ERROR",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		b.Fatalf("Failed to create logger: %v", err)
	}

	pool := NewClientPool(logger)
	defer pool.Stop()

	config := &rest.Config{Host: "https://benchmark:6443"}

	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			client, release, err := pool.GetTypedClient("benchmark-cluster", config)
			if err == nil && client != nil && release != nil {
				release()
			}
		}
	})
}

// TestClientPool_Configuration tests creating a pool with a custom configuration.
func TestClientPool_Configuration(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  "ERROR",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}

	// Create a pool with a custom configuration
	poolConfig := &ClientPoolConfig{
		MaxIdleTime:          5 * time.Minute,
		CleanupInterval:      2 * time.Minute,
		MaxClientsPerCluster: 20,
	}
	pool := NewClientPoolWithConfig(poolConfig, logger)
	defer pool.Stop()

	// Check that the pool works with the custom configuration
	config := &rest.Config{Host: "https://config-test:6443"}

	_, release, err := pool.GetDynamicClient("config-cluster", config)
	if err != nil {
		t.Fatalf("Failed to get client with custom config: %v", err)
	}
	release()

	// The client should be active
	stats := pool.GetStats()
	if stats.ActiveDynamicClients != 1 {
		t.Errorf("Expected 1 active client, got %d", stats.ActiveDynamicClients)
	}

	t.Log("Custom configuration test passed")
}

// TestClientPool_MultipleClusterContexts tests working with multiple clusters.
func TestClientPool_MultipleClusterContexts(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  "ERROR",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}

	pool := NewClientPool(logger)
	defer pool.Stop()

	// Different configurations for different clusters
	configs := map[string]*rest.Config{
		"cluster-1": {Host: "https://cluster-1:6443"},
		"cluster-2": {Host: "https://cluster-2:6443"},
		"cluster-3": {Host: "https://cluster-3:6443"},
	}

	var releases []func()

	// Create clients for the different clusters
	for cluster, config := range configs {
		dynamicClient, release1, err := pool.GetDynamicClient(cluster, config)
		if err != nil {
			t.Fatalf("Failed to get dynamic client for %s: %v", cluster, err)
		}
		if dynamicClient == nil {
			t.Fatalf("Dynamic client for %s is nil", cluster)
		}
		releases = append(releases, release1)

		typedClient, release2, err := pool.GetTypedClient(cluster, config)
		if err != nil {
			t.Fatalf("Failed to get typed client for %s: %v", cluster, err)
		}
		if typedClient == nil {
			t.Fatalf("Typed client for %s is nil", cluster)
		}
		releases = append(releases, release2)
	}

	// Check the statistics
	stats := pool.GetStats()
	expectedDynamicClients := int64(len(configs))
	expectedTypedClients := int64(len(configs))

	if stats.DynamicClientsCreated != expectedDynamicClients {
		t.Errorf("Expected %d dynamic clients created, got %d", expectedDynamicClients, stats.DynamicClientsCreated)
	}
	if stats.TypedClientsCreated != expectedTypedClients {
		t.Errorf("Expected %d typed clients created, got %d", expectedTypedClients, stats.TypedClientsCreated)
	}
	if stats.ActiveDynamicClients != expectedDynamicClients {
		t.Errorf("Expected %d active dynamic clients, got %d", expectedDynamicClients, stats.ActiveDynamicClients)
	}
	if stats.ActiveTypedClients != expectedTypedClients {
		t.Errorf("Expected %d active typed clients, got %d", expectedTypedClients, stats.ActiveTypedClients)
	}

	// Release all clients
	for _, release := range releases {
		release()
	}

	// Test reuse for specific clusters
	for cluster, config := range configs {
		client, release, err := pool.GetDynamicClient(cluster, config)
		if err != nil {
			t.Fatalf("Failed to reuse client for %s: %v", cluster, err)
		}
		if client == nil {
			t.Fatalf("Reused client for %s is nil", cluster)
		}
		release()
	}

	// There should be reuse
	finalStats := pool.GetStats()
	if finalStats.DynamicClientsReused != expectedDynamicClients {
		t.Errorf("Expected %d dynamic clients reused, got %d", expectedDynamicClients, finalStats.DynamicClientsReused)
	}

	t.Logf("Multiple clusters test results:")
	t.Logf("- Clusters tested: %d", len(configs))
	t.Logf("- Dynamic clients created: %d", finalStats.DynamicClientsCreated)
	t.Logf("- Dynamic clients reused: %d", finalStats.DynamicClientsReused)
	t.Logf("- Typed clients created: %d", finalStats.TypedClientsCreated)
	t.Logf("- Dynamic hit rate: %.2f%%", finalStats.DynamicHitRate*100)
}
