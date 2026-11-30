// Package service provides unit tests for ExecuteWorkloadAction.
package service

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// createTestActionService creates an ActionService for testing
func createTestActionService(t *testing.T) *ActionService {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  logpkg.LevelInfo,
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}

	return NewActionService(nil, nil, nil, nil, nil, nil, nil, nil, logger)
}

// TestValidateWorkloadActionRequest tests validation of WorkloadActionRequest
func TestValidateWorkloadActionRequest(t *testing.T) {
	s := createTestActionService(t)

	tests := []struct {
		name      string
		req       *pbv1.WorkloadActionRequest
		wantError bool
		errorCode codes.Code
		errorMsg  string
	}{
		// Basic validation
		{
			name: "Valid SCALE request with label selector",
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
						Replicas: 3,
					},
				},
			},
			wantError: false,
		},
		{
			name: "Valid SCALE request with names",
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
				Params: &pbv1.WorkloadActionRequest_Scale{
					Scale: &pbv1.ScaleParams{
						Replicas: 5,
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
				Params: &pbv1.WorkloadActionRequest_Scale{
					Scale: &pbv1.ScaleParams{Replicas: 3},
				},
			},
			wantError: true,
			errorCode: codes.InvalidArgument,
			errorMsg:  "cluster_id is required",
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
				Params: &pbv1.WorkloadActionRequest_Scale{
					Scale: &pbv1.ScaleParams{Replicas: 3},
				},
			},
			wantError: true,
			errorCode: codes.InvalidArgument,
			errorMsg:  "namespace is required",
		},
		{
			name: "Missing target selector",
			req: &pbv1.WorkloadActionRequest{
				ClusterId:    "test-cluster",
				Namespace:    "default",
				WorkloadType: pbv1.WorkloadType_DEPLOYMENT,
				Action:       pbv1.WorkloadActionType_SCALE,
				Params: &pbv1.WorkloadActionRequest_Scale{
					Scale: &pbv1.ScaleParams{Replicas: 3},
				},
			},
			wantError: true,
			errorCode: codes.InvalidArgument,
			errorMsg:  "target selector required",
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
				Params: &pbv1.WorkloadActionRequest_Scale{
					Scale: &pbv1.ScaleParams{Replicas: 3},
				},
			},
			wantError: true,
			errorCode: codes.InvalidArgument,
			errorMsg:  "names list cannot be empty",
		},

		// SCALE-specific validation
		{
			name: "SCALE - missing params",
			req: &pbv1.WorkloadActionRequest{
				ClusterId:    "test-cluster",
				Namespace:    "default",
				WorkloadType: pbv1.WorkloadType_DEPLOYMENT,
				Action:       pbv1.WorkloadActionType_SCALE,
				TargetSelector: &pbv1.WorkloadActionRequest_LabelSelector{
					LabelSelector: "app=test",
				},
			},
			wantError: true,
			errorCode: codes.InvalidArgument,
			errorMsg:  "scale params required",
		},
		{
			name: "SCALE - negative replicas",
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
			name: "SCALE - zero replicas (valid shutdown)",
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
						Replicas: 0,
					},
				},
			},
			wantError: false,
		},

		// RESTART validation (Week 2)
		{
			name: "RESTART - no params required",
			req: &pbv1.WorkloadActionRequest{
				ClusterId:    "test-cluster",
				Namespace:    "default",
				WorkloadType: pbv1.WorkloadType_DEPLOYMENT,
				Action:       pbv1.WorkloadActionType_RESTART,
				TargetSelector: &pbv1.WorkloadActionRequest_LabelSelector{
					LabelSelector: "app=test",
				},
			},
			wantError: false,
		},

		// SET_IMAGE validation (Week 3)
		{
			name: "SET_IMAGE - valid params",
			req: &pbv1.WorkloadActionRequest{
				ClusterId:    "test-cluster",
				Namespace:    "default",
				WorkloadType: pbv1.WorkloadType_DEPLOYMENT,
				Action:       pbv1.WorkloadActionType_SET_IMAGE,
				TargetSelector: &pbv1.WorkloadActionRequest_LabelSelector{
					LabelSelector: "app=test",
				},
				Params: &pbv1.WorkloadActionRequest_Image{
					Image: &pbv1.SetImageParams{
						ContainerName: "nginx",
						Image:         "nginx:1.21",
					},
				},
			},
			wantError: false,
		},
		{
			name: "SET_IMAGE - missing params",
			req: &pbv1.WorkloadActionRequest{
				ClusterId:    "test-cluster",
				Namespace:    "default",
				WorkloadType: pbv1.WorkloadType_DEPLOYMENT,
				Action:       pbv1.WorkloadActionType_SET_IMAGE,
				TargetSelector: &pbv1.WorkloadActionRequest_LabelSelector{
					LabelSelector: "app=test",
				},
			},
			wantError: true,
			errorCode: codes.InvalidArgument,
			errorMsg:  "image params required",
		},
		{
			name: "SET_IMAGE - missing container_name",
			req: &pbv1.WorkloadActionRequest{
				ClusterId:    "test-cluster",
				Namespace:    "default",
				WorkloadType: pbv1.WorkloadType_DEPLOYMENT,
				Action:       pbv1.WorkloadActionType_SET_IMAGE,
				TargetSelector: &pbv1.WorkloadActionRequest_LabelSelector{
					LabelSelector: "app=test",
				},
				Params: &pbv1.WorkloadActionRequest_Image{
					Image: &pbv1.SetImageParams{
						Image: "nginx:1.21",
					},
				},
			},
			wantError: true,
			errorCode: codes.InvalidArgument,
			errorMsg:  "container_name is required",
		},
		{
			name: "SET_IMAGE - missing image",
			req: &pbv1.WorkloadActionRequest{
				ClusterId:    "test-cluster",
				Namespace:    "default",
				WorkloadType: pbv1.WorkloadType_DEPLOYMENT,
				Action:       pbv1.WorkloadActionType_SET_IMAGE,
				TargetSelector: &pbv1.WorkloadActionRequest_LabelSelector{
					LabelSelector: "app=test",
				},
				Params: &pbv1.WorkloadActionRequest_Image{
					Image: &pbv1.SetImageParams{
						ContainerName: "nginx",
					},
				},
			},
			wantError: true,
			errorCode: codes.InvalidArgument,
			errorMsg:  "image is required",
		},

		// SET_ENV validation (Week 4)
		{
			name: "SET_ENV - valid add operation",
			req: &pbv1.WorkloadActionRequest{
				ClusterId:    "test-cluster",
				Namespace:    "default",
				WorkloadType: pbv1.WorkloadType_DEPLOYMENT,
				Action:       pbv1.WorkloadActionType_SET_ENV,
				TargetSelector: &pbv1.WorkloadActionRequest_LabelSelector{
					LabelSelector: "app=test",
				},
				Params: &pbv1.WorkloadActionRequest_Env{
					Env: &pbv1.SetEnvParams{
						ContainerName: "app",
						EnvVars: []*pbv1.EnvVar{
							{Name: "DB_HOST", Value: "localhost"},
						},
					},
				},
			},
			wantError: false,
		},
		{
			name: "SET_ENV - valid remove operation",
			req: &pbv1.WorkloadActionRequest{
				ClusterId:    "test-cluster",
				Namespace:    "default",
				WorkloadType: pbv1.WorkloadType_DEPLOYMENT,
				Action:       pbv1.WorkloadActionType_SET_ENV,
				TargetSelector: &pbv1.WorkloadActionRequest_LabelSelector{
					LabelSelector: "app=test",
				},
				Params: &pbv1.WorkloadActionRequest_Env{
					Env: &pbv1.SetEnvParams{
						ContainerName: "app",
						RemoveVars:    []string{"OLD_VAR"},
					},
				},
			},
			wantError: false,
		},
		{
			name: "SET_ENV - missing params",
			req: &pbv1.WorkloadActionRequest{
				ClusterId:    "test-cluster",
				Namespace:    "default",
				WorkloadType: pbv1.WorkloadType_DEPLOYMENT,
				Action:       pbv1.WorkloadActionType_SET_ENV,
				TargetSelector: &pbv1.WorkloadActionRequest_LabelSelector{
					LabelSelector: "app=test",
				},
			},
			wantError: true,
			errorCode: codes.InvalidArgument,
			errorMsg:  "env params required",
		},
		{
			name: "SET_ENV - missing container_name",
			req: &pbv1.WorkloadActionRequest{
				ClusterId:    "test-cluster",
				Namespace:    "default",
				WorkloadType: pbv1.WorkloadType_DEPLOYMENT,
				Action:       pbv1.WorkloadActionType_SET_ENV,
				TargetSelector: &pbv1.WorkloadActionRequest_LabelSelector{
					LabelSelector: "app=test",
				},
				Params: &pbv1.WorkloadActionRequest_Env{
					Env: &pbv1.SetEnvParams{
						EnvVars: []*pbv1.EnvVar{
							{Name: "DB_HOST", Value: "localhost"},
						},
					},
				},
			},
			wantError: true,
			errorCode: codes.InvalidArgument,
			errorMsg:  "container_name is required",
		},
		{
			name: "SET_ENV - no operations",
			req: &pbv1.WorkloadActionRequest{
				ClusterId:    "test-cluster",
				Namespace:    "default",
				WorkloadType: pbv1.WorkloadType_DEPLOYMENT,
				Action:       pbv1.WorkloadActionType_SET_ENV,
				TargetSelector: &pbv1.WorkloadActionRequest_LabelSelector{
					LabelSelector: "app=test",
				},
				Params: &pbv1.WorkloadActionRequest_Env{
					Env: &pbv1.SetEnvParams{
						ContainerName: "app",
					},
				},
			},
			wantError: true,
			errorCode: codes.InvalidArgument,
			errorMsg:  "at least one env variable operation required",
		},
		{
			name: "SUSPEND without params is valid",
			req: &pbv1.WorkloadActionRequest{
				ClusterId: "test-cluster", Namespace: "default", WorkloadType: pbv1.WorkloadType_DAEMONSET,
				Action:         pbv1.WorkloadActionType_SUSPEND,
				TargetSelector: &pbv1.WorkloadActionRequest_Names{Names: &pbv1.ResourceNameList{Names: []string{"collector"}}},
			},
		},
		{
			name: "RESUME without params is valid",
			req: &pbv1.WorkloadActionRequest{
				ClusterId: "test-cluster", Namespace: "default", WorkloadType: pbv1.WorkloadType_DEPLOYMENT,
				Action:         pbv1.WorkloadActionType_RESUME,
				TargetSelector: &pbv1.WorkloadActionRequest_Names{Names: &pbv1.ResourceNameList{Names: []string{"web"}}},
			},
		},
		{
			name: "RESUME with a negative default",
			req: &pbv1.WorkloadActionRequest{
				ClusterId: "test-cluster", Namespace: "default", WorkloadType: pbv1.WorkloadType_DEPLOYMENT,
				Action:         pbv1.WorkloadActionType_RESUME,
				TargetSelector: &pbv1.WorkloadActionRequest_Names{Names: &pbv1.ResourceNameList{Names: []string{"web"}}},
				Params:         &pbv1.WorkloadActionRequest_Resume{Resume: &pbv1.ResumeParams{DefaultReplicas: proto.Int32(-1)}},
			},
			wantError: true,
			errorCode: codes.InvalidArgument,
			errorMsg:  "default_replicas must be >= 0",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := s.validateWorkloadActionRequest(tt.req)

			if tt.wantError {
				assert.Error(t, err)
				st, ok := status.FromError(err)
				assert.True(t, ok, "Error should be a gRPC status error")
				assert.Equal(t, tt.errorCode, st.Code())
				assert.Contains(t, err.Error(), tt.errorMsg)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

// TestExecuteWorkloadAction_WithoutHandler tests behavior when handler is nil
func TestExecuteWorkloadAction_WithoutHandler(t *testing.T) {
	s := createTestActionService(t)
	s.workloadHandler = nil // Simulate handler not initialized

	req := &pbv1.WorkloadActionRequest{
		ClusterId:    "test-cluster",
		Namespace:    "default",
		WorkloadType: pbv1.WorkloadType_DEPLOYMENT,
		Action:       pbv1.WorkloadActionType_SCALE,
		TargetSelector: &pbv1.WorkloadActionRequest_LabelSelector{
			LabelSelector: "app=test",
		},
		Params: &pbv1.WorkloadActionRequest_Scale{
			Scale: &pbv1.ScaleParams{Replicas: 3},
		},
	}

	err := s.ExecuteWorkloadAction(req, nil)

	assert.Error(t, err)
	st, ok := status.FromError(err)
	assert.True(t, ok)
	assert.Equal(t, codes.Internal, st.Code())
	assert.Contains(t, err.Error(), "workload operations not available")
}
