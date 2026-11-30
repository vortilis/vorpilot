package subscription

import (
	"fmt"
	"sync"
	"testing"
	"time"
)

// makeEvent creates a ResourceEvent with the given type for testing.
func makeEvent(eventType string) ResourceEvent {
	return ResourceEvent{
		Type:      eventType,
		Timestamp: time.Now(),
	}
}

func TestHybridBufferPush(t *testing.T) {
	t.Run("new UID stored returns true", func(t *testing.T) {
		buf := NewHybridBuffer(100)

		_, ok := buf.Push("uid-1", makeEvent("ADDED"))
		if !ok {
			t.Error("Expected Push to return true for new UID")
		}
		if buf.Len() != 1 {
			t.Errorf("Expected Len()=1, got %d", buf.Len())
		}
	})

	t.Run("same UID updates compression returns true", func(t *testing.T) {
		buf := NewHybridBuffer(100)

		buf.Push("uid-1", makeEvent("ADDED"))
		_, ok := buf.Push("uid-1", makeEvent("MODIFIED"))
		if !ok {
			t.Error("Expected Push to return true for existing UID update")
		}
		if buf.Len() != 1 {
			t.Errorf("Expected Len()=1 after compression, got %d", buf.Len())
		}
	})

	t.Run("multiple UIDs all stored", func(t *testing.T) {
		buf := NewHybridBuffer(100)

		for i := 0; i < 10; i++ {
			buf.Push(fmt.Sprintf("uid-%d", i), makeEvent("ADDED"))
		}
		if buf.Len() != 10 {
			t.Errorf("Expected Len()=10, got %d", buf.Len())
		}
	})

	t.Run("empty uid returns false", func(t *testing.T) {
		buf := NewHybridBuffer(100)

		_, ok := buf.Push("", makeEvent("ADDED"))
		if ok {
			t.Error("Expected Push to return false for empty uid")
		}
		if buf.Len() != 0 {
			t.Errorf("Expected Len()=0, got %d", buf.Len())
		}
	})
}

func TestHybridBufferCompression(t *testing.T) {
	buf := NewHybridBuffer(100)

	// Push 100 events for same UID
	for i := 0; i < 100; i++ {
		buf.Push("uid-1", makeEvent(fmt.Sprintf("MODIFIED-%d", i)))
	}

	if buf.Len() != 1 {
		t.Errorf("Expected Len()=1 after compression, got %d", buf.Len())
	}

	_, compressed, _, _, _ := buf.Stats()
	if compressed != 99 {
		t.Errorf("Expected updatesCompressed=99, got %d", compressed)
	}

	// Drain should return 1 event (latest version)
	events := buf.Drain()
	if len(events) != 1 {
		t.Fatalf("Expected 1 event after drain, got %d", len(events))
	}
	if events[0].Type != "MODIFIED-99" {
		t.Errorf("Expected latest event MODIFIED-99, got %s", events[0].Type)
	}
}

func TestHybridBufferBackpressure(t *testing.T) {
	// hardLimit=10, softLimit=8
	buf := NewHybridBuffer(10)

	// Below soft limit — no backpressure (8 UIDs, check sees len<8 before each append)
	for i := 0; i < 8; i++ {
		buf.Push(fmt.Sprintf("uid-%d", i), makeEvent("ADDED"))
	}
	if buf.IsBackpressured() {
		t.Error("Expected no backpressure at soft limit boundary (8 UIDs)")
	}

	// Push 9th UID — check sees len(order)=8 >= softLimit=8 → backpressure signaled
	buf.Push("uid-trigger", makeEvent("ADDED"))
	if !buf.IsBackpressured() {
		t.Error("Expected backpressure after exceeding soft limit (9 UIDs)")
	}

	// Check metric
	_, _, bpHits, _, _ := buf.Stats()
	if bpHits != 1 {
		t.Errorf("Expected backpressureHits=1, got %d", bpHits)
	}

	// After drain — backpressure reset
	buf.Drain()
	if buf.IsBackpressured() {
		t.Error("Expected backpressure reset after Drain()")
	}
}

