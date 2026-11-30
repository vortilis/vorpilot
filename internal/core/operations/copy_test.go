package operations

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/config"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// TestNewFileCopyHandler tests handler creation
func TestNewFileCopyHandler(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  logpkg.LevelInfo,
		Format: "text",
		Output: "stdout",
	})
	require.NoError(t, err)

	// Create base OperationHandler (required, cannot be nil)
	baseHandler := NewOperationHandler(nil, nil, "", logger)

	handler := NewFileCopyHandler(baseHandler, logger, nil, nil)
	assert.NotNil(t, handler)
	assert.NotNil(t, handler.logger)
	assert.NotNil(t, handler.handler)
}

// TestValidateDownloadRequest tests request validation
func TestValidateDownloadRequest(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  logpkg.LevelInfo,
		Format: "text",
		Output: "stdout",
	})
	require.NoError(t, err)

	baseHandler := NewOperationHandler(nil, nil, "", logger)
	handler := NewFileCopyHandler(baseHandler, logger, nil, nil)

	tests := []struct {
		name          string
		req           *pbv1.DownloadFileRequest
		expectedError string
		expectedCode  codes.Code
	}{
		{
			name: "valid request with all fields",
			req: &pbv1.DownloadFileRequest{
				ClusterId:  "test-cluster",
				Namespace:  "default",
				PodName:    "test-pod",
				Container:  "test-container",
				SourcePath: "/tmp/test.txt",
				ChunkSize:  32768,
			},
			expectedError: "",
			expectedCode:  codes.OK,
		},
		{
			name: "valid request without container",
			req: &pbv1.DownloadFileRequest{
				ClusterId:  "test-cluster",
				Namespace:  "default",
				PodName:    "test-pod",
				SourcePath: "/tmp/test.txt",
			},
			expectedError: "",
			expectedCode:  codes.OK,
		},
		{
			name: "valid request without chunk_size",
			req: &pbv1.DownloadFileRequest{
				ClusterId:  "test-cluster",
				Namespace:  "default",
				PodName:    "test-pod",
				SourcePath: "/tmp/test.txt",
			},
			expectedError: "",
			expectedCode:  codes.OK,
		},
		{
			name: "missing cluster_id",
			req: &pbv1.DownloadFileRequest{
				Namespace:  "default",
				PodName:    "test-pod",
				SourcePath: "/tmp/test.txt",
			},
			expectedError: "cluster_id is required",
			expectedCode:  codes.InvalidArgument,
		},
		{
			name: "missing namespace",
			req: &pbv1.DownloadFileRequest{
				ClusterId:  "test-cluster",
				PodName:    "test-pod",
				SourcePath: "/tmp/test.txt",
			},
			expectedError: "namespace is required",
			expectedCode:  codes.InvalidArgument,
		},
		{
			name: "missing pod_name",
			req: &pbv1.DownloadFileRequest{
				ClusterId:  "test-cluster",
				Namespace:  "default",
				SourcePath: "/tmp/test.txt",
			},
			expectedError: "pod_name is required",
			expectedCode:  codes.InvalidArgument,
		},
		{
			name: "missing source_path",
			req: &pbv1.DownloadFileRequest{
				ClusterId: "test-cluster",
				Namespace: "default",
				PodName:   "test-pod",
			},
			expectedError: "source_path is required",
			expectedCode:  codes.InvalidArgument,
		},
		{
			name: "chunk_size too small",
			req: &pbv1.DownloadFileRequest{
				ClusterId:  "test-cluster",
				Namespace:  "default",
				PodName:    "test-pod",
				SourcePath: "/tmp/test.txt",
				ChunkSize:  1024, // Less than 4KB
			},
			expectedError: "chunk_size must be >= 4096 bytes",
			expectedCode:  codes.InvalidArgument,
		},
		{
			name: "chunk_size too large",
			req: &pbv1.DownloadFileRequest{
				ClusterId:  "test-cluster",
				Namespace:  "default",
				PodName:    "test-pod",
				SourcePath: "/tmp/test.txt",
				ChunkSize:  2097152, // 2MB, more than 1MB
			},
			expectedError: "chunk_size must be <= 1048576 bytes",
			expectedCode:  codes.InvalidArgument,
		},
		{
			name: "chunk_size at minimum boundary (4KB)",
			req: &pbv1.DownloadFileRequest{
				ClusterId:  "test-cluster",
				Namespace:  "default",
				PodName:    "test-pod",
				SourcePath: "/tmp/test.txt",
				ChunkSize:  4096,
			},
			expectedError: "",
			expectedCode:  codes.OK,
		},
		{
			name: "chunk_size at maximum boundary (1MB)",
			req: &pbv1.DownloadFileRequest{
				ClusterId:  "test-cluster",
				Namespace:  "default",
				PodName:    "test-pod",
				SourcePath: "/tmp/test.txt",
				ChunkSize:  1048576,
			},
			expectedError: "",
			expectedCode:  codes.OK,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := handler.validateDownloadRequest(tt.req)
			if tt.expectedError != "" {
				assert.Error(t, err)
				assert.Equal(t, tt.expectedCode, status.Code(err))
				assert.Contains(t, err.Error(), tt.expectedError)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

// TestGetDefaultChunkSize tests default chunk size
func TestGetDefaultChunkSize(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  logpkg.LevelInfo,
		Format: "text",
		Output: "stdout",
	})
	require.NoError(t, err)

	baseHandler := NewOperationHandler(nil, nil, "", logger)
	handler := NewFileCopyHandler(baseHandler, logger, nil, nil)

	chunkSize := handler.getDefaultChunkSize()
	assert.Equal(t, int32(32768), chunkSize) // 32KB
}

// TestPrepareTarCommand tests tar command preparation
func TestPrepareTarCommand(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  logpkg.LevelInfo,
		Format: "text",
		Output: "stdout",
	})
	require.NoError(t, err)

	baseHandler := NewOperationHandler(nil, nil, "", logger)
	handler := NewFileCopyHandler(baseHandler, logger, nil, nil)

	tests := []struct {
		name          string
		sourcePath    string
		expectedCmd   []string
		expectedDir   string
		expectedFile  string
		expectedError string
	}{
		{
			name:         "absolute path",
			sourcePath:   "/var/log/app.log",
			expectedCmd:  expectedTarCmd("/var/log", "app.log", "/var/log/app.log"),
			expectedDir:  "/var/log",
			expectedFile: "app.log",
		},
		{
			name:         "relative path",
			sourcePath:   "config/app.yaml",
			expectedCmd:  expectedTarCmd("config", "app.yaml", "config/app.yaml"),
			expectedDir:  "config",
			expectedFile: "app.yaml",
		},
		{
			name:         "root file",
			sourcePath:   "/test.txt",
			expectedCmd:  expectedTarCmd("/", "test.txt", "/test.txt"),
			expectedDir:  "/",
			expectedFile: "test.txt",
		},
		{
			name:         "nested path",
			sourcePath:   "/home/user/documents/report.pdf",
			expectedCmd:  expectedTarCmd("/home/user/documents", "report.pdf", "/home/user/documents/report.pdf"),
			expectedDir:  "/home/user/documents",
			expectedFile: "report.pdf",
		},
		{
			name:          "empty path",
			sourcePath:    "",
			expectedError: "invalid file name",
		},
		{
			name:          "dot path",
			sourcePath:    ".",
			expectedError: "invalid file name",
		},
		{
			name:          "double dot path",
			sourcePath:    "..",
			expectedError: "invalid file name",
		},
		{
			name:         "path with trailing slash (cleaned)",
			sourcePath:   "/var/log/",
			expectedCmd:  expectedTarCmd("/var", "log", "/var/log"),
			expectedDir:  "/var",
			expectedFile: "log",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cmd, err := handler.prepareTarCommand(tt.sourcePath)
			if tt.expectedError != "" {
				assert.Error(t, err)
				assert.Contains(t, err.Error(), tt.expectedError)
			} else {
				require.NoError(t, err)
				assert.Equal(t, tt.expectedCmd, cmd)
				// Verify sh -c wrapper contains dir and file
				assert.Contains(t, cmd[2], tt.expectedDir)
				assert.Contains(t, cmd[2], tt.expectedFile)
			}
		})
	}
}

