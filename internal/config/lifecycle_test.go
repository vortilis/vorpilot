package config

import (
	"strings"
	"testing"
	"time"
)

func TestDefaultClusterManagerConfig(t *testing.T) {
	config := DefaultLifecycleConfig()

	if config.ClusterManager.ValidationInterval != 60*time.Second {
		t.Errorf("Expected ValidationInterval 60s, got %v", config.ClusterManager.ValidationInterval)
	}
	if config.ClusterManager.ValidationTimeout != 5*time.Second {
		t.Errorf("Expected ValidationTimeout 5s, got %v", config.ClusterManager.ValidationTimeout)
	}
	if config.ClusterManager.ValidationHardTimeout != 30*time.Second {
		t.Errorf("Expected ValidationHardTimeout 30s, got %v", config.ClusterManager.ValidationHardTimeout)
	}
	if config.ClusterManager.ValidationWorkers != 20 {
		t.Errorf("Expected ValidationWorkers 20, got %d", config.ClusterManager.ValidationWorkers)
	}
	if config.ClusterManager.InitialValidationWorkers != 100 {
		t.Errorf("Expected InitialValidationWorkers 100, got %d", config.ClusterManager.InitialValidationWorkers)
	}
	if config.ClusterManager.DebounceInterval != 500*time.Millisecond {
		t.Errorf("Expected DebounceInterval 500ms, got %v", config.ClusterManager.DebounceInterval)
	}
	if config.ClusterManager.RetryAttempts != 3 {
		t.Errorf("Expected RetryAttempts 3, got %d", config.ClusterManager.RetryAttempts)
	}
	if config.ClusterManager.WatcherBufferSize != 100 {
		t.Errorf("Expected WatcherBufferSize 100, got %d", config.ClusterManager.WatcherBufferSize)
	}
	if config.ClusterManager.TCPKeepAlive != 3*time.Second {
		t.Errorf("Expected TCPKeepAlive 3s, got %v", config.ClusterManager.TCPKeepAlive)
	}
	if config.ClusterManager.ReachabilityProbeTimeout != 3*time.Second {
		t.Errorf("Expected ReachabilityProbeTimeout 3s, got %v", config.ClusterManager.ReachabilityProbeTimeout)
	}
}

func TestClusterManagerConfigFromEnv(t *testing.T) {
	t.Setenv("SCOUT_CLUSTER_VALIDATION_INTERVAL", "30s")
	t.Setenv("SCOUT_CLUSTER_VALIDATION_WORKERS", "10")
	t.Setenv("SCOUT_CLUSTER_VALIDATION_HARD_TIMEOUT", "90s")

	config := LoadLifecycleConfigFromEnv()

	if config.ClusterManager.ValidationInterval != 30*time.Second {
		t.Errorf("Expected 30s from ENV, got %v", config.ClusterManager.ValidationInterval)
	}
	if config.ClusterManager.ValidationWorkers != 10 {
		t.Errorf("Expected 10 from ENV, got %d", config.ClusterManager.ValidationWorkers)
	}
	if config.ClusterManager.ValidationHardTimeout != 90*time.Second {
		t.Errorf("Expected ValidationHardTimeout 90s from ENV, got %v", config.ClusterManager.ValidationHardTimeout)
	}
}

func TestLowPriorityExecLaunchesFromEnv(t *testing.T) {
	t.Setenv("SCOUT_CLUSTER_LOW_PRIORITY_EXEC_LAUNCHES", "") // not the developer's shell
	if LoadLifecycleConfigFromEnv().ClusterManager.LowPriorityExecLaunches {
		t.Fatal("a server keeps normal launch priority unless asked")
	}
	t.Setenv("SCOUT_CLUSTER_LOW_PRIORITY_EXEC_LAUNCHES", "true")
	if !LoadLifecycleConfigFromEnv().ClusterManager.LowPriorityExecLaunches {
		t.Error("SCOUT_CLUSTER_LOW_PRIORITY_EXEC_LAUNCHES=true must turn it on")
	}
}

func TestTCPKeepAliveFromEnv(t *testing.T) {
	t.Setenv("SCOUT_TCP_KEEPALIVE_INTERVAL", "5s")
	config := LoadLifecycleConfigFromEnv()
	if config.ClusterManager.TCPKeepAlive != 5*time.Second {
		t.Errorf("Expected 5s from ENV, got %v", config.ClusterManager.TCPKeepAlive)
	}
}

func TestTCPKeepAliveDisabledFromEnv(t *testing.T) {
	t.Setenv("SCOUT_TCP_KEEPALIVE_INTERVAL", "0")
	config := LoadLifecycleConfigFromEnv()
	if config.ClusterManager.TCPKeepAlive != 0 {
		t.Errorf("Expected 0 (disabled), got %v", config.ClusterManager.TCPKeepAlive)
	}
}

// --- subscription repair ---

