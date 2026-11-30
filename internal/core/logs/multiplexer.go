// multiplexer.go merges multiple container log streams in timestamp order.
package logs

import (
	"container/heap"
	"context"
	"sync"
)

// LogMultiplexer merges N log streams into one with timestamp ordering.
// It uses a min-heap for efficient merging.
type LogMultiplexer struct {
	bufferSize int // Buffer size for each stream
}

// NewLogMultiplexer creates a new multiplexer.
func NewLogMultiplexer() *LogMultiplexer {
	return &LogMultiplexer{
		bufferSize: 10, // A small buffer for ordering
	}
}

// Multiplex merges the logs of N streams into one output channel.
// It guarantees timestamp ordering within bufferSize.
func (m *LogMultiplexer) Multiplex(ctx context.Context, streams []*LogStream, output chan<- *LogLine, done chan struct{}) {
	defer close(output)
	defer close(done)

	if len(streams) == 0 {
		return
	}

	// With a single stream, just proxy it
	if len(streams) == 1 {
		m.proxySingleStream(ctx, streams[0], output)
		return
	}

	// For N streams use a heap-based merge
	m.mergeStreams(ctx, streams, output)
}

// proxySingleStream simply passes the logs of one stream to the output.
func (m *LogMultiplexer) proxySingleStream(ctx context.Context, stream *LogStream, output chan<- *LogLine) {
	for {
		select {
		case <-ctx.Done():
			return
		case line, ok := <-stream.Output:
			if !ok {
				// Channel closed, exit
				return
			}
			// Send the line to the output
			select {
			case output <- line:
			case <-ctx.Done():
				return
			}
		}
	}
}

// mergeStreams merges N streams using a min-heap for ordering.
func (m *LogMultiplexer) mergeStreams(ctx context.Context, streams []*LogStream, output chan<- *LogLine) {
	sources, pq, wg, ok := m.initializeSources(ctx, streams)
	if !ok {
		return
	}
	closeSourcesWhenDone(sources, wg)
	m.drainPriorityQueue(ctx, &pq, output)
}

func (m *LogMultiplexer) initializeSources(
	ctx context.Context,
	streams []*LogStream,
) ([]*streamSource, PriorityQueue, *sync.WaitGroup, bool) {
	sources := make([]*streamSource, len(streams))
	pq := make(PriorityQueue, 0, len(streams))
	wg := &sync.WaitGroup{}
	for i, stream := range streams {
		source := &streamSource{
			stream: stream,
			buffer: make(chan *LogLine, m.bufferSize),
			done:   make(chan struct{}),
			index:  i,
		}
		sources[i] = source
		wg.Add(1)
		go func(src *streamSource) {
			defer wg.Done()
			m.readStream(ctx, src)
		}(source)
		if !primeStreamSource(ctx, source, &pq) {
			return nil, nil, nil, false
		}
	}
	return sources, pq, wg, true
}

func primeStreamSource(ctx context.Context, source *streamSource, pq *PriorityQueue) bool {
	select {
	case line, ok := <-source.buffer:
		if ok && line != nil {
			source.current = line
			heap.Push(pq, source)
		}
		return true
	case <-ctx.Done():
		return false
	}
}

func closeSourcesWhenDone(sources []*streamSource, wg *sync.WaitGroup) {
	go func() {
		wg.Wait()
		for _, source := range sources {
			close(source.done)
		}
	}()
}

func (m *LogMultiplexer) drainPriorityQueue(ctx context.Context, pq *PriorityQueue, output chan<- *LogLine) {
	for pq.Len() > 0 {
		select {
		case <-ctx.Done():
			return
		default:
		}

		// Take the source with the smallest timestamp
		source := heap.Pop(pq).(*streamSource)

		// Send the current line to the output
		select {
		case output <- source.current:
		case <-ctx.Done():
			return
		}

		// Try to get the next line from this source
		select {
		case line, ok := <-source.buffer:
			if ok && line != nil {
				source.current = line
				heap.Push(pq, source)
			}
			// If the channel is closed or nil, just do not push back to the heap
		case <-source.done:
			// The source has finished
		case <-ctx.Done():
			return
		}
	}
}

// readStream reads from the LogStream and pushes into the source buffer.
func (m *LogMultiplexer) readStream(ctx context.Context, source *streamSource) {
	defer close(source.buffer)

	for {
		select {
		case line, ok := <-source.stream.Output:
			if !ok {
				return
			}
			select {
			case source.buffer <- line:
			case <-ctx.Done():
				return
			}
		case <-source.stream.Done:
			return
		case <-ctx.Done():
			return
		}
	}
}

// streamSource is one log source for the heap.
type streamSource struct {
	stream  *LogStream    // Source stream
	buffer  chan *LogLine // Prefetch buffer
	current *LogLine      // Current line for comparison
	done    chan struct{} // Completion signal
	index   int           // Index in the heap
}

// PriorityQueue implements heap.Interface for timestamp ordering
type PriorityQueue []*streamSource

func (pq PriorityQueue) Len() int { return len(pq) }

func (pq PriorityQueue) Less(i, j int) bool {
	// Compare by timestamp
	return pq[i].current.Timestamp.Before(pq[j].current.Timestamp)
}

func (pq PriorityQueue) Swap(i, j int) {
	pq[i], pq[j] = pq[j], pq[i]
	pq[i].index = i
	pq[j].index = j
}

func (pq *PriorityQueue) Push(x interface{}) {
	n := len(*pq)
	item := x.(*streamSource)
	item.index = n
	*pq = append(*pq, item)
}

func (pq *PriorityQueue) Pop() interface{} {
	old := *pq
	n := len(old)
	item := old[n-1]
	old[n-1] = nil  // avoid memory leak
	item.index = -1 // for safety
	*pq = old[0 : n-1]
	return item
}
