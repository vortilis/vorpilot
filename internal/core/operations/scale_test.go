// Package operations provides unit tests for SCALE operation.
package operations

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	autoscalingv1 "k8s.io/api/autoscaling/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	typedfake "k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

// mockWorkloadActionStream is a mock stream for testing
type mockWorkloadActionStream struct {
	updates []*pbv1.WorkloadActionUpdate
	ctx     context.Context
}

func (m *mockWorkloadActionStream) Send(update *pbv1.WorkloadActionUpdate) error {
	m.updates = append(m.updates, update)
	return nil
}

func (m *mockWorkloadActionStream) Context() context.Context {
	if m.ctx == nil {
		return context.Background()
	}
	return m.ctx
}

// Stub methods to satisfy grpc.ServerStream interface
func (m *mockWorkloadActionStream) SetHeader(metadata.MD) error  { return nil }
func (m *mockWorkloadActionStream) SendHeader(metadata.MD) error { return nil }
func (m *mockWorkloadActionStream) SetTrailer(metadata.MD)       {}
func (m *mockWorkloadActionStream) SendMsg(msg interface{}) error {
	return m.Send(msg.(*pbv1.WorkloadActionUpdate))
}
func (m *mockWorkloadActionStream) RecvMsg(msg interface{}) error {
	return nil
}