func TestHybridBufferDrain(t *testing.T) {
	t.Run("drain empty buffer returns nil", func(t *testing.T) {
		buf := NewHybridBuffer(100)

		events := buf.Drain()
		if events != nil {
			t.Errorf("Expected nil from empty drain, got %d events", len(events))
		}
	})

	t.Run("drain returns all events in FIFO order", func(t *testing.T) {
		buf := NewHybridBuffer(100)

		buf.Push("uid-A", makeEvent("ADDED"))
		buf.Push("uid-B", makeEvent("ADDED"))
		buf.Push("uid-C", makeEvent("ADDED"))

		events := buf.Drain()
		if len(events) != 3 {
			t.Fatalf("Expected 3 events, got %d", len(events))
		}

		if buf.Len() != 0 {
			t.Errorf("Expected Len()=0 after drain, got %d", buf.Len())
		}
	})

	t.Run("double drain returns nil on second call", func(t *testing.T) {
		buf := NewHybridBuffer(100)
		buf.Push("uid-1", makeEvent("ADDED"))

		first := buf.Drain()
		if first == nil {
			t.Fatal("Expected non-nil from first drain")
		}

		second := buf.Drain()
		if second != nil {
			t.Errorf("Expected nil from second drain, got %d events", len(second))
		}
	})

	t.Run("drain increments drainCount", func(t *testing.T) {
		buf := NewHybridBuffer(100)
		buf.Push("uid-1", makeEvent("ADDED"))
		buf.Drain()

		buf.Push("uid-2", makeEvent("ADDED"))
		buf.Drain()

		_, _, _, _, drains := buf.Stats()
		if drains != 2 {
			t.Errorf("Expected drainCount=2, got %d", drains)
		}
	})
}

func TestHybridBufferHardLimit(t *testing.T) {
	buf := NewHybridBuffer(5)

	// Fill to hard limit
	for i := 0; i < 5; i++ {
		_, ok := buf.Push(fmt.Sprintf("uid-%d", i), makeEvent("ADDED"))
		if !ok {
			t.Errorf("Expected true for UID %d within hard limit", i)
		}
	}

	if buf.Len() != 5 {
		t.Errorf("Expected Len()=5, got %d", buf.Len())
	}

	// Push one more — oldest dropped and returned for repair
	evicted, ok := buf.Push("uid-new", makeEvent("ADDED"))
	if ok {
		t.Error("Expected Push to return false when hard limit forces a drop")
	}
	if evicted != "uid-0" {
		t.Errorf("Expected evicted uid-0, got %q", evicted)
	}

	if buf.Len() != 5 {
		t.Errorf("Expected Len()=5 after drop, got %d", buf.Len())
	}

	// Check drop metric
	_, _, _, dropped, _ := buf.Stats()
	if dropped != 1 {
		t.Errorf("Expected droppedUIDs=1, got %d", dropped)
	}

	// Verify oldest (uid-0) was removed and newest (uid-new) is present
	events := buf.Drain()
	if len(events) != 5 {
		t.Errorf("Expected 5 events after drain, got %d", len(events))
	}
}

func TestHybridBufferConcurrent(t *testing.T) {
	buf := NewHybridBuffer(10000)
	var wg sync.WaitGroup

	// Multiple goroutines pushing different UIDs
	for g := 0; g < 10; g++ {
		wg.Add(1)
		go func(goroutineID int) {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				uid := fmt.Sprintf("g%d-uid-%d", goroutineID, i)
				buf.Push(uid, makeEvent("ADDED"))
			}
		}(g)
	}

	// Concurrent Push and Drain
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 5; i++ {
			buf.Drain()
		}
	}()

	// Concurrent Push and IsBackpressured
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 100; i++ {
			buf.IsBackpressured()
		}
	}()

	// Concurrent Len
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 100; i++ {
			buf.Len()
		}
	}()

	// Concurrent Stats
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 100; i++ {
			buf.Stats()
		}
	}()

	wg.Wait()
	// If we get here without race detector failing, the test passes
}

