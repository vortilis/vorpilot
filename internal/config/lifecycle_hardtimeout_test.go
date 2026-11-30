// lifecycle_hardtimeout_test.go — boundary coverage for the
// ValidationHardTimeout clamp in LifecycleConfig.Validate(). The base
// lifecycle_validation_test.go table covers clamp-below-floor, preserve-above,
// and floor-tracks-raised-ValidationTimeout. This file pins the EQUAL-TO-FLOOR
// boundary (the `< floor` condition is false → no clamp, value untouched) which
// the table's strict-below / strict-above cases do not exercise, the disable-arm
// passthrough contract (0 is clamped up, NOT treated as "disable" at config
// layer), and the maxDuration(30s-constant > ValidationTimeout×6) arm where the
// constant floor dominates (ValidationTimeout < 5s).
package config

import (
	"testing"
	"time"
)

// TestValidationHardTimeout_EqualToFloorNotClamped verifies the boundary where
// ValidationHardTimeout exactly equals the derived floor: Validate() must leave
// it untouched (the `< floor` guard is false). Default config sits exactly on
// this boundary (default 30s == max(30s, 5s×6=30s)).
func TestValidationHardTimeout_EqualToFloorNotClamped(t *testing.T) {
	cfg := DefaultLifecycleConfig()
	// Sanity: default sits exactly on the floor for the default ValidationTimeout.
	if cfg.ClusterManager.ValidationHardTimeout != 30*time.Second {
		t.Fatalf("precondition: default ValidationHardTimeout want 30s, got %v",
			cfg.ClusterManager.ValidationHardTimeout)
	}
	if cfg.ClusterManager.ValidationTimeout != 5*time.Second {
		t.Fatalf("precondition: default ValidationTimeout want 5s, got %v",
			cfg.ClusterManager.ValidationTimeout)
	}

	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate() error: %v", err)
	}

	if cfg.ClusterManager.ValidationHardTimeout != 30*time.Second {
		t.Errorf("ValidationHardTimeout at floor (30s) must be left untouched, got %v",
			cfg.ClusterManager.ValidationHardTimeout)
	}
}

// TestValidationHardTimeout_ZeroClampedUpToFloor documents the contract that a
// zero ValidationHardTimeout in config is NOT treated as "disable the wrapper" at
// the config layer — Validate() clamps it up to the floor. (The <=0 disable guard
// lives in validateAllClusters for configs built WITHOUT Validate(), e.g. tests.)
func TestValidationHardTimeout_ZeroClampedUpToFloor(t *testing.T) {
	cfg := DefaultLifecycleConfig()
	cfg.ClusterManager.ValidationHardTimeout = 0

	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate() error: %v", err)
	}

	if cfg.ClusterManager.ValidationHardTimeout != 30*time.Second {
		t.Errorf("zero ValidationHardTimeout must be clamped up to the 30s floor, got %v",
			cfg.ClusterManager.ValidationHardTimeout)
	}
}

// TestValidationHardTimeout_ConstantFloorDominates exercises the maxDuration
// arm where the 30s constant beats ValidationTimeout×6 (ValidationTimeout < 5s):
// floor = max(30s, 3s×6=18s) = 30s. Below-floor hard-timeout clamps to 30s.
func TestValidationHardTimeout_ConstantFloorDominates(t *testing.T) {
	cfg := DefaultLifecycleConfig()
	cfg.ClusterManager.ValidationTimeout = 3 * time.Second // ×6 = 18s < 30s constant
	cfg.ClusterManager.ValidationHardTimeout = 10 * time.Second

	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate() error: %v", err)
	}

	if cfg.ClusterManager.ValidationHardTimeout != 30*time.Second {
		t.Errorf("constant 30s floor must dominate ValidationTimeout×6 (18s); want clamp to 30s, got %v",
			cfg.ClusterManager.ValidationHardTimeout)
	}
}