// TestExecuteScale_ValidationErrors tests validation errors in executeScale
func TestExecuteScale_ValidationErrors(t *testing.T) {
	wh := createTestWorkloadHandler(t)

	tests := []struct {
		name      string
		req       *pbv1.WorkloadActionRequest
		wantError bool
		errorCode codes.Code
		errorMsg  string
	}{
		{
			name: "Missing scale params",
			req: &pbv1.WorkloadActionRequest{
				ClusterId:    "test-cluster",
				Namespace:    "default",
				WorkloadType: pbv1.WorkloadType_DEPLOYMENT,
				Action:       pbv1.WorkloadActionType_SCALE,
				TargetSelector: &pbv1.WorkloadActionRequest_LabelSelector{
					LabelSelector: "app=test",
				},
				// Missing Params
			},
			wantError: true,
			errorCode: codes.InvalidArgument,
			errorMsg:  "scale params required",
		},
		{
			name: "Negative replicas",
			req: &pbv1.WorkloadActionRequest{
				ClusterId:    "test-cluster",
				Namespace:    "default",
				WorkloadType: pbv1.WorkloadType_DEPLOYMENT,
				Action:       pbv1.WorkloadActionType_SCALE,
				TargetSelector: &pbv1.WorkloadActionRequest_LabelSelector{
					LabelSelector: "app=test",
				},
				Params: &pbv1.WorkloadActionRequest_Scale{
					Scale: &pbv1.ScaleParams{
						Replicas: -1,
					},
				},
			},
			wantError: true,
			errorCode: codes.InvalidArgument,
			errorMsg:  "replicas must be >= 0",
		},
		{
			name: "DaemonSet scale attempt",
			req: &pbv1.WorkloadActionRequest{
				ClusterId:    "test-cluster",
				Namespace:    "default",
				WorkloadType: pbv1.WorkloadType_DAEMONSET,
				Action:       pbv1.WorkloadActionType_SCALE,
				TargetSelector: &pbv1.WorkloadActionRequest_LabelSelector{
					LabelSelector: "app=test",
				},
				Params: &pbv1.WorkloadActionRequest_Scale{
					Scale: &pbv1.ScaleParams{
						Replicas: 3,
					},
				},
			},
			wantError: true,
			errorCode: codes.InvalidArgument,
			errorMsg:  "DaemonSet does not support SCALE",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stream := &mockWorkloadActionStream{}
			err := wh.executeScale(tt.req, stream)

			if tt.wantError {
				assert.Error(t, err)
				st, ok := status.FromError(err)
				assert.True(t, ok)
				assert.Equal(t, tt.errorCode, st.Code())
				assert.Contains(t, err.Error(), tt.errorMsg)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

// scaleFake answers the Scale subresource of Deployments: existing names have
// status.replicas 5, any other name is NotFound. It records every action.
func scaleFake(existing ...string) *typedfake.Clientset {
	cs := typedfake.NewClientset()
	known := map[string]bool{}
	for _, name := range existing {
		known[name] = true
	}
	scaleOf := func(name string, replicas int32) *autoscalingv1.Scale {
		return &autoscalingv1.Scale{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"},
			Spec:       autoscalingv1.ScaleSpec{Replicas: replicas},
			Status:     autoscalingv1.ScaleStatus{Replicas: 5},
		}
	}
	notFound := func(name string) error {
		return apierrors.NewNotFound(schema.GroupResource{Group: "apps", Resource: "deployments"}, name)
	}
	cs.PrependReactor("get", "deployments", func(a k8stesting.Action) (bool, runtime.Object, error) {
		name := a.(k8stesting.GetAction).GetName()
		if !known[name] {
			return true, nil, notFound(name)
		}
		return true, scaleOf(name, 5), nil
	})
	cs.PrependReactor("update", "deployments", func(a k8stesting.Action) (bool, runtime.Object, error) {
		s := a.(k8stesting.UpdateAction).GetObject().(*autoscalingv1.Scale)
		return true, scaleOf(s.Name, s.Spec.Replicas), nil
	})
	return cs
}

// TestScaleWorkload_TwoRequestsAndReportedReplicas: a scale is a read and an
// update of the Scale subresource and nothing else, and the replicas come from
// the update's answer.
func TestScaleWorkload_TwoRequestsAndReportedReplicas(t *testing.T) {
	wh := createTestWorkloadHandler(t)
	cs := scaleFake("web")

	replicas, err := wh.scaleWorkload(context.Background(), cs, "default", pbv1.WorkloadType_DEPLOYMENT, "web", 0)
	require.NoError(t, err)
	assert.Equal(t, int32(5), replicas)

	actions := cs.Actions()
	require.Len(t, actions, 2)
	assert.Equal(t, "get", actions[0].GetVerb())
	assert.Equal(t, "scale", actions[0].GetSubresource())
	assert.Equal(t, "update", actions[1].GetVerb())
	assert.Equal(t, "scale", actions[1].GetSubresource())
	assert.Equal(t, int32(0), actions[1].(k8stesting.UpdateAction).GetObject().(*autoscalingv1.Scale).Spec.Replicas)
}

// TestScaleWorkload_MissingIsNotFound: a name that no longer exists fails on
// its own with the API's NotFound.
func TestScaleWorkload_MissingIsNotFound(t *testing.T) {
	wh := createTestWorkloadHandler(t)
	_, err := wh.scaleWorkload(context.Background(), scaleFake(), "default", pbv1.WorkloadType_DEPLOYMENT, "gone", 1)
	require.Error(t, err)
	assert.True(t, apierrors.IsNotFound(err))
	assert.Contains(t, err.Error(), "not found")
}

// TestRunWorkloadMutations_StreamsEveryTargetAndKeepsGoing: every workload
// gets PENDING, IN_PROGRESS and a result; a missing one fails alone, the
// others succeed with the replicas their update reported.
func TestRunWorkloadMutations_StreamsEveryTargetAndKeepsGoing(t *testing.T) {
	wh := createTestWorkloadHandler(t)
	cs := scaleFake("a", "c", "d")
	stream := &mockWorkloadActionStream{}

	result := wh.runWorkloadMutations(context.Background(), stream, "dev", []string{"a", "b", "c", "d"},
		wh.newMetricsRecorder(&pbv1.WorkloadActionRequest{}, "scale"), workloadMutation{
			apply: func(ctx context.Context, name string) (int32, error) {
				return wh.scaleWorkload(ctx, cs, "default", pbv1.WorkloadType_DEPLOYMENT, name, 2)
			},
			targetReplicas: 2,
			failureMessage: "Failed to scale workload",
			failureMetric:  "scale_failed",
			successLog:     func(string, int32) {},
		})

	assert.Equal(t, 3, result.successful)
	assert.Equal(t, 1, result.failed)
	assert.Equal(t, []string{"b"}, result.failedTargets)
	assert.Zero(t, result.notStarted)
	assert.NoError(t, result.stopped)

	final := map[string]*pbv1.WorkloadStatusUpdate{}
	counts := map[string]int{}
	for _, u := range stream.updates {
		s := u.GetWorkloadStatus()
		require.NotNil(t, s)
		counts[s.WorkloadName]++
		final[s.WorkloadName] = s
	}
	for _, name := range []string{"a", "b", "c", "d"} {
		assert.Equal(t, 3, counts[name], name)
	}
	assert.Equal(t, pbv1.WorkloadStatusUpdate_FAILED, final["b"].Status)
	assert.Contains(t, final["b"].ErrorMessage, "not found")
	assert.Equal(t, pbv1.WorkloadStatusUpdate_SUCCESS, final["a"].Status)
	assert.Equal(t, int32(5), final["a"].CurrentReplicas)
	assert.Equal(t, int32(2), final["a"].TargetReplicas)
}

// TestSendWorkloadUpdate tests sending workload status updates
func TestSendWorkloadUpdate(t *testing.T) {
	wh := createTestWorkloadHandler(t)

	tests := []struct {
		name            string
		workloadName    string
		status          pbv1.WorkloadStatusUpdate_Status
		currentReplicas int32
		targetReplicas  int32
		errorMsg        string
	}{
		{
			name:            "PENDING status",
			workloadName:    "deploy1",
			status:          pbv1.WorkloadStatusUpdate_PENDING,
			currentReplicas: 0,
			targetReplicas:  5,
			errorMsg:        "",
		},
		{
			name:            "IN_PROGRESS status",
			workloadName:    "deploy1",
			status:          pbv1.WorkloadStatusUpdate_IN_PROGRESS,
			currentReplicas: 0,
			targetReplicas:  5,
			errorMsg:        "",
		},
		{
			name:            "SUCCESS status",
			workloadName:    "deploy1",
			status:          pbv1.WorkloadStatusUpdate_SUCCESS,
			currentReplicas: 5,
			targetReplicas:  5,
			errorMsg:        "",
		},
		{
			name:            "FAILED status with error",
			workloadName:    "deploy1",
			status:          pbv1.WorkloadStatusUpdate_FAILED,
			currentReplicas: 0,
			targetReplicas:  5,
			errorMsg:        "deployment not found",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stream := &mockWorkloadActionStream{}
			err := wh.sendWorkloadUpdate(stream, tt.workloadName, tt.status,
				tt.currentReplicas, tt.targetReplicas, tt.errorMsg)

			assert.NoError(t, err)
			assert.Len(t, stream.updates, 1)

			update := stream.updates[0]
			workloadStatus := update.GetWorkloadStatus()
			require.NotNil(t, workloadStatus)

			assert.Equal(t, tt.workloadName, workloadStatus.WorkloadName)
			assert.Equal(t, tt.status, workloadStatus.Status)
			assert.Equal(t, tt.currentReplicas, workloadStatus.CurrentReplicas)
			assert.Equal(t, tt.targetReplicas, workloadStatus.TargetReplicas)
			assert.Equal(t, tt.errorMsg, workloadStatus.ErrorMessage)
			assert.NotNil(t, workloadStatus.Timestamp)
		})
	}
}

// TestExecuteScale_NoWorkloads tests handling when no workloads match selector
func TestExecuteScale_NoWorkloads(t *testing.T) {
	// Create minimal handler for this test
	// Note: This test will fail because we can't easily mock GetDynamicClient
	// In a real scenario, we'd use dependency injection for better testability
	t.Skip("Skipping test that requires full Kubernetes client setup")
}

// TestExecuteScale_ValidParams tests that valid scale params are accepted
func TestExecuteScale_ValidParams(t *testing.T) {
	wh := createTestWorkloadHandler(t)

	tests := []struct {
		name     string
		replicas int32
		wantErr  bool
	}{
		{
			name:     "Scale to 0 (shutdown)",
			replicas: 0,
			wantErr:  false, // Will fail later due to missing client, but params are valid
		},
		{
			name:     "Scale to 1",
			replicas: 1,
			wantErr:  false,
		},
		{
			name:     "Scale to 10",
			replicas: 10,
			wantErr:  false,
		},
		{
			name:     "Scale to 100",
			replicas: 100,
			wantErr:  false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := &pbv1.WorkloadActionRequest{
				ClusterId:    "test-cluster",
				Namespace:    "default",
				WorkloadType: pbv1.WorkloadType_DEPLOYMENT,
				Action:       pbv1.WorkloadActionType_SCALE,
				TargetSelector: &pbv1.WorkloadActionRequest_LabelSelector{
					LabelSelector: "app=test",
				},
				Params: &pbv1.WorkloadActionRequest_Scale{
					Scale: &pbv1.ScaleParams{
						Replicas: tt.replicas,
					},
				},
			}

			stream := &mockWorkloadActionStream{}
			err := wh.executeScale(req, stream)

			// Will error due to missing client, but not due to invalid params
			if err != nil {
				st, ok := status.FromError(err)
				assert.True(t, ok)
				// Should NOT be InvalidArgument if params are valid
				assert.NotEqual(t, codes.InvalidArgument, st.Code())
			}
		})
	}
}

// TestExecuteScale_WorkloadTypes tests supported workload types
func TestExecuteScale_WorkloadTypes(t *testing.T) {
	wh := createTestWorkloadHandler(t)

	tests := []struct {
		name         string
		workloadType pbv1.WorkloadType
		shouldFail   bool
		errorMsg     string
	}{
		{
			name:         "Deployment - supported",
			workloadType: pbv1.WorkloadType_DEPLOYMENT,
			shouldFail:   false,
		},
		{
			name:         "StatefulSet - supported",
			workloadType: pbv1.WorkloadType_STATEFULSET,
			shouldFail:   false,
		},
		{
			name:         "ReplicaSet - supported",
			workloadType: pbv1.WorkloadType_REPLICASET,
			shouldFail:   false,
		},
		{
			name:         "DaemonSet - not supported",
			workloadType: pbv1.WorkloadType_DAEMONSET,
			shouldFail:   true,
			errorMsg:     "DaemonSet does not support SCALE",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := &pbv1.WorkloadActionRequest{
				ClusterId:    "test-cluster",
				Namespace:    "default",
				WorkloadType: tt.workloadType,
				Action:       pbv1.WorkloadActionType_SCALE,
				TargetSelector: &pbv1.WorkloadActionRequest_LabelSelector{
					LabelSelector: "app=test",
				},
				Params: &pbv1.WorkloadActionRequest_Scale{
					Scale: &pbv1.ScaleParams{
						Replicas: 3,
					},
				},
			}

			stream := &mockWorkloadActionStream{}
			err := wh.executeScale(req, stream)

			if tt.shouldFail {
				assert.Error(t, err)
				assert.Contains(t, err.Error(), tt.errorMsg)
			} else {
				// Will error due to missing client, but workload type is valid
				if err != nil {
					assert.NotContains(t, err.Error(), "does not support SCALE")
				}
			}
		})
	}
}