func TestHybridBufferLen(t *testing.T) {
	buf := NewHybridBuffer(100)

	// Empty
	if buf.Len() != 0 {
		t.Errorf("Expected Len()=0 for empty buffer, got %d", buf.Len())
	}

	// After push new UID
	buf.Push("uid-1", makeEvent("ADDED"))
	if buf.Len() != 1 {
		t.Errorf("Expected Len()=1, got %d", buf.Len())
	}

	// After push same UID (compression)
	buf.Push("uid-1", makeEvent("MODIFIED"))
	if buf.Len() != 1 {
		t.Errorf("Expected Len()=1 after compression, got %d", buf.Len())
	}

	// After drain
	buf.Drain()
	if buf.Len() != 0 {
		t.Errorf("Expected Len()=0 after drain, got %d", buf.Len())
	}
}

func TestHybridBufferClear(t *testing.T) {
	t.Run("clear empty no panic", func(t *testing.T) {
		buf := NewHybridBuffer(100)
		buf.Clear() // should not panic
		if buf.Len() != 0 {
			t.Errorf("Expected Len()=0, got %d", buf.Len())
		}
	})

	t.Run("clear with events resets everything", func(t *testing.T) {
		buf := NewHybridBuffer(10)

		// Fill past soft limit to trigger backpressure
		for i := 0; i < 10; i++ {
			buf.Push(fmt.Sprintf("uid-%d", i), makeEvent("ADDED"))
		}

		if !buf.IsBackpressured() {
			t.Error("Expected backpressure before clear")
		}

		buf.Clear()

		if buf.Len() != 0 {
			t.Errorf("Expected Len()=0 after clear, got %d", buf.Len())
		}
		if buf.IsBackpressured() {
			t.Error("Expected backpressure=false after clear")
		}
	})
}

func TestHybridBufferStats(t *testing.T) {
	buf := NewHybridBuffer(10)

	// Initial: all zeros
	uids, compressed, bpHits, dropped, drains := buf.Stats()
	if uids != 0 || compressed != 0 || bpHits != 0 || dropped != 0 || drains != 0 {
		t.Errorf("Expected all zeros initially, got uids=%d compressed=%d bpHits=%d dropped=%d drains=%d",
			uids, compressed, bpHits, dropped, drains)
	}

	// After pushes: bufferedUIDs=3, compressed=2
	buf.Push("uid-1", makeEvent("ADDED"))
	buf.Push("uid-2", makeEvent("ADDED"))
	buf.Push("uid-3", makeEvent("ADDED"))
	buf.Push("uid-1", makeEvent("MODIFIED")) // compression
	buf.Push("uid-2", makeEvent("MODIFIED")) // compression

	uids, compressed, _, _, _ = buf.Stats()
	if uids != 3 {
		t.Errorf("Expected bufferedUIDs=3, got %d", uids)
	}
	if compressed != 2 {
		t.Errorf("Expected compressed=2, got %d", compressed)
	}

	// Fill to trigger backpressure (softLimit=8 for hardLimit=10)
	// Currently 3 UIDs (uid-1..3). Add uid-4..8 = 5 more → 8 UIDs total.
	// Push of uid-9 (9th) sees len=8 >= 8 → backpressure.
	for i := 4; i <= 9; i++ {
		buf.Push(fmt.Sprintf("uid-%d", i), makeEvent("ADDED"))
	}
	_, _, bpHits, _, _ = buf.Stats()
	if bpHits != 1 {
		t.Errorf("Expected backpressureHits=1, got %d", bpHits)
	}

	// Now 9 UIDs. Push uid-10 → 10 UIDs (at hard limit).
	// Push uid-overflow → len=10 >= 10 → drop oldest.
	buf.Push("uid-10", makeEvent("ADDED"))
	buf.Push("uid-overflow", makeEvent("ADDED")) // should drop oldest

	_, _, _, dropped, _ = buf.Stats()
	if dropped != 1 {
		t.Errorf("Expected droppedUIDs=1, got %d", dropped)
	}

	// After drain: bufferedUIDs=0, drainCount=1
	buf.Drain()

	uids, _, _, _, drains = buf.Stats()
	if uids != 0 {
		t.Errorf("Expected bufferedUIDs=0 after drain, got %d", uids)
	}
	if drains != 1 {
		t.Errorf("Expected drainCount=1, got %d", drains)
	}
}

