// Package config provides configuration management for the system's components.
package config

import (
	"time"
)

// BulkSyncConfig holds the settings for bulk sync operations.
type BulkSyncConfig struct {
	ChunkSize int // Chunk size for bulk sync
	MaxChunks int // Maximum number of chunks
}

// DefaultBulkSyncConfig returns the default configuration.
func DefaultBulkSyncConfig() *BulkSyncConfig {
	return &BulkSyncConfig{
		ChunkSize: 500, // Default: 500 objects per chunk
		MaxChunks: 100, // Default: at most 100 chunks (50000 objects)
	}
}

// Validate checks that the configuration is valid.
func (c *BulkSyncConfig) Validate() error {
	if c.ChunkSize <= 0 {
		c.ChunkSize = 500 // Set the default value
	}

	if c.MaxChunks <= 0 {
		c.MaxChunks = 100 // Set the default value
	}

	// Clamp the minimum and maximum values for safety
	if c.ChunkSize < 50 {
		c.ChunkSize = 50
	}
	if c.ChunkSize > 5000 {
		c.ChunkSize = 5000
	}

	if c.MaxChunks < 1 {
		c.MaxChunks = 1
	}
	if c.MaxChunks > 1000 {
		c.MaxChunks = 1000 // At most 5 million objects at chunk_size=5000
	}

	return nil
}

// GetMaxObjects returns the maximum number of objects the configuration can process.
func (c *BulkSyncConfig) GetMaxObjects() int {
	return c.ChunkSize * c.MaxChunks
}

// SubscriptionRepairConfig configures the reconciliation of a subscription with
// the cache, which replaced the periodic full bulk sync. The reconciliation
// sends only what the client did not receive: events lost inside Scout are
// marked, and the reconciliation runs after a short pause; the timer is a
// safety net for unknown paths.
type SubscriptionRepairConfig struct {
	// Interval is the timer-driven reconciliation, used when the client did not
	// set its own interval (bulk_sync_interval_min = 0); 0 means only after a loss.
	// ENV: SCOUT_SUBSCRIPTION_REPAIR_INTERVAL
	Interval time.Duration
	// Delay is the pause between the first loss and the reconciliation: a burst
	// of losses yields one reconciliation. ENV: SCOUT_SUBSCRIPTION_REPAIR_DELAY
	Delay time.Duration
	// MaxDirty is how many lost UIDs a subscription remembers; beyond that it
	// does a recovery bulk sync instead of a reconciliation.
	// ENV: SCOUT_SUBSCRIPTION_REPAIR_MAX_DIRTY
	MaxDirty int
	// ResyncGap is the minimum gap from the start of the previous bulk sync to
	// an overflow recovery: a slow client loses events again, and without the
	// pause recoveries would run back to back.
	// ENV: SCOUT_SUBSCRIPTION_REPAIR_RESYNC_GAP
	ResyncGap time.Duration
}

// DefaultSubscriptionRepairConfig returns the default configuration.
func DefaultSubscriptionRepairConfig() SubscriptionRepairConfig {
	return SubscriptionRepairConfig{
		Interval:  5 * time.Minute,
		Delay:     2 * time.Second,
		MaxDirty:  1000,
		ResyncGap: 30 * time.Second,
	}
}

// Validate resets invalid values to the defaults.
func (c *SubscriptionRepairConfig) Validate() {
	defaults := DefaultSubscriptionRepairConfig()
	if c.Interval < 0 {
		c.Interval = defaults.Interval
	}
	if c.Delay <= 0 {
		c.Delay = defaults.Delay
	}
	if c.MaxDirty <= 0 {
		c.MaxDirty = defaults.MaxDirty
	}
	if c.ResyncGap < 0 {
		c.ResyncGap = defaults.ResyncGap
	}
}
