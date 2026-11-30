// Package operations - bulk_runner.go
//
// The executor every bulk operation (scale, restart, set image, set env,
// workload suspend/resume, label, delete, CronJob suspend/resume/trigger, Job
// retrigger) runs its targets through: a bounded pool of workers, one
// request-rate budget for the whole operation, and no new target once the
// caller's stream is cancelled.
package operations

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/util/flowcontrol"

	"vortilis.com/vorpilot/internal/clusteraccess"
	"vortilis.com/vorpilot/internal/config"
	"vortilis.com/vorpilot/internal/k8sstatus"
	"vortilis.com/vorpilot/internal/kubernetes"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// defaultBulkLimits stand in for a zero field of a handler's limits (one
// built without SetBulkActionLimits, as in tests).
var defaultBulkLimits = config.DefaultLifecycleConfig().BulkAction

// bulkLimits are one bulk operation's concurrency and request rate
// (config.BulkActionConfig). client-go's own 5 requests per second made a
// scale of 200 Deployments take about two minutes. The rate is the
// operation's, not each client's: its dynamic and typed clients draw from one
// token bucket.
type bulkLimits config.BulkActionConfig

// SetBulkActionLimits sets the concurrency and request rate of one bulk
// operation; a zero or negative field keeps its default. Call once at wiring,
// before the handler serves requests.
func (h *OperationHandler) SetBulkActionLimits(limits config.BulkActionConfig) {
	h.bulk = bulkLimits(limits)
}

func (l bulkLimits) workerCount() int {
	if l.Workers > 0 {
		return l.Workers
	}
	return defaultBulkLimits.Workers
}

func (l bulkLimits) rateLimiter() flowcontrol.RateLimiter {
	qps, burst := l.QPS, l.Burst
	if qps <= 0 {
		qps = defaultBulkLimits.QPS
	}
	if burst <= 0 {
		burst = defaultBulkLimits.Burst
	}
	return flowcontrol.NewTokenBucketRateLimiter(float32(qps), max(burst, qps))
}

// bulkRestConfig is the caller's rest.Config for one bulk operation, with the
// operation's own token bucket. Clients built from it must not come from the
// pool (kubernetes.NewRequestDynamicClient / NewRequestTypedClient): a pooled
// client keeps the limiter of the config it was first built from.
func (h *OperationHandler) bulkRestConfig(ctx context.Context, clusterID string) (*rest.Config, error) {
	userConfig, err := h.getUserRestConfig(ctx, clusterID)
	if err != nil {
		return nil, err
	}
	restConfig := rest.CopyConfig(userConfig)
	restConfig.RateLimiter = h.bulk.rateLimiter()
	return restConfig, nil
}

// bulkDynamicClient is the dynamic client of one bulk operation, on its own
// token bucket (bulkRestConfig). The release must be called when the
// operation ends.
func (h *OperationHandler) bulkDynamicClient(ctx context.Context, clusterID string) (dynamic.Interface, func(), error) {
	restConfig, err := h.bulkRestConfig(ctx, clusterID)
	if err != nil {
		return nil, nil, err
	}
	client, release, err := kubernetes.NewRequestDynamicClient(restConfig)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to get dynamic client for cluster %s: %w", clusterID, err)
	}
	return client, release, nil
}

// bulkHooks report one target. begin runs before its work, end after it with
// what the work returned — unless the caller cancelled meanwhile, when end is
// not called at all; all calls of one runBulk are serialized, so a hook
// may send on the operation's stream (a gRPC stream's Send is not safe for
// concurrent use) and count without a lock of its own. A target's error for
// which stops returns true ends the operation (see runBulk); nil stops never.
type bulkHooks[T any] struct {
	begin func(name string)
	end   func(name string, result T, err error)
	stops func(err error) bool
}

// runBulk runs work for each name on up to workers goroutines and returns
// once every started target has ended. Targets start in the order given and
// may end in any order. No further target starts once ctx is done or a
// target's error stops the operation (hooks.stops); the targets already
// started end on their own. It returns how many targets never started and
// the error that stopped the operation, if any.
func runBulk[T any](
	ctx context.Context,
	names []string,
	workers int,
	work func(ctx context.Context, name string) (T, error),
	hooks bulkHooks[T],
) (notStarted int, stopped error) {
	workers = min(max(workers, 1), len(names))
	run := &bulkRun[T]{ctx: ctx, work: work, hooks: hooks, next: make(chan string)}
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for name := range run.next {
				run.target(name)
			}
		}()
	}
	started := run.dispatch(names)
	close(run.next)
	wg.Wait()
	// The workers are done: stopped and skipped are read without the lock.
	return len(names) - started + run.skipped, run.stopped
}

