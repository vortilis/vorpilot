package session

import (
	"sync"
	"testing"
	"time"
)

// TestRateLimiter_AllowCall_WithinLimit checks calls within the limit
func TestRateLimiter_AllowCall_WithinLimit(t *testing.T) {
	rl := NewRateLimiter(10) // Max 10 calls per second

	// Should allow 10 calls
	for i := 0; i < 10; i++ {
		if !rl.AllowCall() {
			t.Errorf("Call %d should be allowed (within limit)", i+1)
		}
	}

	// Verify stats
	callCount, _ := rl.GetStats()
	if callCount != 10 {
		t.Errorf("Expected call count 10, got %d", callCount)
	}
}

// TestRateLimiter_AllowCall_ExceedsLimit checks blocking when the limit is exceeded
func TestRateLimiter_AllowCall_ExceedsLimit(t *testing.T) {
	rl := NewRateLimiter(5) // Max 5 calls per second

	// First 5 calls should be allowed
	for i := 0; i < 5; i++ {
		if !rl.AllowCall() {
			t.Errorf("Call %d should be allowed", i+1)
		}
	}

	// 6th call should be blocked
	if rl.AllowCall() {
		t.Error("6th call should be blocked (exceeds limit)")
	}

	// 7th call should also be blocked
	if rl.AllowCall() {
		t.Error("7th call should be blocked (exceeds limit)")
	}

	// Verify stats
	callCount, _ := rl.GetStats()
	if callCount != 5 {
		t.Errorf("Expected call count 5, got %d", callCount)
	}
}

// TestRateLimiter_AllowCall_NewWindow checks the counter resets in a new window
func TestRateLimiter_AllowCall_NewWindow(t *testing.T) {
	rl := NewRateLimiter(3) // Max 3 calls per second

	// First window: 3 calls allowed
	for i := 0; i < 3; i++ {
		if !rl.AllowCall() {
			t.Errorf("Call %d in first window should be allowed", i+1)
		}
	}

	// 4th call blocked (limit exceeded)
	if rl.AllowCall() {
		t.Error("4th call in first window should be blocked")
	}

	// Wait for new window (1 second + small delta)
	time.Sleep(1*time.Second + 10*time.Millisecond)

	// New window: should allow 3 more calls
	for i := 0; i < 3; i++ {
		if !rl.AllowCall() {
			t.Errorf("Call %d in second window should be allowed", i+1)
		}
	}

	// 4th call in new window should be blocked
	if rl.AllowCall() {
		t.Error("4th call in second window should be blocked")
	}
}

// TestRateLimiter_Reset checks the manual counter reset
func TestRateLimiter_Reset(t *testing.T) {
	rl := NewRateLimiter(5)

	// Use up the limit
	for i := 0; i < 5; i++ {
		rl.AllowCall()
	}

	// Should be blocked
	if rl.AllowCall() {
		t.Error("Call should be blocked before reset")
	}

	// Reset
	rl.Reset()

	// Should allow calls again
	for i := 0; i < 5; i++ {
		if !rl.AllowCall() {
			t.Errorf("Call %d after reset should be allowed", i+1)
		}
	}
}

// TestRateLimiter_Concurrent checks thread-safety
func TestRateLimiter_Concurrent(t *testing.T) {
	rl := NewRateLimiter(100) // Max 100 calls per second

	var wg sync.WaitGroup
	numGoroutines := 10
	callsPerGoroutine := 20 // Total = 200 calls

	allowedCount := 0
	blockedCount := 0
	var mu sync.Mutex

	// Launch concurrent callers
	for i := 0; i < numGoroutines; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < callsPerGoroutine; j++ {
				if rl.AllowCall() {
					mu.Lock()
					allowedCount++
					mu.Unlock()
				} else {
					mu.Lock()
					blockedCount++
					mu.Unlock()
				}
			}
		}()
	}

	wg.Wait()

	// Verify: exactly 100 calls should be allowed, 100 blocked
	if allowedCount != 100 {
		t.Errorf("Expected 100 allowed calls, got %d", allowedCount)
	}
	if blockedCount != 100 {
		t.Errorf("Expected 100 blocked calls, got %d", blockedCount)
	}

	// Verify stats
	callCount, _ := rl.GetStats()
	if callCount != 100 {
		t.Errorf("Expected final call count 100, got %d", callCount)
	}
}

// TestRateLimiter_GetStats checks reading the statistics
func TestRateLimiter_GetStats(t *testing.T) {
	rl := NewRateLimiter(10)

	// Initial stats
	callCount, windowStart := rl.GetStats()
	if callCount != 0 {
		t.Errorf("Expected initial call count 0, got %d", callCount)
	}
	if windowStart.IsZero() {
		t.Error("Expected window start to be set")
	}

	// Make some calls
	for i := 0; i < 5; i++ {
		rl.AllowCall()
	}

	// Check updated stats
	callCount, _ = rl.GetStats()
	if callCount != 5 {
		t.Errorf("Expected call count 5, got %d", callCount)
	}
}

// TestRateLimiter_GetMaxCallsPerSecond checks reading the limit
func TestRateLimiter_GetMaxCallsPerSecond(t *testing.T) {
	tests := []struct {
		name  string
		limit int
	}{
		{"limit 10", 10},
		{"limit 100", 100},
		{"limit 1000", 1000},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rl := NewRateLimiter(tt.limit)
			if rl.GetMaxCallsPerSecond() != tt.limit {
				t.Errorf("Expected max calls per second %d, got %d",
					tt.limit, rl.GetMaxCallsPerSecond())
			}
		})
	}
}

// TestMaxExecInputCallsPerSecond checks the constant
func TestMaxExecInputCallsPerSecond(t *testing.T) {
	if MaxExecInputCallsPerSecond != 100 {
		t.Errorf("Expected MaxExecInputCallsPerSecond to be 100, got %d",
			MaxExecInputCallsPerSecond)
	}
}

// BenchmarkRateLimiter_AllowCall measures performance
func BenchmarkRateLimiter_AllowCall(b *testing.B) {
	rl := NewRateLimiter(1000000) // High limit to avoid blocking

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rl.AllowCall()
	}
}

// BenchmarkRateLimiter_AllowCall_Concurrent measures performance under concurrent access
func BenchmarkRateLimiter_AllowCall_Concurrent(b *testing.B) {
	rl := NewRateLimiter(1000000) // High limit to avoid blocking

	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			rl.AllowCall()
		}
	})
}
