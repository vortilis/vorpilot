package service

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// TestNewActionService tests service creation
func TestNewActionService(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  logpkg.LevelInfo,
		Format: "text",
		Output: "stdout",
	})
	require.NoError(t, err)

	service := NewActionService(nil, nil, nil, nil, nil, nil, nil, nil, logger)

	assert.NotNil(t, service)
	assert.NotNil(t, service.logger)
}

// A hub keeps no upload sessions, so nobody writes to its disk through this RPC.
func TestUploadFileChunk_WithoutUploadSessionsIsUnimplemented(t *testing.T) {
	service := NewActionService(nil, nil, nil, nil, nil, nil, nil, nil, visLogger(t))

	for name, req := range map[string]*pbv1.UploadChunkRequest{
		"first chunk": {Chunk: &pbv1.FileChunk{Data: []byte("x"), Metadata: &pbv1.FileMetadata{
			ClusterId: "prod", Namespace: "default", PodName: "x", DestinationPath: "/tmp/x", FileName: "x", FileSize: 1,
		}}},
		"later chunk": {SessionId: "some", Chunk: &pbv1.FileChunk{Data: []byte("x")}},
	} {
		_, err := service.UploadFileChunk(context.Background(), req)
		assert.Equal(t, codes.Unimplemented, status.Code(err), name)
	}
}

// TestGetManifest_MissingResource tests validation for missing resource identifier
func TestGetManifest_MissingResource(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  logpkg.LevelInfo,
		Format: "text",
		Output: "stdout",
	})
	require.NoError(t, err)

	service := NewActionService(nil, nil, nil, nil, nil, nil, nil, nil, logger)

	req := &pbv1.GetManifestRequest{
		Resource: nil, // Missing resource identifier
		Format:   pbv1.GetManifestRequest_YAML,
	}

	resp, err := service.GetManifest(context.Background(), req)
	assert.Nil(t, resp)
	assert.Error(t, err)
	assert.Equal(t, codes.InvalidArgument, status.Code(err))
	assert.Contains(t, err.Error(), "resource identifier is required")
}

// TestApplyManifest_Validation tests ApplyManifest validation
func TestApplyManifest_Validation(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  logpkg.LevelInfo,
		Format: "text",
		Output: "stdout",
	})
	require.NoError(t, err)

	service := NewActionService(nil, nil, nil, nil, nil, nil, nil, nil, logger)

	tests := []struct {
		name          string
		req           *pbv1.ApplyManifestRequest
		expectedError string
		expectedCode  codes.Code
	}{
		{
			name: "missing cluster_id",
			req: &pbv1.ApplyManifestRequest{
				Manifest: "apiVersion: v1\nkind: Pod\n...",
			},
			expectedError: "cluster_id is required",
			expectedCode:  codes.InvalidArgument,
		},
		{
			name: "missing manifest",
			req: &pbv1.ApplyManifestRequest{
				ClusterId: "test-cluster",
				Manifest:  "",
			},
			expectedError: "manifest is required",
			expectedCode:  codes.InvalidArgument,
		},
		{
			// A mode this build does not know is refused, never SSA.
			name: "unknown apply mode",
			req: &pbv1.ApplyManifestRequest{
				ClusterId: "test-cluster",
				Manifest:  "apiVersion: v1\nkind: Pod\n",
				Mode:      pbv1.ApplyMode(42),
			},
			expectedError: "unknown apply mode",
			expectedCode:  codes.InvalidArgument,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp, err := service.ApplyManifest(context.Background(), tt.req)
			assert.Nil(t, resp)
			assert.Error(t, err)
			assert.Equal(t, tt.expectedCode, status.Code(err))
			assert.Contains(t, err.Error(), tt.expectedError)
		})
	}
}

// TestValidateBulkActionRequest tests request validation
func TestValidateBulkActionRequest(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  logpkg.LevelInfo,
		Format: "text",
		Output: "stdout",
	})
	require.NoError(t, err)

	service := NewActionService(nil, nil, nil, nil, nil, nil, nil, nil, logger)

	tests := []struct {
		name          string
		req           *pbv1.BulkActionRequest
		expectedError string
	}{
		{
			name: "missing cluster_id",
			req: &pbv1.BulkActionRequest{
				Namespace:    "default",
				ResourceType: "pods",
				Action:       pbv1.BulkActionRequest_DELETE,
				TargetSelector: &pbv1.BulkActionRequest_LabelSelector{
					LabelSelector: "app=test",
				},
			},
			expectedError: "cluster_id is required",
		},
		{
			name: "missing resource_type",
			req: &pbv1.BulkActionRequest{
				ClusterId: "test-cluster",
				Namespace: "default",
				Action:    pbv1.BulkActionRequest_DELETE,
				TargetSelector: &pbv1.BulkActionRequest_LabelSelector{
					LabelSelector: "app=test",
				},
			},
			expectedError: "resource_type is required",
		},
		{
			name: "missing target_selector",
			req: &pbv1.BulkActionRequest{
				ClusterId:    "test-cluster",
				Namespace:    "default",
				ResourceType: "pods",
				Action:       pbv1.BulkActionRequest_DELETE,
			},
			expectedError: "target_selector is required",
		},
		{
			name: "empty names list",
			req: &pbv1.BulkActionRequest{
				ClusterId:    "test-cluster",
				Namespace:    "default",
				ResourceType: "pods",
				Action:       pbv1.BulkActionRequest_DELETE,
				TargetSelector: &pbv1.BulkActionRequest_Names{
					Names: &pbv1.ResourceNameList{
						Names: []string{},
					},
				},
			},
			expectedError: "names list cannot be empty",
		},
		{
			name: "LABEL without label_params",
			req: &pbv1.BulkActionRequest{
				ClusterId:    "test-cluster",
				Namespace:    "default",
				ResourceType: "pods",
				Action:       pbv1.BulkActionRequest_LABEL,
				TargetSelector: &pbv1.BulkActionRequest_LabelSelector{
					LabelSelector: "app=test",
				},
			},
			expectedError: "label_params is required for LABEL action",
		},
		{
			name: "LABEL with empty label_params",
			req: &pbv1.BulkActionRequest{
				ClusterId:    "test-cluster",
				Namespace:    "default",
				ResourceType: "pods",
				Action:       pbv1.BulkActionRequest_LABEL,
				TargetSelector: &pbv1.BulkActionRequest_LabelSelector{
					LabelSelector: "app=test",
				},
				LabelParams: &pbv1.LabelParams{},
			},
			expectedError: "at least one label operation required",
		},
		{
			name: "valid DELETE request",
			req: &pbv1.BulkActionRequest{
				ClusterId:    "test-cluster",
				Namespace:    "default",
				ResourceType: "pods",
				Action:       pbv1.BulkActionRequest_DELETE,
				TargetSelector: &pbv1.BulkActionRequest_LabelSelector{
					LabelSelector: "app=test",
				},
			},
			expectedError: "",
		},
		{
			name: "valid LABEL request",
			req: &pbv1.BulkActionRequest{
				ClusterId:    "test-cluster",
				Namespace:    "default",
				ResourceType: "pods",
				Action:       pbv1.BulkActionRequest_LABEL,
				TargetSelector: &pbv1.BulkActionRequest_LabelSelector{
					LabelSelector: "app=test",
				},
				LabelParams: &pbv1.LabelParams{
					Labels: map[string]string{
						"env": "prod",
					},
				},
			},
			expectedError: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := service.validateBulkActionRequest(tt.req)
			if tt.expectedError != "" {
				assert.Error(t, err)
				assert.Contains(t, err.Error(), tt.expectedError)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}
