// Tests for remoteEnrichmentGate: answers are cached for the TTL,
// failures for a tenth of it, concurrent asks share one review, nil gate denies.
package subscription

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func fixedTTL(d time.Duration) func() time.Duration { return func() time.Duration { return d } }

func TestRemoteEnrichmentGate_CachesBothAnswersForTheTTL(t *testing.T) {
	now := time.Unix(1000, 0)
	answers := map[string]bool{"remote-a": true, "remote-b": false}
	var reviews atomic.Int32
	gate := newRemoteEnrichmentGate(func(cluster string) (bool, error) {
		reviews.Add(1)
		return answers[cluster], nil
	}, fixedTTL(time.Minute))
	gate.now = func() time.Time { return now }

	for i := 0; i < 3; i++ {
		if allowed, err := gate.allowed("remote-a"); !allowed || err != nil {
			t.Fatalf("remote-a = %v, %v", allowed, err)
		}
		if allowed, err := gate.allowed("remote-b"); allowed || err != nil {
			t.Fatalf("remote-b = %v, %v", allowed, err)
		}
	}
	if reviews.Load() != 2 {
		t.Fatalf("reviews within the TTL = %d, want 2", reviews.Load())
	}

	// remote-b's identity was granted read access: past the TTL the next ask sees it.
	answers["remote-b"] = true
	now = now.Add(time.Minute)
	if allowed, _ := gate.allowed("remote-b"); !allowed {
		t.Fatal("a newly granted identity is still refused after the TTL")
	}
	if reviews.Load() != 3 {
		t.Fatalf("reviews = %d, want 3", reviews.Load())
	}
}

// A cluster that does not answer must not make every subscription and
// reconnect wait out the review timeout again — but it is asked again soon.
func TestRemoteEnrichmentGate_FailureIsKeptForATenthOfTheTTL(t *testing.T) {
	now := time.Unix(1000, 0)
	var reviews atomic.Int32
	fail := true
	gate := newRemoteEnrichmentGate(func(string) (bool, error) {
		reviews.Add(1)
		if fail {
			return true, errors.New("tunnel down")
		}
		return true, nil
	}, fixedTTL(time.Minute))
	gate.now = func() time.Time { return now }

	for i := 0; i < 3; i++ {
		if allowed, err := gate.allowed("remote-a"); allowed || err == nil {
			t.Fatalf("failed review = %v, %v, want false with the error", allowed, err)
		}
	}
	if reviews.Load() != 1 {
		t.Fatalf("reviews while the failure is kept = %d, want 1", reviews.Load())
	}

	fail = false
	now = now.Add(6 * time.Second)
	if allowed, err := gate.allowed("remote-a"); !allowed || err != nil {
		t.Fatalf("after a tenth of the TTL = %v, %v", allowed, err)
	}
	if reviews.Load() != 2 {
		t.Fatalf("reviews = %d, want 2", reviews.Load())
	}
}

func TestRemoteEnrichmentGate_TTLIsReadOnStore(t *testing.T) {
	now := time.Unix(1000, 0)
	ttl := time.Minute
	gate := newRemoteEnrichmentGate(func(string) (bool, error) { return true, nil }, func() time.Duration { return ttl })
	gate.now = func() time.Time { return now }

	ttl = 10 * time.Minute // configured after the gate was built
	_, _ = gate.allowed("remote-a")
	gate.mu.Lock()
	expires := gate.answers["remote-a"].expires
	gate.mu.Unlock()
	if want := now.Add(10 * time.Minute); !expires.Equal(want) {
		t.Fatalf("expires = %v, want %v", expires, want)
	}
}

func TestRemoteEnrichmentGate_ConcurrentAsksShareOneReview(t *testing.T) {
	release := make(chan struct{})
	var reviews atomic.Int32
	gate := newRemoteEnrichmentGate(func(string) (bool, error) {
		reviews.Add(1)
		<-release
		return true, nil
	}, fixedTTL(time.Minute))

	var wg sync.WaitGroup
	results := make([]bool, 8)
	for i := range results {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			results[i], _ = gate.allowed("remote-a")
		}(i)
	}
	time.Sleep(20 * time.Millisecond) // let the callers pile up on the flight
	close(release)
	wg.Wait()

	if reviews.Load() != 1 {
		t.Fatalf("concurrent reviews = %d, want 1", reviews.Load())
	}
	for i, allowed := range results {
		if !allowed {
			t.Fatalf("caller %d got false", i)
		}
	}
}

func TestRemoteEnrichmentGate_ExpiredAnswersArePruned(t *testing.T) {
	now := time.Unix(1000, 0)
	gate := newRemoteEnrichmentGate(func(string) (bool, error) { return true, nil }, fixedTTL(time.Minute))
	gate.now = func() time.Time { return now }

	_, _ = gate.allowed("remote-gone")
	now = now.Add(2 * time.Minute)
	_, _ = gate.allowed("remote-a")

	gate.mu.Lock()
	defer gate.mu.Unlock()
	if _, kept := gate.answers["remote-gone"]; kept || len(gate.answers) != 1 {
		t.Fatalf("answers = %v, want only remote-a", gate.answers)
	}
}

func TestRemoteEnrichmentGate_NilDenies(t *testing.T) {
	var gate *remoteEnrichmentGate
	if allowed, err := gate.allowed("remote-a"); allowed || err != nil {
		t.Fatalf("nil gate = %v, %v", allowed, err)
	}
}
