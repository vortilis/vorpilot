// Package operations - bulk_runner_test.go: the bulk executor runs every
// target at most workers at a time, serializes its hooks, stops on a cancelled
// caller and on a cluster failure, and gives one operation one token bucket.
package operations

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"vortilis.com/vorpilot/internal/clusteraccess"
	"vortilis.com/vorpilot/internal/config"
)

func bulkNames(n int) []string {
	names := make([]string, n)
	for i := range names {
		names[i] = fmt.Sprintf("t-%03d", i)
	}
	return names
}

func TestRunBulk_BoundedConcurrencyEveryTargetOnce(t *testing.T) {
	names := bulkNames(40)
	var inFlight, peak atomic.Int32
	begun, ended := map[string]int{}, map[string]int{}
	// The hooks write plain maps: under -race this also proves they are serialized.
	notStarted, stopped := runBulk(context.Background(), names, 4,
		func(_ context.Context, name string) (string, error) {
			n := inFlight.Add(1)
			for {
				p := peak.Load()
				if n <= p || peak.CompareAndSwap(p, n) {
					break
				}
			}
			time.Sleep(time.Millisecond)
			inFlight.Add(-1)
			return "r-" + name, nil
		},
		bulkHooks[string]{
			begin: func(name string) { begun[name]++ },
			end: func(name, result string, err error) {
				assert.NoError(t, err)
				assert.Equal(t, "r-"+name, result)
				ended[name]++
			},
		})
	assert.Zero(t, notStarted)
	assert.NoError(t, stopped)
	assert.LessOrEqual(t, peak.Load(), int32(4))
	assert.Greater(t, peak.Load(), int32(1), "targets ran in parallel")
	for _, name := range names {
		assert.Equal(t, 1, begun[name], name)
		assert.Equal(t, 1, ended[name], name)
	}
}

func TestRunBulk_CancelStartsNothingMore(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	names := bulkNames(20)
	ran := 0
	notStarted, stopped := runBulk(ctx, names, 2,
		func(ctx context.Context, _ string) (struct{}, error) {
			return struct{}{}, ctx.Err()
		},
		bulkHooks[struct{}]{
			begin: func(string) {
				ran++
				if ran == 3 {
					cancel()
				}
			},
			end: func(string, struct{}, error) {},
		})
	assert.NoError(t, stopped)
	assert.Equal(t, len(names), ran+notStarted)
	assert.LessOrEqual(t, ran, 3)
}

func TestRunBulk_StopEndsTheOperation(t *testing.T) {
	boom := errors.New("cluster gone")
	names := bulkNames(10)
	ran := 0
	notStarted, stopped := runBulk(context.Background(), names, 1,
		func(context.Context, string) (struct{}, error) { return struct{}{}, boom },
		bulkHooks[struct{}]{
			begin: func(string) { ran++ },
			end:   func(string, struct{}, error) {},
			stops: func(err error) bool { return errors.Is(err, boom) },
		})
	assert.ErrorIs(t, stopped, boom)
	assert.Equal(t, 1, ran)
	assert.Equal(t, 9, notStarted)
}

func TestRunBulk_NoTargets(t *testing.T) {
	notStarted, stopped := runBulk(context.Background(), nil, 4,
		func(context.Context, string) (struct{}, error) {
			t.Fatal("no work expected")
			return struct{}{}, nil
		},
		bulkHooks[struct{}]{begin: func(string) {}, end: func(string, struct{}, error) {}})
	assert.Zero(t, notStarted)
	assert.NoError(t, stopped)
}

