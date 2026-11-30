// fetch_test.go covers the bounds of Fetcher: one read for callers of the same
// document, a caller that leaves does not cancel the read for the others, the
// read slot belongs to the read (not to each waiter), and the timeout and size
// limit end a read.
package resourceschema

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const tinyDocument = `{"components":{"schemas":{"A":{"type":"string"}}}}`

func testLimits() Limits {
	return Limits{Timeout: 5 * time.Second, MaxDocument: 1 << 20, MaxConcurrent: 4}
}

// gatedOpen counts opens and blocks each until release is closed.
type gatedOpen struct {
	opens   atomic.Int32
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func newGatedOpen() *gatedOpen {
	return &gatedOpen{entered: make(chan struct{}), release: make(chan struct{})}
}

func (g *gatedOpen) open(ctx context.Context) (io.ReadCloser, error) {
	g.opens.Add(1)
	g.once.Do(func() { close(g.entered) })
	select {
	case <-g.release:
		return io.NopCloser(strings.NewReader(tinyDocument)), nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func TestFetcherSharesOneReadAndSurvivesALeavingCaller(t *testing.T) {
	f := NewFetcher(testLimits())
	gate := newGatedOpen()

	leaving, leave := context.WithCancel(context.Background())
	leftErr := make(chan error, 1)
	go func() {
		_, err := f.Schemas(leaving, "c\x00/doc", gate.open)
		leftErr <- err
	}()
	<-gate.entered

	const stayers = 3
	results := make(chan error, stayers)
	for i := 0; i < stayers; i++ {
		go func() {
			schemas, err := f.Schemas(context.Background(), "c\x00/doc", gate.open)
			if err == nil && len(schemas) != 1 {
				err = errors.New("wrong schemas")
			}
			results <- err
		}()
	}

	leave()
	if err := <-leftErr; !errors.Is(err, context.Canceled) {
		t.Fatalf("leaving caller = %v, want context.Canceled", err)
	}
	// Let the waiters join the read before it ends.
	time.Sleep(50 * time.Millisecond)
	close(gate.release)
	for i := 0; i < stayers; i++ {
		if err := <-results; err != nil {
			t.Fatalf("waiting caller: %v", err)
		}
	}
	if n := gate.opens.Load(); n != 1 {
		t.Fatalf("document opened %d times, want 1", n)
	}
}

func TestFetcherSlotPerReadNotPerWaiter(t *testing.T) {
	limits := testLimits()
	limits.MaxConcurrent = 2
	f := NewFetcher(limits)
	blocked := newGatedOpen()
	defer close(blocked.release)

	for i := 0; i < 3; i++ {
		go func() { _, _ = f.Schemas(context.Background(), "c\x00/blocked", blocked.open) }()
	}
	<-blocked.entered

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, err := f.Schemas(ctx, "c\x00/other", func(context.Context) (io.ReadCloser, error) {
		return io.NopCloser(strings.NewReader(tinyDocument)), nil
	})
	if err != nil {
		t.Fatalf("a second document must read while three callers wait for the first: %v", err)
	}
}

func TestFetcherTimeoutEndsTheRead(t *testing.T) {
	limits := testLimits()
	limits.Timeout = 50 * time.Millisecond
	f := NewFetcher(limits)
	gate := newGatedOpen()
	defer close(gate.release)
	_, err := f.Schemas(context.Background(), "c\x00/slow", gate.open)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Schemas = %v, want DeadlineExceeded", err)
	}
}

func TestFetcherErrors(t *testing.T) {
	limits := testLimits()
	limits.MaxDocument = int64(len(tinyDocument) - 1)
	f := NewFetcher(limits)
	_, err := f.Schemas(context.Background(), "c\x00/big", func(context.Context) (io.ReadCloser, error) {
		return io.NopCloser(strings.NewReader(tinyDocument)), nil
	})
	if !errors.Is(err, ErrDocumentTooLarge) {
		t.Fatalf("oversized document = %v, want ErrDocumentTooLarge", err)
	}

	_, err = f.Schemas(context.Background(), "c\x00/panic", func(context.Context) (io.ReadCloser, error) {
		panic("broken reader")
	})
	if err == nil || !strings.Contains(err.Error(), "panicked") {
		t.Fatalf("a panic in the shared read must come back as an error: %v", err)
	}

	openErr := errors.New("forbidden")
	_, err = f.Schemas(context.Background(), "c\x00/denied", func(context.Context) (io.ReadCloser, error) {
		return nil, openErr
	})
	if !errors.Is(err, openErr) {
		t.Fatalf("open error = %v", err)
	}
}

// BenchmarkReadAndExtractServiceMonitor reads the largest document of the
// recorded fixtures (monitoring.coreos.com/v1, 1.7 MB, 1.4 MB of it schemas) and extracts
// ServiceMonitor: the work of one form opening on a cold document.
func BenchmarkReadAndExtractServiceMonitor(b *testing.B) {
	doc := loadFixture(b, "monitoring.coreos.com_v1")
	gvk := GVK{Group: "monitoring.coreos.com", Version: "v1", Kind: "ServiceMonitor"}
	b.SetBytes(int64(len(doc)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		schemas, err := ReadSchemas(bytes.NewReader(doc))
		if err != nil {
			b.Fatal(err)
		}
		if _, err := Extract(schemas, gvk, 1<<20); err != nil {
			b.Fatal(err)
		}
	}
}