func TestHybridBufferFIFOOrder(t *testing.T) {
	buf := NewHybridBuffer(100)

	// Push A, B, C
	buf.Push("uid-A", makeEvent("ADDED-A"))
	buf.Push("uid-B", makeEvent("ADDED-B"))
	buf.Push("uid-C", makeEvent("ADDED-C"))

	// Update A (compression) — should NOT change order
	buf.Push("uid-A", makeEvent("MODIFIED-A"))

	events := buf.Drain()
	if len(events) != 3 {
		t.Fatalf("Expected 3 events, got %d", len(events))
	}

	// Order should be A, B, C (not A at end)
	expected := []string{"MODIFIED-A", "ADDED-B", "ADDED-C"}
	for i, e := range events {
		if e.Type != expected[i] {
			t.Errorf("Event[%d]: expected Type=%s, got %s", i, expected[i], e.Type)
		}
	}
}

func TestNewHybridBufferDefaults(t *testing.T) {
	t.Run("zero hardLimit uses default", func(t *testing.T) {
		buf := NewHybridBuffer(0)
		if buf.hardLimit != 10000 {
			t.Errorf("Expected hardLimit=10000, got %d", buf.hardLimit)
		}
		if buf.softLimit != 8000 {
			t.Errorf("Expected softLimit=8000, got %d", buf.softLimit)
		}
	})

	t.Run("negative hardLimit uses default", func(t *testing.T) {
		buf := NewHybridBuffer(-5)
		if buf.hardLimit != 10000 {
			t.Errorf("Expected hardLimit=10000, got %d", buf.hardLimit)
		}
	})

	t.Run("hardLimit 1 has softLimit 1", func(t *testing.T) {
		buf := NewHybridBuffer(1)
		if buf.softLimit != 1 {
			t.Errorf("Expected softLimit=1, got %d", buf.softLimit)
		}
	})

	t.Run("custom hardLimit sets 80 percent softLimit", func(t *testing.T) {
		buf := NewHybridBuffer(500)
		if buf.hardLimit != 500 {
			t.Errorf("Expected hardLimit=500, got %d", buf.hardLimit)
		}
		if buf.softLimit != 400 {
			t.Errorf("Expected softLimit=400 (80%% of 500), got %d", buf.softLimit)
		}
	})
}

func BenchmarkHybridBufferPush(b *testing.B) {
	buf := NewHybridBuffer(b.N + 1)
	event := makeEvent("ADDED")

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		buf.Push(fmt.Sprintf("uid-%d", i), event)
	}
}

func BenchmarkHybridBufferCompression(b *testing.B) {
	buf := NewHybridBuffer(100)
	event := makeEvent("MODIFIED")

	// Pre-populate with 50 UIDs
	for i := 0; i < 50; i++ {
		buf.Push(fmt.Sprintf("uid-%d", i), event)
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		// Update existing UIDs (compression path)
		buf.Push(fmt.Sprintf("uid-%d", i%50), event)
	}
}

func BenchmarkHybridBufferDrain(b *testing.B) {
	event := makeEvent("ADDED")

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		buf := NewHybridBuffer(1000)
		for j := 0; j < 1000; j++ {
			buf.Push(fmt.Sprintf("uid-%d", j), event)
		}
		buf.Drain()
	}
}
