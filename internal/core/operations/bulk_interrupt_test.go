// Package operations - bulk_interrupt_test.go: bulk delete and bulk label
// stop on a cluster failure (no target after it starts, the operation's status
// is the failure's code, no summary) and keep going past a target's own
// error.
package operations

import (
	"context"
	"errors"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	k8stesting "k8s.io/client-go/testing"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

// failingPods answers every verb on pods with err.
func failingPods(verb string, err error) *dynamicfake.FakeDynamicClient {
	client := dynamicfake.NewSimpleDynamicClient(runtime.NewScheme())
	client.PrependReactor(verb, "pods", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, err
	})
	return client
}

func oneAtATime(t *testing.T) *OperationHandler {
	h := createTestWorkloadHandler(t).handler
	h.bulk.Workers = 1 // so a stop leaves the rest unstarted
	return h
}

func acceptingStream() *MockBulkActionStream {
	stream := &MockBulkActionStream{}
	stream.On("Send", mock.Anything).Return(nil)
	return stream
}

func TestDeleteResources_ClusterFailureStops(t *testing.T) {
	h := oneAtATime(t)
	dial := &url.Error{Op: "Delete", URL: "https://x", Err: errors.New("dial timeout")}
	req := &pbv1.BulkActionRequest{ClusterId: "c", Namespace: "default", ResourceType: "pods"}
	stream := acceptingStream()

	successful, failed, _, notStarted, stopped := h.deleteResources(
		context.Background(), failingPods("delete", dial), podsGVR, req, NewProgressStreamer(stream, h.logger),
		[]string{"p1", "p2", "p3"})

	require.Error(t, stopped)
	assert.Zero(t, successful)
	assert.Equal(t, int32(1), failed)
	assert.Equal(t, 2, notStarted)
	err := bulkInterrupted(context.Background(), h.logger, "c", "delete", 3, notStarted, stopped)
	assert.Equal(t, codes.Unavailable, status.Code(err))
}

func TestDeleteResources_TargetErrorKeepsGoing(t *testing.T) {
	h := oneAtATime(t)
	denied := apierrors.NewForbidden(schema.GroupResource{Resource: "pods"}, "p", errors.New("no"))
	req := &pbv1.BulkActionRequest{ClusterId: "c", Namespace: "default", ResourceType: "pods"}

	_, failed, failedTargets, notStarted, stopped := h.deleteResources(
		context.Background(), failingPods("delete", denied), podsGVR, req, NewProgressStreamer(acceptingStream(), h.logger),
		[]string{"p1", "p2", "p3"})

	require.NoError(t, stopped)
	assert.Equal(t, int32(3), failed)
	assert.Equal(t, []string{"p1", "p2", "p3"}, failedTargets)
	assert.Zero(t, notStarted)
}

func TestLabelResources_CredentialRejectedStops(t *testing.T) {
	h := oneAtATime(t)
	req := &pbv1.BulkActionRequest{
		ClusterId: "c", Namespace: "default", ResourceType: "pods",
		LabelParams: &pbv1.LabelParams{Labels: map[string]string{"tier": "web"}},
	}

	_, failed, _, notStarted, stopped := h.labelResources(
		context.Background(), failingPods("get", apierrors.NewUnauthorized("token expired")), podsGVR, req,
		NewProgressStreamer(acceptingStream(), h.logger), labelTargets{names: []string{"p1", "p2", "p3"}})

	require.Error(t, stopped)
	assert.Equal(t, int32(1), failed)
	assert.Equal(t, 2, notStarted)
	err := bulkInterrupted(context.Background(), h.logger, "c", "label", 3, notStarted, stopped)
	assert.Equal(t, codes.FailedPrecondition, status.Code(err))
}
