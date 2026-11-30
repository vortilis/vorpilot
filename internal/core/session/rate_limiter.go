// Package session - SimpleRateLimiter implementation
//
// SimpleRateLimiter protects against abuse by limiting the number of calls per second.
//
// Features:
// - Fixed window rate limiting (1 second window)
// - Thread-safe via sync.Mutex
// - Simple implementation without external dependencies
//
// Usage (ExecSession.SendInput):
//
//	rl := NewRateLimiter(100) // Max 100 calls per second
//	if !rl.AllowCall() {
//	    return ErrInputRateLimited // gRPC: ResourceExhausted, nothing written
//	}
//	// Process call...
//
// Design:
// - Uses a fixed window counter (1 second window)
// - The counter resets when a new window starts
// - AllowCall() atomically checks the limit and increments the counter
package session

import (
	"sync"
	"time"
)

// MaxExecInputCallsPerSecond - maximum number of SendInput calls per second.
// Protects against abuse (e.g. automated scripts sending a lot of data)
const MaxExecInputCallsPerSecond = 100

// SimpleRateLimiter limits the number of calls per second.
//
// Uses the fixed window counter algorithm:
// - Window = 1 second
// - The counter resets when a new window starts
// - Thread-safe via sync.Mutex
type SimpleRateLimiter struct {
	maxCallsPerSecond int       // Maximum number of calls per second
	windowStart       time.Time // Start of the current window
	callCount         int       // Call counter in the current window
	mu                sync.Mutex
}

// NewRateLimiter creates a new rate limiter.
//
// Parameters:
// - maxCallsPerSecond: maximum number of calls per second
//
// Example:
//
//	rl := NewRateLimiter(100) // Max 100 calls/sec
func NewRateLimiter(maxCallsPerSecond int) *SimpleRateLimiter {
	return &SimpleRateLimiter{
		maxCallsPerSecond: maxCallsPerSecond,
		windowStart:       time.Now(),
		callCount:         0,
	}
}

// AllowCall checks whether a call is allowed (the limit is not exceeded).
//
// Returns:
// - true: the call is allowed (within the limit)
// - false: the call is blocked (limit exceeded)
//
// Logic:
// 1. Checks whether a new window started (1 second passed)
// 2. If so, resets the counter
// 3. Checks that the limit is not exceeded
// 4. Increments the counter
//
// Thread-safe.
func (rl *SimpleRateLimiter) AllowCall() bool {
	rl.mu.Lock()
	defer rl.mu.Unlock()

	now := time.Now()

	// Check if new window started (1 second passed)
	if now.Sub(rl.windowStart) >= time.Second {
		// Reset window
		rl.windowStart = now
		rl.callCount = 0
	}

	// Check if limit exceeded
	if rl.callCount >= rl.maxCallsPerSecond {
		return false // Rate limit exceeded
	}

	// Increment counter and allow call
	rl.callCount++
	return true
}

// Reset resets the counter and starts a new window.
//
// Used in tests to reset the state.
// In production code the reset happens automatically when a new window starts.
//
// Thread-safe.
func (rl *SimpleRateLimiter) Reset() {
	rl.mu.Lock()
	defer rl.mu.Unlock()

	rl.windowStart = time.Now()
	rl.callCount = 0
}

// GetStats returns the current rate limiter statistics.
//
// Returns:
// - callCount: number of calls in the current window
// - windowStart: start of the current window
//
// Used for debugging and monitoring.
//
// Thread-safe.
func (rl *SimpleRateLimiter) GetStats() (callCount int, windowStart time.Time) {
	rl.mu.Lock()
	defer rl.mu.Unlock()

	return rl.callCount, rl.windowStart
}

// GetMaxCallsPerSecond returns the maximum call limit per second.
//
// Thread-safe (immutable after creation).
func (rl *SimpleRateLimiter) GetMaxCallsPerSecond() int {
	return rl.maxCallsPerSecond
}
