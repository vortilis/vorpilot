// file_transfers.go — the file browser's transfers in flight, so the frontend
// can cancel one by its ID (CancelDownload, CancelUpload). The bulk,
// workload, Job and CronJob actions and the topology graphs keep their running
// calls in a table of their own of the same kind (bulk.go, workloads.go,
// jobs.go, cronjobs.go, topology.go).
//
// A transfer is not a subscription: it ends on its own when the file is
// through, and the frontend does not list it in its heartbeat. In the
// subscription registry the TTL reaper cancelled every transfer that ran
// longer than its TTL, without any event for the frontend.

package backend

import (
	"context"
	"sync"
	"time"
)

// earlyCancelTTL bounds how long a cancel that came before its transfer
// started is kept for it. Wails runs every binding call on a goroutine of its
// own, so CancelUpload may overtake the UploadFileFromPath it cancels by a
// moment; a cancel older than this belongs to a transfer that never came.
const earlyCancelTTL = time.Minute

// transferTable maps a transfer's key to the cancel of its context.
type transferTable struct {
	mu      sync.Mutex
	cancels map[string]context.CancelFunc
	// early holds cancels of keys not in flight, with when they came: start
	// honours one younger than earlyCancelTTL.
	early map[string]time.Time
}

func newTransferTable() *transferTable {
	return &transferTable{
		cancels: make(map[string]context.CancelFunc),
		early:   make(map[string]time.Time),
	}
}

// start derives the transfer's context from parent and records it under key.
// end cancels the context and forgets the key; the transfer calls it once it
// is done. A key already in flight is refused (ok false): the frontend makes
// upload IDs, and a second transfer under one key could not be cancelled
// apart from the first. A key cancelled before it started starts cancelled.
func (t *transferTable) start(parent context.Context, key string) (ctx context.Context, end func(), ok bool) {
	ctx, cancel := context.WithCancel(parent)
	t.mu.Lock()
	defer t.mu.Unlock()
	if _, exists := t.cancels[key]; exists {
		cancel()
		return ctx, func() {}, false
	}
	t.pruneEarlyLocked(time.Now())
	if _, cancelled := t.early[key]; cancelled {
		delete(t.early, key)
		cancel()
	}
	t.cancels[key] = cancel
	return ctx, func() {
		cancel()
		t.mu.Lock()
		delete(t.cancels, key)
		t.mu.Unlock()
	}, true
}

// cancel cancels the transfer under key. A key not in flight is kept for a
// start that may still come (earlyCancelTTL); a finished transfer's is
// dropped with the next prune.
func (t *transferTable) cancel(key string) {
	t.mu.Lock()
	cancel, ok := t.cancels[key]
	if !ok {
		now := time.Now()
		t.pruneEarlyLocked(now)
		t.early[key] = now
	}
	t.mu.Unlock()
	if ok {
		cancel()
	}
}

// pruneEarlyLocked drops early cancels older than earlyCancelTTL; t.mu held.
func (t *transferTable) pruneEarlyLocked(now time.Time) {
	for key, at := range t.early {
		if now.Sub(at) > earlyCancelTTL {
			delete(t.early, key)
		}
	}
}

func downloadKey(sessionID string) string { return "download:" + sessionID }
func uploadKey(operationID string) string { return "upload:" + operationID }
