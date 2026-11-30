package logs

import (
	"context"
	"testing"
	"time"
)

func TestDynamicMultiplexerDrainsTerminalEventsWhenChildDoneReady(t *testing.T) {
	for i := 0; i < 100; i++ {
		childOutput := make(chan *LogLine, 2)
		childOutput <- &LogLine{EventType: EventTypeError, ErrorCode: ErrorCodeTimeout}
		childOutput <- &LogLine{EventType: EventTypeClosed, ErrorCode: ErrorCodeTimeout}
		close(childOutput)
		childDone := make(chan struct{})
		close(childDone)

		dm := &DynamicMultiplexer{
			ctx:    context.Background(),
			output: make(chan *LogLine, 2),
		}
		dm.wg.Add(1)
		dm.streamPodLogs(&podStreamEntry{stream: &LogStream{Output: childOutput, Done: childDone}})
		if len(dm.output) != 2 {
			t.Fatalf("iteration %d: got %d events, want ERROR and CLOSED", i, len(dm.output))
		}
		if got := (<-dm.output).EventType; got != EventTypeError {
			t.Fatalf("iteration %d: first event = %v", i, got)
		}
		if got := (<-dm.output).EventType; got != EventTypeClosed {
			t.Fatalf("iteration %d: second event = %v", i, got)
		}
	}
}

func TestDynamicMultiplexerDoesNotDropReconnectSignalBehindFullBuffer(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	dm := &DynamicMultiplexer{ctx: ctx, output: make(chan *LogLine, 1)}
	dm.output <- &LogLine{EventType: EventTypeLog}
	drained := make(chan struct{})
	go func() {
		time.Sleep(150 * time.Millisecond)
		<-dm.output
		close(drained)
	}()
	if !dm.forwardPodLine(&LogLine{EventType: EventTypeReconnected}) {
		t.Fatal("reconnect signal was not forwarded")
	}
	<-drained
	if got := (<-dm.output).EventType; got != EventTypeReconnected {
		t.Fatalf("forwarded event = %v, want RECONNECTED", got)
	}
}
