// Package operations provides unit tests for workload operations.
package operations

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic/fake"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/kubernetes"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// createTestWorkloadHandler creates a WorkloadHandler for testing
func createTestWorkloadHandler(t *testing.T) *WorkloadHandler {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  logpkg.LevelInfo,
		Format: "text",
		Output: "stdout",
	})
	require.NoError(t, err)

	clusterManager := &kubernetes.ClusterManager{}
	handler := &OperationHandler{
		clusterManager: clusterManager,
		logger:         logger,
	}

	return NewWorkloadHandler(handler, logger, nil)
}

// mockStream is a simple mock for ActionService_ExecuteWorkloadActionServer
type mockStream struct {
	ctx context.Context
}

func (m *mockStream) Send(*pbv1.WorkloadActionUpdate) error {
	return nil
}

func (m *mockStream) Context() context.Context {
	if m.ctx == nil {
		return context.Background()
	}
	return m.ctx
}

func (m *mockStream) SendMsg(interface{}) error {
	return nil
}

func (m *mockStream) RecvMsg(interface{}) error {
	return nil
}

func (m *mockStream) SetHeader(metadata.MD) error {
	return nil
}

func (m *mockStream) SendHeader(metadata.MD) error {
	return nil
}

func (m *mockStream) SetTrailer(metadata.MD) {
}

// TestNewWorkloadHandler tests WorkloadHandler creation
func TestNewWorkloadHandler(t *testing.T) {
	wh := createTestWorkloadHandler(t)
	assert.NotNil(t, wh)
	assert.NotNil(t, wh.handler)
	assert.NotNil(t, wh.logger)
	assert.NotNil(t, wh.clusterManager)
}

// TestGetWorkloadGVR tests GVR mapping for workload types
func TestGetWorkloadGVR(t *testing.T) {
	wh := createTestWorkloadHandler(t)

	tests := []struct {
		name         string
		workloadType pbv1.WorkloadType
		expectedGVR  string
		wantError    bool
	}{
		{
			name:         "Deployment",
			workloadType: pbv1.WorkloadType_DEPLOYMENT,
			expectedGVR:  "apps/v1, Resource=deployments",
			wantError:    false,
		},
		{
			name:         "StatefulSet",
			workloadType: pbv1.WorkloadType_STATEFULSET,
			expectedGVR:  "apps/v1, Resource=statefulsets",
			wantError:    false,
		},
		{
			name:         "DaemonSet",
			workloadType: pbv1.WorkloadType_DAEMONSET,
			expectedGVR:  "apps/v1, Resource=daemonsets",
			wantError:    false,
		},
		{
			name:         "ReplicaSet",
			workloadType: pbv1.WorkloadType_REPLICASET,
			expectedGVR:  "apps/v1, Resource=replicasets",
			wantError:    false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gvr, err := wh.getWorkloadGVR(tt.workloadType)

			if tt.wantError {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
				assert.Equal(t, tt.expectedGVR, gvr.String())
			}
		})
	}
}