// bulkRun is the state one runBulk call shares between its dispatcher and
// its workers.
type bulkRun[T any] struct {
	ctx   context.Context
	work  func(ctx context.Context, name string) (T, error)
	hooks bulkHooks[T]
	next  chan string // the dispatcher offers each name to a free worker

	mu      sync.Mutex // serializes the hooks and guards stopped and skipped
	stopped error
	// skipped counts names a worker received after the operation ended: the
	// dispatcher may already be offering the next name when a target stops it.
	skipped int
}

// target runs one name a worker received: skipped once the operation has
// ended, else begin, the work and — unless the caller cancelled meanwhile —
// end, which may stop the operation (bulkHooks.stops).
func (r *bulkRun[T]) target(name string) {
	r.mu.Lock()
	if r.stopped != nil || r.ctx.Err() != nil {
		r.skipped++
		r.mu.Unlock()
		return
	}
	r.hooks.begin(name)
	r.mu.Unlock()

	result, err := r.work(r.ctx, name)

	r.mu.Lock()
	defer r.mu.Unlock()
	if r.ctx.Err() != nil {
		// The caller cancelled: nothing more reaches its stream, and a target
		// cut short by the cancel is no failure of its own to log or count.
		return
	}
	r.hooks.end(name, result, err)
	if err != nil && r.stopped == nil && r.hooks.stops != nil && r.hooks.stops(err) {
		r.stopped = err
	}
}

func (r *bulkRun[T]) isStopped() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.stopped != nil
}

// dispatch offers the names in order, each to a free worker, until ctx is
// done or a target stopped the operation; it returns how many were taken.
func (r *bulkRun[T]) dispatch(names []string) (started int) {
	for _, name := range names {
		// A done ctx and a free worker may both be ready and select would pick
		// either, so the checks come first.
		if r.ctx.Err() != nil || r.isStopped() {
			return started
		}
		select {
		case <-r.ctx.Done():
			return started
		case r.next <- name:
			started++
		}
	}
	return started
}

// clusterFailure tells an error that says nothing about the one target it
// came from: the cluster access is revoked, unavailable or spent, the cluster
// rejected Scout's credential (401), or no answer came at all (a dial, TLS or
// tunnel failure, a deadline). Every later target would fail the same way, so
// such an error stops the operation and becomes its status (k8sstatus), as
// the answer to a per-name check before the first target used to.
//
// Any other answer of the API server fails only its target — NotFound,
// Forbidden, Conflict, Invalid, and also a 5xx, a 429 client-go gave up
// retrying, or an admission webhook's timeout: those may concern this one
// object, and one slow webhook must not stop a thousand others.
func clusterFailure(err error, clusterID string) bool {
	switch {
	case errors.Is(err, context.Canceled):
		return false // the caller's own cancel: runBulk stops on its ctx
	case errors.Is(err, clusteraccess.ErrRevoked),
		errors.Is(err, clusteraccess.ErrUnavailable),
		errors.Is(err, clusteraccess.ErrExhausted):
		// Checked before the API's answer: an access category joined with the
		// status of the call that failed still concerns the whole cluster.
		return true
	case apierrors.IsUnauthorized(err):
		return true
	}
	var answered apierrors.APIStatus
	if errors.As(err, &answered) {
		return false
	}
	code, ok := k8sstatus.Known(err, clusterID)
	if !ok {
		return false
	}
	switch code {
	case codes.Unavailable, codes.DeadlineExceeded, codes.FailedPrecondition, codes.ResourceExhausted:
		return true
	}
	return false
}

// bulkInterrupted is the status of a bulk operation that did not run to its
// end, or nil when it did: the context's status when the caller cancelled (so
// the stream ends Canceled rather than with a failed send of the summary),
// else the status of the cluster failure that stopped it (runBulk). Either
// way no summary follows; the client closes what was left.
func bulkInterrupted(
	ctx context.Context,
	logger *logpkg.Logger,
	clusterID, operation string,
	total, notStarted int,
	stopped error,
) error {
	fields := map[string]any{
		"cluster_id":  clusterID,
		"operation":   operation,
		"total":       total,
		"not_started": notStarted,
	}
	if err := ctx.Err(); err != nil {
		logger.TypedWithFields(logpkg.LogTypeKubernetes, fields).Info("Bulk operation cancelled by the caller")
		return status.FromContextError(err).Err()
	}
	if stopped != nil {
		fields["error"] = stopped.Error()
		logger.TypedWithFields(logpkg.LogTypeKubernetes, fields).Warn("Bulk operation stopped by a cluster failure")
		return k8sstatus.Errorf(stopped, clusterID, "%s stopped: %v", operation, stopped)
	}
	return nil
}