func TestClusterFailure(t *testing.T) {
	deployments := schema.GroupResource{Group: "apps", Resource: "deployments"}
	dial := &url.Error{Op: "Get", URL: "https://10.0.0.1:6443", Err: errors.New("dial tcp: connection refused")}

	// The whole cluster: no answer, Scout's credential rejected, access gone.
	for name, err := range map[string]error{
		"dial failure":        fmt.Errorf("failed to get scale: %w", dial),
		"deadline":            context.DeadlineExceeded,
		"401":                 apierrors.NewUnauthorized("token expired"),
		"access revoked":      clusteraccess.Mark(clusteraccess.ErrRevoked, "credential tombstoned"),
		"access unavailable":  clusteraccess.Mark(clusteraccess.ErrUnavailable, "no credential now"),
		"revoked, with a 403": errors.Join(clusteraccess.Mark(clusteraccess.ErrRevoked, "gone"), apierrors.NewForbidden(deployments, "w", errors.New("no"))),
	} {
		assert.True(t, clusterFailure(err, "c"), name)
	}

	// An answer about the target, even a server-side one, fails only it.
	for name, err := range map[string]error{
		"404":             apierrors.NewNotFound(deployments, "w"),
		"403":             apierrors.NewForbidden(deployments, "w", errors.New("no")),
		"409":             apierrors.NewConflict(deployments, "w", errors.New("changed")),
		"503":             apierrors.NewServiceUnavailable("down"),
		"429":             apierrors.NewTooManyRequests("slow down", 1),
		"webhook timeout": apierrors.NewTimeoutError("admission webhook did not answer", 10),
		"504":             apierrors.NewServerTimeout(deployments, "update", 1),
		"caller cancel":   context.Canceled,
		"unknown":         errors.New("something else"),
	} {
		assert.False(t, clusterFailure(err, "c"), name)
	}
}

func TestBulkInterrupted_Codes(t *testing.T) {
	wh := createTestWorkloadHandler(t)
	cases := map[string]struct {
		stopped error
		code    codes.Code
	}{
		"401":            {apierrors.NewUnauthorized("token expired"), codes.FailedPrecondition},
		"access revoked": {clusteraccess.Mark(clusteraccess.ErrRevoked, "gone"), codes.PermissionDenied},
		"dial failure":   {&url.Error{Op: "Get", URL: "https://x", Err: errors.New("dial timeout")}, codes.Unavailable},
	}
	for name, c := range cases {
		err := bulkInterrupted(context.Background(), wh.logger, "c", "delete", 5, 3, c.stopped)
		assert.Equal(t, c.code, status.Code(err), name)
	}
}

func TestRunBulk_EndNotCalledAfterCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	release := make(chan struct{})
	ended := 0
	done := make(chan struct{})
	go func() {
		defer close(done)
		runBulk(ctx, []string{"a"}, 1,
			func(context.Context, string) (struct{}, error) {
				<-release
				return struct{}{}, context.Canceled
			},
			bulkHooks[struct{}]{begin: func(string) {}, end: func(string, struct{}, error) { ended++ }})
	}()
	cancel()
	close(release)
	<-done
	assert.Zero(t, ended, "a target cut short by the caller's cancel is not reported")
}

func TestBulkLimits_DefaultsAndSetter(t *testing.T) {
	var zero bulkLimits
	assert.Equal(t, 4, zero.workerCount())
	assert.Equal(t, float32(30), zero.rateLimiter().QPS())

	h := &OperationHandler{}
	h.SetBulkActionLimits(config.BulkActionConfig{Workers: 7, QPS: 3, Burst: 3})
	assert.Equal(t, 7, h.bulk.workerCount())
	assert.Equal(t, float32(3), h.bulk.rateLimiter().QPS())
}

func TestBulkInterrupted(t *testing.T) {
	wh := createTestWorkloadHandler(t)
	require.NoError(t, bulkInterrupted(context.Background(), wh.logger, "c", "scale", 3, 0, nil))

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := bulkInterrupted(ctx, wh.logger, "c", "scale", 3, 2, nil)
	assert.Equal(t, codes.Canceled, status.Code(err))

	// The caller's cancel wins over a cluster failure seen meanwhile.
	err = bulkInterrupted(ctx, wh.logger, "c", "scale", 3, 2, apierrors.NewUnauthorized("x"))
	assert.Equal(t, codes.Canceled, status.Code(err))
}
