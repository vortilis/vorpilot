// Package service - helm_running.go: whether an operation on a release is
// still running, for the release page (GetHelmRelease.operation_running) and
// for the operations that would run over it.
//
// Why: an operation outlives the request that started it (helm_ops.go), so a
// page reloaded mid-operation finds the release in pending-* or uninstalling
// and cannot tell a running operation from one that died — and the way out of
// a stuck release, a rollback, is the one operation Helm lets run on a pending
// record. Over a running operation that rollback would interleave with it. On
// a Server with several replicas the per-replica lock (helmOps.running) does not
// see another replica's operation, and the operation may not be ours at all (helm
// CLI, a GitOps controller).
//
// What every replica can read is the record: when the operation started and
// when Helm last started one of its hooks (Helm records each hook start).
// Helm bounds every step by the operation timeout, not the operation as a
// whole — each hook, the deletions around it and the wait for the resources
// get the full timeout again. So:
//   - a record without hooks may still be running for the timeout (the wait)
//     plus runningMargin after its start;
//   - a record with hooks, for hookedRunningSpans timeouts plus runningMargin
//     after the later of its start and its latest hook start — a hook, the
//     deletions after it and the wait or the next hook's deletion before it.
//
// After that the record is taken as stuck and may be rolled back. It is a
// bound, not knowledge: an operation run with a longer timeout than Scout's
// (helm --timeout, a controller's own), or one whose every step exhausts its
// timeout, can still be running past it.
package service

import (
	"context"
	"fmt"
	"time"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/core/helm"
)

// runningMargin is added to the bound: the timeout bounds Helm's waits, not
// the writes around them, and the Scout clock and the clock of whoever wrote
// the record may differ by a little.
const runningMargin = time.Minute

// hookedRunningSpans is how many timeouts may pass between two records Helm
// writes while hooks run (see the file comment).
const hookedRunningSpans = 3

// runningUntil is when latest, the release's latest record, stops counting as
// a possibly running operation, and when that operation started. ok is false
// for a settled record and for one without a start time (it shows as stuck,
// as before).
func (s *HelmService) runningUntil(latest *helm.Release) (started, until time.Time, ok bool) {
	started, inFlight := latest.InFlight()
	if !inFlight || started.IsZero() {
		return started, time.Time{}, false
	}
	if len(latest.Hooks) == 0 {
		return started, started.Add(s.ops.timeout + runningMargin), true
	}
	from := started
	if hookStart := latest.LastHookStart(started); hookStart.After(from) {
		from = hookStart
	}
	return started, from.Add(hookedRunningSpans*s.ops.timeout + runningMargin), true
}

// mayBeRunning reports whether latest belongs to an operation that may still
// be running by Scout's clock now, with its start and the end of that window.
// A record this replica's own operation left behind when it ended is not
// running (endedHere). A start far ahead of Scout's clock is not trusted.
func (s *HelmService) mayBeRunning(key string, latest *helm.Release, now time.Time) (started, until time.Time, running bool) {
	started, until, ok := s.runningUntil(latest)
	if !ok || s.endedHere(key, latest.Version) {
		return started, until, false
	}
	return started, until, now.Before(until) && started.Sub(now) < s.ops.timeout+runningMargin
}

// runsHere reports whether this replica runs an operation on the release.
func (s *HelmService) runsHere(key string) bool {
	s.ops.mu.Lock()
	defer s.ops.mu.Unlock()
	_, busy := s.ops.running[key]
	return busy
}

// endedHere reports whether revision is the in-flight record an operation of
// this replica left behind when it ended — a rollback or an uninstall whose
// hook failed leaves its pending-rollback or uninstalling record as it was.
func (s *HelmService) endedHere(key string, revision int) bool {
	s.ops.mu.Lock()
	defer s.ops.mu.Unlock()
	left, ok := s.ops.ended[key]
	return ok && left == revision
}

// rememberEnded records, after this replica's operation on the release ended,
// the in-flight record it left behind, if any (a fresh read: the operation
// wrote it). A read that fails records nothing; the window then applies.
func (s *HelmService) rememberEnded(ctx context.Context, reader *helm.Reader, key, namespace, name string) {
	latest, err := reader.Latest(ctx, namespace, name)
	s.ops.mu.Lock()
	defer s.ops.mu.Unlock()
	delete(s.ops.ended, key)
	if err != nil {
		return
	}
	if _, inFlight := latest.InFlight(); inFlight {
		s.ops.ended[key] = latest.Version
	}
}

// operationKey is the release's key in helmOps.running and helmOps.ended.
func operationKey(clusterID, namespace, name string) string {
	return clusterID + "/" + namespace + "/" + name
}

// refusesWhileRunning: the operations Helm lets run on a pending record —
// rollback (redeploy is one), uninstall and the API mapping, which rewrites the
// record. Helm itself refuses an upgrade or an install there.
func refusesWhileRunning(kind pbv1.HelmOperationKind) bool {
	switch kind {
	case pbv1.HelmOperationKind_HELM_OPERATION_KIND_ROLLBACK,
		pbv1.HelmOperationKind_HELM_OPERATION_KIND_UNINSTALL,
		pbv1.HelmOperationKind_HELM_OPERATION_KIND_MAP_APIS:
		return true
	}
	return false
}

// runningRefusal is why kind must not start on the release (key, latest) now,
// "" when it may.
func (s *HelmService) runningRefusal(key string, latest *helm.Release, kind pbv1.HelmOperationKind, now time.Time) string {
	if !refusesWhileRunning(kind) {
		return ""
	}
	if s.runsHere(key) {
		return "Another operation on this release is still running."
	}
	started, until, running := s.mayBeRunning(key, latest, now)
	if !running {
		return ""
	}
	const layout = "2006-01-02 15:04:05 UTC"
	return fmt.Sprintf("An operation on this release started at %s and may still be running; try again after it ends or after %s.",
		started.UTC().Format(layout), until.UTC().Format(layout))
}