// TestGetBufferMultiplier tests download buffer multiplier from config
func TestGetBufferMultiplier(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  logpkg.LevelInfo,
		Format: "text",
		Output: "stdout",
	})
	require.NoError(t, err)

	baseHandler := NewOperationHandler(nil, nil, "", logger)

	t.Run("nil config returns default", func(t *testing.T) {
		handler := NewFileCopyHandler(baseHandler, logger, nil, nil)
		assert.Equal(t, 256, handler.getBufferMultiplier())
	})

	t.Run("custom config", func(t *testing.T) {
		cfg := &config.DownloadConfig{BufferMultiplier: 512}
		handler := NewFileCopyHandler(baseHandler, logger, nil, cfg)
		assert.Equal(t, 512, handler.getBufferMultiplier())
	})

	t.Run("zero multiplier returns default", func(t *testing.T) {
		cfg := &config.DownloadConfig{BufferMultiplier: 0}
		handler := NewFileCopyHandler(baseHandler, logger, nil, cfg)
		assert.Equal(t, 256, handler.getBufferMultiplier())
	})
}

// TestExecuteUpload is tested via integration tests against a real cluster.
// Unit testing ExecuteUpload requires mock gRPC stream which is complex.
// Core upload logic is tested in upload_test.go (validateUploadMetadata,
// validateUploadPath, prepareTarUploadCommand, mapUploadError, etc.)