func TestSubscriptionRepairDefaults(t *testing.T) {
	config := DefaultLifecycleConfig()
	want := SubscriptionRepairConfig{
		Interval: 5 * time.Minute, Delay: 2 * time.Second, MaxDirty: 1000, ResyncGap: 30 * time.Second,
	}
	if config.SubscriptionRepair != want {
		t.Errorf("SubscriptionRepair = %+v, want %+v", config.SubscriptionRepair, want)
	}
}

func TestSubscriptionRepairFromEnv(t *testing.T) {
	t.Setenv("SCOUT_SUBSCRIPTION_REPAIR_INTERVAL", "0") // repair only after a dropped event
	t.Setenv("SCOUT_SUBSCRIPTION_REPAIR_DELAY", "500ms")
	t.Setenv("SCOUT_SUBSCRIPTION_REPAIR_MAX_DIRTY", "50")
	t.Setenv("SCOUT_SUBSCRIPTION_REPAIR_RESYNC_GAP", "1m")
	config := LoadLifecycleConfigFromEnv()
	want := SubscriptionRepairConfig{Interval: 0, Delay: 500 * time.Millisecond, MaxDirty: 50, ResyncGap: time.Minute}
	if config.SubscriptionRepair != want {
		t.Errorf("SubscriptionRepair = %+v, want %+v", config.SubscriptionRepair, want)
	}
}

func TestSubscriptionRepairValidate(t *testing.T) {
	config := SubscriptionRepairConfig{Interval: -time.Second, Delay: 0, MaxDirty: -1, ResyncGap: -time.Second}
	config.Validate()
	if config != DefaultSubscriptionRepairConfig() {
		t.Errorf("Validate() = %+v, want defaults", config)
	}
}

// --- ReachabilityProbeTimeout ---

func TestReachabilityProbeTimeoutValidateClamp(t *testing.T) {
	// unset/<=0 → 3s default
	cfg := DefaultLifecycleConfig()
	cfg.ClusterManager.ReachabilityProbeTimeout = 0
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if cfg.ClusterManager.ReachabilityProbeTimeout != 3*time.Second {
		t.Errorf("expected 3s default, got %v", cfg.ClusterManager.ReachabilityProbeTimeout)
	}

	// >= ValidationTimeout → clamped to ValidationTimeout/2
	cfg2 := DefaultLifecycleConfig() // ValidationTimeout = 5s
	cfg2.ClusterManager.ReachabilityProbeTimeout = 10 * time.Second
	if err := cfg2.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if cfg2.ClusterManager.ReachabilityProbeTimeout >= cfg2.ClusterManager.ValidationTimeout {
		t.Errorf("expected clamp < ValidationTimeout, got %v", cfg2.ClusterManager.ReachabilityProbeTimeout)
	}
}

func TestReachabilityProbeTimeoutFromEnv(t *testing.T) {
	t.Setenv("SCOUT_CLUSTER_REACHABILITY_PROBE_TIMEOUT", "2s")
	config := LoadLifecycleConfigFromEnv() // calls Validate() internally
	if config.ClusterManager.ReachabilityProbeTimeout != 2*time.Second {
		t.Errorf("expected 2s from ENV, got %v", config.ClusterManager.ReachabilityProbeTimeout)
	}
}

// --- remote-cluster discovery of the data path ---

func remoteDiscoveryDurations(c ClusterManagerConfig) [3]time.Duration {
	return [3]time.Duration{c.RemoteDiscoveryMissRefreshInterval, c.RemoteDiscoveryMaxAge, c.RemoteDiscoveryIdleTTL}
}

func TestRemoteDiscoveryDefaults(t *testing.T) {
	want := [3]time.Duration{30 * time.Second, 10 * time.Minute, 15 * time.Minute}
	if got := remoteDiscoveryDurations(DefaultLifecycleConfig().ClusterManager); got != want {
		t.Errorf("defaults = %v, want %v", got, want)
	}
}

// The core reads no environment for the remote-discovery timing: a
// process sets it on ClusterManager (ConfigureRemoteDiscovery).
func TestRemoteDiscoveryNotFromEnv(t *testing.T) {
	seen := map[string]bool{}
	loadLifecycleConfigFrom(func(key string) (string, bool) {
		seen[key] = true
		return "", false
	})
	for key := range seen {
		if strings.Contains(key, "REMOTE") {
			t.Errorf("the lifecycle config reads %s", key)
		}
	}
}

func TestRemoteDiscoveryValidateRestoresNonPositiveValues(t *testing.T) {
	cfg := DefaultLifecycleConfig()
	cfg.ClusterManager.RemoteDiscoveryMissRefreshInterval = 0
	cfg.ClusterManager.RemoteDiscoveryMaxAge = -time.Second
	cfg.ClusterManager.RemoteDiscoveryIdleTTL = 0
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	want := [3]time.Duration{30 * time.Second, 10 * time.Minute, 15 * time.Minute}
	if got := remoteDiscoveryDurations(cfg.ClusterManager); got != want {
		t.Errorf("after Validate = %v, want %v", got, want)
	}
}