// TestValidateRequest tests request validation
func TestValidateRequest(t *testing.T) {
	wh := createTestWorkloadHandler(t)

	tests := []struct {
		name      string
		req       *pbv1.WorkloadActionRequest
		wantError bool
		errorCode codes.Code
	}{
		{
			name: "Valid request with label selector",
			req: &pbv1.WorkloadActionRequest{
				ClusterId:    "test-cluster",
				Namespace:    "default",
				WorkloadType: pbv1.WorkloadType_DEPLOYMENT,
				Action:       pbv1.WorkloadActionType_SCALE,
				TargetSelector: &pbv1.WorkloadActionRequest_LabelSelector{
					LabelSelector: "app=test",
				},
			},
			wantError: false,
		},
		{
			name: "Valid request with names",
			req: &pbv1.WorkloadActionRequest{
				ClusterId:    "test-cluster",
				Namespace:    "default",
				WorkloadType: pbv1.WorkloadType_DEPLOYMENT,
				Action:       pbv1.WorkloadActionType_SCALE,
				TargetSelector: &pbv1.WorkloadActionRequest_Names{
					Names: &pbv1.ResourceNameList{
						Names: []string{"deploy1", "deploy2"},
					},
				},
			},
			wantError: false,
		},
		{
			name: "Missing cluster_id",
			req: &pbv1.WorkloadActionRequest{
				Namespace:    "default",
				WorkloadType: pbv1.WorkloadType_DEPLOYMENT,
				Action:       pbv1.WorkloadActionType_SCALE,
				TargetSelector: &pbv1.WorkloadActionRequest_LabelSelector{
					LabelSelector: "app=test",
				},
			},
			wantError: true,
			errorCode: codes.InvalidArgument,
		},
		{
			name: "Missing namespace",
			req: &pbv1.WorkloadActionRequest{
				ClusterId:    "test-cluster",
				WorkloadType: pbv1.WorkloadType_DEPLOYMENT,
				Action:       pbv1.WorkloadActionType_SCALE,
				TargetSelector: &pbv1.WorkloadActionRequest_LabelSelector{
					LabelSelector: "app=test",
				},
			},
			wantError: true,
			errorCode: codes.InvalidArgument,
		},
		{
			name: "Missing target selector",
			req: &pbv1.WorkloadActionRequest{
				ClusterId:    "test-cluster",
				Namespace:    "default",
				WorkloadType: pbv1.WorkloadType_DEPLOYMENT,
				Action:       pbv1.WorkloadActionType_SCALE,
			},
			wantError: true,
			errorCode: codes.InvalidArgument,
		},
		{
			name: "Empty names list",
			req: &pbv1.WorkloadActionRequest{
				ClusterId:    "test-cluster",
				Namespace:    "default",
				WorkloadType: pbv1.WorkloadType_DEPLOYMENT,
				Action:       pbv1.WorkloadActionType_SCALE,
				TargetSelector: &pbv1.WorkloadActionRequest_Names{
					Names: &pbv1.ResourceNameList{
						Names: []string{},
					},
				},
			},
			wantError: true,
			errorCode: codes.InvalidArgument,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := wh.validateRequest(tt.req)

			if tt.wantError {
				assert.Error(t, err)
				st, ok := status.FromError(err)
				assert.True(t, ok)
				assert.Equal(t, tt.errorCode, st.Code())
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

// TestGetTargetWorkloads tests workload selection with different selectors
func TestGetTargetWorkloads(t *testing.T) {
	wh := createTestWorkloadHandler(t)

	// Create fake dynamic client with test deployments
	scheme := runtime.NewScheme()

	deploy1 := &unstructured.Unstructured{
		Object: map[string]interface{}{
			"apiVersion": "apps/v1",
			"kind":       "Deployment",
			"metadata": map[string]interface{}{
				"name":      "deploy1",
				"namespace": "default",
				"labels": map[string]interface{}{
					"app": "test",
				},
			},
		},
	}

	deploy2 := &unstructured.Unstructured{
		Object: map[string]interface{}{
			"apiVersion": "apps/v1",
			"kind":       "Deployment",
			"metadata": map[string]interface{}{
				"name":      "deploy2",
				"namespace": "default",
				"labels": map[string]interface{}{
					"app": "test",
				},
			},
		},
	}

	client := fake.NewSimpleDynamicClient(scheme, deploy1, deploy2)

	gvr, err := wh.getWorkloadGVR(pbv1.WorkloadType_DEPLOYMENT)
	require.NoError(t, err)

	tests := []struct {
		name          string
		req           *pbv1.WorkloadActionRequest
		expectedNames []string
		wantError     bool
	}{
		{
			name: "Label selector - matches 2 deployments",
			req: &pbv1.WorkloadActionRequest{
				TargetSelector: &pbv1.WorkloadActionRequest_LabelSelector{
					LabelSelector: "app=test",
				},
			},
			expectedNames: []string{"deploy1", "deploy2"},
			wantError:     false,
		},
		{
			name: "Names selector - existing deployment",
			req: &pbv1.WorkloadActionRequest{
				TargetSelector: &pbv1.WorkloadActionRequest_Names{
					Names: &pbv1.ResourceNameList{
						Names: []string{"deploy1"},
					},
				},
			},
			expectedNames: []string{"deploy1"},
			wantError:     false,
		},
		{
			name: "Names selector - non-existing deployment kept (fails when its turn comes)",
			req: &pbv1.WorkloadActionRequest{
				TargetSelector: &pbv1.WorkloadActionRequest_Names{
					Names: &pbv1.ResourceNameList{
						Names: []string{"deploy1", "non-existing"},
					},
				},
			},
			expectedNames: []string{"deploy1", "non-existing"},
			wantError:     false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			names, err := wh.getTargetWorkloads(ctx, client, "default", gvr, tt.req)

			if tt.wantError {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
				assert.ElementsMatch(t, tt.expectedNames, names)
			}
		})
	}
}

// TestGetTargetWorkloads_NamesSendNoRequest: named workloads are taken as
// given; checking each first held back the first progress update by one
// request per name.
func TestGetTargetWorkloads_NamesSendNoRequest(t *testing.T) {
	wh := createTestWorkloadHandler(t)
	gvr, err := wh.getWorkloadGVR(pbv1.WorkloadType_DEPLOYMENT)
	require.NoError(t, err)
	client := fake.NewSimpleDynamicClient(runtime.NewScheme())
	names, err := wh.getTargetWorkloads(context.Background(), client, "default", gvr, &pbv1.WorkloadActionRequest{
		TargetSelector: &pbv1.WorkloadActionRequest_Names{
			Names: &pbv1.ResourceNameList{Names: []string{"a", "b", "c"}},
		},
	})
	require.NoError(t, err)
	assert.Equal(t, []string{"a", "b", "c"}, names)
	assert.Empty(t, client.Actions())
}

// A denied or unreachable workload used to fail the per-name check before
// the first one started. Now it is the workload's own error: a 403 fails that
// workload alone, while an unreachable cluster stops the operation with its
// status (Unavailable, not "all workloads failed").
func TestRunWorkloadMutations_ClusterFailureStopsDenialDoesNot(t *testing.T) {
	deployments := schema.GroupResource{Group: "apps", Resource: "deployments"}
	for _, tt := range []struct {
		name        string
		err         error
		wantStopped bool
		code        codes.Code
	}{
		{name: "forbidden", err: apierrors.NewForbidden(deployments, "w", errors.New("denied"))},
		{name: "not found", err: apierrors.NewNotFound(deployments, "w")},
		{
			name:        "tunnel dial failure",
			err:         &url.Error{Op: "Get", URL: "https://r-1.tunnel.svc:443", Err: errors.New("dial remote cluster through tunnel: dial timeout")},
			wantStopped: true,
			code:        codes.Unavailable,
		},
		// An answer of the server, overloaded or not, concerns its target only.
		{name: "server overloaded", err: apierrors.NewTooManyRequests("slow down", 1)},
		{name: "credential rejected", err: apierrors.NewUnauthorized("token expired"), wantStopped: true, code: codes.FailedPrecondition},
	} {
		t.Run(tt.name, func(t *testing.T) {
			wh := createTestWorkloadHandler(t)
			wh.handler.bulk.Workers = 1 // one at a time, so a stop leaves the rest unstarted
			names := []string{"w1", "w2", "w3", "w4"}
			result := wh.runWorkloadMutations(context.Background(), &mockWorkloadActionStream{}, "prod", names,
				wh.newMetricsRecorder(&pbv1.WorkloadActionRequest{}, "restart"), workloadMutation{
					apply:          func(context.Context, string) (int32, error) { return 0, tt.err },
					failureMessage: "Failed",
					failureMetric:  "failed",
					successLog:     func(string, int32) {},
				})
			if !tt.wantStopped {
				require.NoError(t, result.stopped)
				assert.Equal(t, 4, result.failed)
				assert.Zero(t, result.notStarted)
				return
			}
			require.Error(t, result.stopped)
			assert.Equal(t, 1, result.failed)
			assert.Equal(t, 3, result.notStarted)
			err := bulkInterrupted(context.Background(), wh.logger, "prod", "restart", len(names),
				result.notStarted, result.stopped)
			assert.Equal(t, tt.code, status.Code(err))
		})
	}
}

func TestTargetWorkloadsError_Codes(t *testing.T) {
	deployments := schema.GroupResource{Group: "apps", Resource: "deployments"}
	tunnel := &url.Error{Op: "Get", URL: "https://r-1.tunnel.svc:443", Err: errors.New("dial remote cluster through tunnel: dial timeout")}
	for _, tt := range []struct {
		name string
		err  error
		want codes.Code
	}{
		{name: "forbidden", err: apierrors.NewForbidden(deployments, "d", errors.New("denied")), want: codes.PermissionDenied},
		{name: "unauthorized (a cluster 401 is neither sign-out nor missing RBAC)", err: apierrors.NewUnauthorized("expired"), want: codes.FailedPrecondition},
		{name: "not found", err: apierrors.NewNotFound(deployments, "d"), want: codes.NotFound},
		{name: "service unavailable", err: apierrors.NewServiceUnavailable("busy"), want: codes.Unavailable},
		{name: "transport", err: tunnel, want: codes.Unavailable},
		{name: "wrapped transport", err: fmt.Errorf("verify workload default/d: %w", tunnel), want: codes.Unavailable},
		{name: "canceled", err: fmt.Errorf("verify: %w", context.Canceled), want: codes.Canceled},
		{name: "deadline", err: context.DeadlineExceeded, want: codes.DeadlineExceeded},
		{name: "unknown", err: errors.New("boom"), want: codes.Internal},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := targetWorkloadsError(tt.err, "prod")
			assert.Equal(t, tt.want, status.Code(got))
			assert.Contains(t, status.Convert(got).Message(), "failed to get target workloads")
		})
	}
}

// TestExecute_ActionRouting tests routing to appropriate handlers
func TestExecute_ActionRouting(t *testing.T) {
	wh := createTestWorkloadHandler(t)

	tests := []struct {
		name      string
		action    pbv1.WorkloadActionType
		params    *pbv1.WorkloadActionRequest
		wantError bool
		errorCode codes.Code
	}{
		{
			name:   "SCALE action - needs params",
			action: pbv1.WorkloadActionType_SCALE,
			params: &pbv1.WorkloadActionRequest{
				Params: &pbv1.WorkloadActionRequest_Scale{
					Scale: &pbv1.ScaleParams{Replicas: 3},
				},
			},
			wantError: true, // Will error due to missing client, but routes correctly
			errorCode: codes.Internal,
		},
		{
			name:      "RESTART action - needs valid cluster",
			action:    pbv1.WorkloadActionType_RESTART,
			wantError: true,
			errorCode: codes.Internal, // Fails on cluster lookup
		},
		{
			name:      "SET_IMAGE action - needs params",
			action:    pbv1.WorkloadActionType_SET_IMAGE,
			wantError: true,
			errorCode: codes.InvalidArgument, // Missing image params
		},
		{
			name:   "SET_ENV action - needs params",
			action: pbv1.WorkloadActionType_SET_ENV,
			params: &pbv1.WorkloadActionRequest{
				Params: &pbv1.WorkloadActionRequest_Env{
					Env: &pbv1.SetEnvParams{
						ContainerName: "nginx",
						EnvVars: []*pbv1.EnvVar{
							{Name: "TEST", Value: "value"},
						},
					},
				},
			},
			wantError: true, // Will error due to nil stream, but validates params
			errorCode: codes.Internal,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := &pbv1.WorkloadActionRequest{
				ClusterId:    "test-cluster",
				Namespace:    "default",
				WorkloadType: pbv1.WorkloadType_DEPLOYMENT,
				Action:       tt.action,
				TargetSelector: &pbv1.WorkloadActionRequest_LabelSelector{
					LabelSelector: "app=test",
				},
			}

			// Add params if specified
			if tt.params != nil {
				req.Params = tt.params.Params
			}

			// Create mock stream
			stream := &mockStream{ctx: context.Background()}
			err := wh.Execute(req, stream)

			if tt.wantError {
				assert.Error(t, err)
				st, ok := status.FromError(err)
				assert.True(t, ok)
				assert.Equal(t, tt.errorCode, st.Code())
			} else {
				assert.NoError(t, err)
			}
		})
	}
}
