// Package service - observability_logs_send.go
//
// The limit on how long one entry of a log stream may wait for its client.
//
// A log stream waits for a slow client instead of dropping lines, and all the
// way up: the kubelet is read only as fast as the client reads. A client that
// has stopped reading altogether (a frozen browser tab) would hold its
// connections to the cluster for ever. After logSendTimeout the stream ends
// with Unavailable, and the client goes on from its last line when it is back.
package service

import (
	"sync/atomic"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

const logSendTimeout = 60 * time.Second

type logSender struct {
	stream interface{ Send(*pbv1.LogEntry) error }
	// waitingSince is when the current Send began (UnixNano), 0 between two.
	waitingSince atomic.Int64
}

func (s *logSender) Send(entry *pbv1.LogEntry) error {
	s.waitingSince.Store(time.Now().UnixNano())
	defer s.waitingSince.Store(0)
	return s.stream.Send(entry)
}

func (s *logSender) waited() time.Duration {
	since := s.waitingSince.Load()
	if since == 0 {
		return 0
	}
	return time.Duration(time.Now().UnixNano() - since)
}

// forwardWithin runs forward with a sender for the stream. A blocked Send can
// be ended only by the return of the handler, so forward has a goroutine of its
// own: it leaves its last Send when the handler has returned.
func forwardWithin(
	stream interface{ Send(*pbv1.LogEntry) error }, limit time.Duration, forward func(*logSender) error,
) error {
	sender := &logSender{stream: stream}
	done := make(chan error, 1)
	go func() { done <- forward(sender) }()
	ticker := time.NewTicker(limit / 4)
	defer ticker.Stop()
	for {
		select {
		case err := <-done:
			return err
		case <-ticker.C:
			if sender.waited() > limit {
				return status.Errorf(codes.Unavailable, "the client did not read the log stream for %s", limit)
			}
		}
	}
}
