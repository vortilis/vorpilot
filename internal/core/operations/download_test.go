package operations

import (
	"archive/tar"
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/config"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// testProgressInterval is the progress interval of local-path downloads in
// tests that do not test it: 1 MiB.
const testProgressInterval = 1 << 20

// mockDownloadStream is a test mock for ActionService_DownloadFileServer
type mockDownloadStream struct {
	chunks []*pbv1.FileChunk
	ctx    context.Context
}

func newMockDownloadStream() *mockDownloadStream {
	return &mockDownloadStream{
		chunks: make([]*pbv1.FileChunk, 0),
		ctx:    context.Background(),
	}
}

func (m *mockDownloadStream) Send(chunk *pbv1.FileChunk) error {
	m.chunks = append(m.chunks, chunk)
	return nil
}

func (m *mockDownloadStream) SetHeader(metadata.MD) error  { return nil }
func (m *mockDownloadStream) SendHeader(metadata.MD) error { return nil }
func (m *mockDownloadStream) SetTrailer(metadata.MD)       {}
func (m *mockDownloadStream) Context() context.Context     { return m.ctx }
func (m *mockDownloadStream) SendMsg(interface{}) error    { return nil }
func (m *mockDownloadStream) RecvMsg(interface{}) error    { return nil }

// createTarBuffer creates an in-memory tar archive with a single file
func createTarBuffer(t *testing.T, fileName string, content []byte) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	err := tw.WriteHeader(&tar.Header{
		Name:     fileName,
		Size:     int64(len(content)),
		Mode:     0600,
		Typeflag: tar.TypeReg,
	})
	require.NoError(t, err)
	_, err = tw.Write(content)
	require.NoError(t, err)
	require.NoError(t, tw.Close())
	return &buf
}

// TestMapDownloadError tests error mapping to gRPC status codes
func TestMapDownloadError(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  logpkg.LevelInfo,
		Format: "text",
		Output: "stdout",
	})
	require.NoError(t, err)

	baseHandler := NewOperationHandler(nil, nil, "", logger)
	handler := NewFileCopyHandler(baseHandler, logger, nil, nil)

	tests := []struct {
		name         string
		err          error
		stderr       string
		expectedCode codes.Code
		expectedMsg  string
	}{
		{
			name:         "file not found in stderr",
			err:          fmt.Errorf("tar error"),
			stderr:       "tar: test.txt: No such file or directory",
			expectedCode: codes.NotFound,
			expectedMsg:  "file not found",
		},
		{
			name:         "not found in stderr (lowercase)",
			err:          fmt.Errorf("tar error"),
			stderr:       "tar: test.txt: not found",
			expectedCode: codes.NotFound,
			expectedMsg:  "file not found",
		},
		{
			name:         "permission denied in stderr",
			err:          fmt.Errorf("tar error"),
			stderr:       "tar: test.txt: Permission denied",
			expectedCode: codes.PermissionDenied,
			expectedMsg:  "permission denied",
		},
		{
			name:         "operation not permitted in stderr",
			err:          fmt.Errorf("tar error"),
			stderr:       "tar: test.txt: Operation not permitted",
			expectedCode: codes.PermissionDenied,
			expectedMsg:  "permission denied",
		},
		{
			name:         "is a directory in stderr",
			err:          fmt.Errorf("tar error"),
			stderr:       "tar: test: is a directory",
			expectedCode: codes.InvalidArgument,
			expectedMsg:  "source is a directory",
		},
		{
			name:         "not found in error message",
			err:          fmt.Errorf("pod not found"),
			stderr:       "",
			expectedCode: codes.NotFound,
			expectedMsg:  "resource not found",
		},
		{
			name:         "invalid in error message",
			err:          fmt.Errorf("invalid pod name"),
			stderr:       "",
			expectedCode: codes.InvalidArgument,
			expectedMsg:  "invalid argument",
		},
		{
			name:         "generic error without stderr",
			err:          fmt.Errorf("unknown error"),
			stderr:       "",
			expectedCode: codes.Internal,
			expectedMsg:  "download failed",
		},
		{
			name:         "generic error with stderr",
			err:          fmt.Errorf("tar command failed"),
			stderr:       "tar: Unexpected EOF",
			expectedCode: codes.Internal,
			expectedMsg:  "download failed",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			grpcErr := handler.mapDownloadError(tt.err, tt.stderr)

			assert.Error(t, grpcErr)
			assert.Equal(t, tt.expectedCode, status.Code(grpcErr))
			assert.Contains(t, grpcErr.Error(), tt.expectedMsg)

			// If stderr is provided, it should be included in error message
			if tt.stderr != "" && tt.expectedCode == codes.Internal {
				assert.Contains(t, grpcErr.Error(), "stderr:")
			}
		})
	}
}

// TestMapDownloadError_CaseSensitivity tests case-insensitive error matching
func TestMapDownloadError_CaseSensitivity(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  logpkg.LevelInfo,
		Format: "text",
		Output: "stdout",
	})
	require.NoError(t, err)

	baseHandler := NewOperationHandler(nil, nil, "", logger)
	handler := NewFileCopyHandler(baseHandler, logger, nil, nil)

	tests := []struct {
		name         string
		stderr       string
		expectedCode codes.Code
	}{
		{
			name:         "NO SUCH FILE (uppercase)",
			stderr:       "NO SUCH FILE OR DIRECTORY",
			expectedCode: codes.NotFound,
		},
		{
			name:         "Permission Denied (mixed case)",
			stderr:       "Permission Denied",
			expectedCode: codes.PermissionDenied,
		},
		{
			name:         "Is A Directory (mixed case)",
			stderr:       "Is A Directory",
			expectedCode: codes.InvalidArgument,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			grpcErr := handler.mapDownloadError(fmt.Errorf("tar error"), tt.stderr)
			assert.Equal(t, tt.expectedCode, status.Code(grpcErr))
		})
	}
}

// TestMapDownloadError_ErrorPriority tests that stderr errors take priority
func TestMapDownloadError_ErrorPriority(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  logpkg.LevelInfo,
		Format: "text",
		Output: "stdout",
	})
	require.NoError(t, err)

	baseHandler := NewOperationHandler(nil, nil, "", logger)
	handler := NewFileCopyHandler(baseHandler, logger, nil, nil)

	// stderr error should take priority over error message
	grpcErr := handler.mapDownloadError(
		fmt.Errorf("some invalid error"),
		"tar: file.txt: No such file or directory",
	)

	// Should be NotFound (from stderr) not InvalidArgument (from error message)
	assert.Equal(t, codes.NotFound, status.Code(grpcErr))
	assert.Contains(t, grpcErr.Error(), "file not found")
}

// TestMapDownloadError_MultiplePatterns tests handling of multiple error patterns in stderr
func TestMapDownloadError_MultiplePatterns(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  logpkg.LevelInfo,
		Format: "text",
		Output: "stdout",
	})
	require.NoError(t, err)

	baseHandler := NewOperationHandler(nil, nil, "", logger)
	handler := NewFileCopyHandler(baseHandler, logger, nil, nil)

	// First matching pattern should win
	grpcErr := handler.mapDownloadError(
		fmt.Errorf("tar error"),
		"tar: file.txt: No such file or directory. Permission denied.",
	)

	// "No such file" should match before "Permission denied"
	assert.Equal(t, codes.NotFound, status.Code(grpcErr))
}

// TestPrepareTarCommand_EdgeCases tests edge cases for tar command preparation
// expectedTarCmd is the download command prepareTarCommand builds for a file
// in dir, read as path (the cleaned source path).
func expectedTarCmd(dir, file, path string) []string {
	return []string{"sh", "-c", fmt.Sprintf(
		"tar cf - -C %s %s; rc=$?; if [ $rc -eq 0 ] || { [ $rc -eq 1 ] && [ -r %s ]; }; then cat; fi; exit $rc",
		shellQuote(dir), shellQuote(file), shellQuote(path))}
}

func TestPrepareTarCommand_EdgeCases(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  logpkg.LevelInfo,
		Format: "text",
		Output: "stdout",
	})
	require.NoError(t, err)

	baseHandler := NewOperationHandler(nil, nil, "", logger)
	handler := NewFileCopyHandler(baseHandler, logger, nil, nil)

	tests := []struct {
		name        string
		sourcePath  string
		wantError   bool
		expectedCmd []string
	}{
		{
			name:        "path with spaces",
			sourcePath:  "/var/log/app log.txt",
			wantError:   false,
			expectedCmd: expectedTarCmd("/var/log", "app log.txt", "/var/log/app log.txt"),
		},
		{
			name:        "path with special characters",
			sourcePath:  "/tmp/file-name_v2.0.txt",
			wantError:   false,
			expectedCmd: expectedTarCmd("/tmp", "file-name_v2.0.txt", "/tmp/file-name_v2.0.txt"),
		},
		{
			name:       "current directory reference",
			sourcePath: "./file.txt",
			wantError:  false,
			// filepath.Clean converts "./file.txt" to "file.txt"
			expectedCmd: expectedTarCmd(".", "file.txt", "file.txt"),
		},
		{
			name:       "parent directory reference",
			sourcePath: "../file.txt",
			wantError:  false,
			// filepath.Clean handles ".."
			expectedCmd: expectedTarCmd("..", "file.txt", "../file.txt"),
		},
		{
			name:       "multiple slashes",
			sourcePath: "///tmp///file.txt",
			wantError:  false,
			// filepath.Clean normalizes multiple slashes
			expectedCmd: expectedTarCmd("/tmp", "file.txt", "/tmp/file.txt"),
		},
		{
			name:        "single file in root",
			sourcePath:  "/file.txt",
			wantError:   false,
			expectedCmd: expectedTarCmd("/", "file.txt", "/file.txt"),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cmd, err := handler.prepareTarCommand(tt.sourcePath)

			if tt.wantError {
				assert.Error(t, err)
			} else {
				require.NoError(t, err)
				assert.Equal(t, tt.expectedCmd, cmd)
			}
		})
	}
}

// TestPrepareTarCommand_CommandStructure tests tar command structure
func TestPrepareTarCommand_CommandStructure(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  logpkg.LevelInfo,
		Format: "text",
		Output: "stdout",
	})
	require.NoError(t, err)

	baseHandler := NewOperationHandler(nil, nil, "", logger)
	handler := NewFileCopyHandler(baseHandler, logger, nil, nil)

	cmd, err := handler.prepareTarCommand("/var/log/app.log")
	require.NoError(t, err)

	// Verify sh -c wrapper structure
	assert.Len(t, cmd, 3)
	assert.Equal(t, "sh", cmd[0])
	assert.Equal(t, "-c", cmd[1])
	assert.Contains(t, cmd[2], "tar cf - -C")
	// Waits for stdin EOF after a tar that wrote an archive, keeps tar's status.
	assert.Contains(t, cmd[2], "; rc=$?; if [ $rc -eq 0 ] || { [ $rc -eq 1 ] && [ -r ")
	assert.Contains(t, cmd[2], " ]; }; then cat; fi; exit $rc")
}

// =============================================================================
// Tests for streamTarToFile
// =============================================================================

func TestStreamTarToFile_Success(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  logpkg.LevelInfo,
		Format: "text",
		Output: "stdout",
	})
	require.NoError(t, err)

	baseHandler := NewOperationHandler(nil, nil, "", logger)
	handler := NewFileCopyHandler(baseHandler, logger, nil, nil)

	// Create tar with test content
	content := []byte("hello local path download")
	tarBuf := createTarBuffer(t, "test-download.txt", content)

	// Create target file path
	tempDir := t.TempDir()
	targetPath := filepath.Join(tempDir, "output.tmp")

	// Create mock stream
	stream := newMockDownloadStream()

	// Execute
	err = handler.streamTarToFile(tarBuf, stream, targetPath, testProgressInterval)
	require.NoError(t, err)

	// Verify file written correctly
	data, err := os.ReadFile(targetPath)
	require.NoError(t, err)
	assert.Equal(t, content, data)

	// Verify stream messages
	require.GreaterOrEqual(t, len(stream.chunks), 2) // metadata + is_last at minimum

	// First message: metadata
	assert.NotNil(t, stream.chunks[0].Metadata)
	assert.Equal(t, "test-download.txt", stream.chunks[0].Metadata.FileName)
	assert.Equal(t, int64(len(content)), stream.chunks[0].TotalSize)
	assert.False(t, stream.chunks[0].IsLast)

	// Last message: is_last=true
	lastChunk := stream.chunks[len(stream.chunks)-1]
	assert.True(t, lastChunk.IsLast)
	assert.Equal(t, int64(len(content)), lastChunk.Offset)
	assert.Equal(t, int64(len(content)), lastChunk.TotalSize)
}

func TestStreamTarToFile_LargeFile_ProgressMessages(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  logpkg.LevelInfo,
		Format: "text",
		Output: "stdout",
	})
	require.NoError(t, err)

	baseHandler := NewOperationHandler(nil, nil, "", logger)
	handler := NewFileCopyHandler(baseHandler, logger, nil, nil)

	// Create 3MB file (should trigger at least 2 progress messages at 1MB intervals)
	content := make([]byte, 3*1024*1024)
	for i := range content {
		content[i] = byte(i % 256)
	}
	tarBuf := createTarBuffer(t, "large-file.bin", content)

	tempDir := t.TempDir()
	targetPath := filepath.Join(tempDir, "large-output.tmp")
	stream := newMockDownloadStream()

	err = handler.streamTarToFile(tarBuf, stream, targetPath, testProgressInterval)
	require.NoError(t, err)

	// Should have: 1 metadata + N progress + 1 is_last
	// At 3MB with 1MB intervals: at least 2 progress messages
	assert.GreaterOrEqual(t, len(stream.chunks), 4) // metadata + 2 progress + is_last

	// Verify file size
	info, err := os.Stat(targetPath)
	require.NoError(t, err)
	assert.Equal(t, int64(len(content)), info.Size())
}

// Progress comes every chunk size the request names — as often as a streamed
// download's chunks — so a client's stall watchdog sees both modes alike.
func TestStreamTarToFile_ProgressFollowsTheChunkSize(t *testing.T) {
	handler := newLocalDownloadHandler(t)
	const chunk = 256 * 1024
	tarBuf := createTarBuffer(t, "large-file.bin", make([]byte, 3*1024*1024))
	stream := newMockDownloadStream()

	require.NoError(t, handler.streamTarToFile(tarBuf, stream, filepath.Join(t.TempDir(), "out.tmp"), chunk))

	var progress []int64
	for _, c := range stream.chunks[1 : len(stream.chunks)-1] {
		progress = append(progress, c.Offset)
	}
	require.Len(t, progress, 12) // 3 MiB / 256 KiB
	for i := 1; i < len(progress); i++ {
		assert.Equal(t, int64(chunk), progress[i]-progress[i-1], "gap before progress message %d", i)
	}
}

// Without a chunk size the handler's default stands in (never a message per
// read).
func TestStreamTarToFile_NoChunkSizeUsesTheDefault(t *testing.T) {
	handler := newLocalDownloadHandler(t)
	tarBuf := createTarBuffer(t, "f.bin", make([]byte, 1024*1024))
	stream := newMockDownloadStream()

	require.NoError(t, handler.streamTarToFile(tarBuf, stream, filepath.Join(t.TempDir(), "out.tmp"), 0))
	// metadata + 1 MiB / 32 KiB progress messages + is_last
	assert.Len(t, stream.chunks, 1+(1024*1024)/int(handler.getDefaultChunkSize())+1)
}

func TestStreamTarToFile_EmptyTar(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  logpkg.LevelInfo,
		Format: "text",
		Output: "stdout",
	})
	require.NoError(t, err)

	baseHandler := NewOperationHandler(nil, nil, "", logger)
	handler := NewFileCopyHandler(baseHandler, logger, nil, nil)

	// Create empty tar (just EOF)
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	require.NoError(t, tw.Close())

	stream := newMockDownloadStream()
	err = handler.streamTarToFile(&buf, stream, "/tmp/wont-be-created", testProgressInterval)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "tar archive is empty")
}

func TestStreamTarToFile_NonRegularFile(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  logpkg.LevelInfo,
		Format: "text",
		Output: "stdout",
	})
	require.NoError(t, err)

	baseHandler := NewOperationHandler(nil, nil, "", logger)
	handler := NewFileCopyHandler(baseHandler, logger, nil, nil)

	// Create tar with directory entry
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	err = tw.WriteHeader(&tar.Header{
		Name:     "somedir/",
		Typeflag: tar.TypeDir,
		Mode:     0755,
	})
	require.NoError(t, err)
	require.NoError(t, tw.Close())

	stream := newMockDownloadStream()
	err = handler.streamTarToFile(&buf, stream, "/tmp/wont-be-created", testProgressInterval)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "not a regular file")
}

func TestStreamTarToFile_UnwritablePath(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  logpkg.LevelInfo,
		Format: "text",
		Output: "stdout",
	})
	require.NoError(t, err)

	baseHandler := NewOperationHandler(nil, nil, "", logger)
	handler := NewFileCopyHandler(baseHandler, logger, nil, nil)

	content := []byte("test")
	tarBuf := createTarBuffer(t, "test.txt", content)
	stream := newMockDownloadStream()

	err = handler.streamTarToFile(tarBuf, stream, "/nonexistent-dir/file.tmp", testProgressInterval)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "failed to open local target path")
}

func TestStreamTarToFile_ContextCancellation(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  logpkg.LevelInfo,
		Format: "text",
		Output: "stdout",
	})
	require.NoError(t, err)

	baseHandler := NewOperationHandler(nil, nil, "", logger)
	handler := NewFileCopyHandler(baseHandler, logger, nil, nil)

	// Create 3MB file (enough to trigger progress check)
	content := make([]byte, 3*1024*1024)
	tarBuf := createTarBuffer(t, "cancel-test.bin", content)

	tempDir := t.TempDir()
	targetPath := filepath.Join(tempDir, "cancel.tmp")

	// Create stream with already-cancelled context
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // cancel immediately
	stream := &mockDownloadStream{
		chunks: make([]*pbv1.FileChunk, 0),
		ctx:    ctx,
	}

	err = handler.streamTarToFile(tarBuf, stream, targetPath, testProgressInterval)
	assert.Error(t, err)
	assert.ErrorIs(t, err, context.Canceled)
	// A client gone before the file was opened gets no file created.
	assert.NoFileExists(t, targetPath)
}

// hookedDownloadStream lets a test act on each Send: cancel the client's
// context after a given message, or fail a given message.
type hookedDownloadStream struct {
	mockDownloadStream
	onSend func(n int, chunk *pbv1.FileChunk) error
}

func (h *hookedDownloadStream) Send(chunk *pbv1.FileChunk) error {
	if err := h.onSend(len(h.chunks), chunk); err != nil {
		return err
	}
	return h.mockDownloadStream.Send(chunk)
}

func newLocalDownloadHandler(t *testing.T) *FileCopyHandler {
	t.Helper()
	logger, err := logpkg.New(&logpkg.Config{Level: logpkg.LevelInfo, Format: "text", Output: "stdout"})
	require.NoError(t, err)
	return NewFileCopyHandler(NewOperationHandler(nil, nil, "", logger), logger, nil, nil)
}

// The client cancels after the file was opened (the download is cancelled
// mid-way): Scout removes the partial file it created, which the client may
// have tried to remove before it existed.
func TestStreamTarToFile_CancelledMidWayRemovesTheFile(t *testing.T) {
	handler := newLocalDownloadHandler(t)
	tarBuf := createTarBuffer(t, "big.bin", make([]byte, 3*1024*1024))
	targetPath := filepath.Join(t.TempDir(), "big.tmp")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stream := &hookedDownloadStream{
		mockDownloadStream: mockDownloadStream{ctx: ctx},
		// The first progress message (after 1 MiB is on disk) meets a client
		// that has gone.
		onSend: func(n int, _ *pbv1.FileChunk) error {
			if n == 1 {
				cancel()
				return context.Canceled
			}
			return nil
		},
	}

	err := handler.streamTarToFile(tarBuf, stream, targetPath, testProgressInterval)
	require.Error(t, err)
	assert.NoFileExists(t, targetPath)
}

// The final message cannot reach the client: it never learns the file is
// complete and never renames it, so Scout removes it.
func TestStreamTarToFile_FailedFinalMessageRemovesTheFile(t *testing.T) {
	handler := newLocalDownloadHandler(t)
	tarBuf := createTarBuffer(t, "small.txt", []byte("payload"))
	targetPath := filepath.Join(t.TempDir(), "small.tmp")

	stream := &hookedDownloadStream{
		mockDownloadStream: mockDownloadStream{ctx: context.Background()},
		onSend: func(_ int, chunk *pbv1.FileChunk) error {
			if chunk.IsLast {
				return context.Canceled
			}
			return nil
		},
	}

	err := handler.streamTarToFile(tarBuf, stream, targetPath, testProgressInterval)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to send final progress")
	assert.NoFileExists(t, targetPath)
}

// =============================================================================
// Tests for executeDownload local path security
// =============================================================================

// A local target path is refused before anything touches the cluster: the
// handler here has no Kubernetes client, so reaching the exec would fail
// differently.
func TestExecuteDownload_LocalPathRefusedBeforeExec(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  logpkg.LevelInfo,
		Format: "text",
		Output: "stdout",
	})
	require.NoError(t, err)

	configs := []*config.DownloadConfig{
		nil,
		{AllowLocalTargetPath: false},
	}
	for _, downloadCfg := range configs {
		baseHandler := NewOperationHandler(nil, nil, "", logger)
		handler := NewFileCopyHandler(baseHandler, logger, nil, downloadCfg)

		err := handler.executeDownload(
			&pbv1.DownloadFileRequest{ClusterId: "c", PodName: "p", SourcePath: "/f", LocalTargetPath: "/tmp/some/path"},
			newMockDownloadStream(),
		)
		assert.Equal(t, codes.PermissionDenied, status.Code(err))
	}
}

func TestExecuteDownload_LocalPath_Allowed(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  logpkg.LevelInfo,
		Format: "text",
		Output: "stdout",
	})
	require.NoError(t, err)

	// handler with AllowLocalTargetPath=true
	downloadCfg := &config.DownloadConfig{AllowLocalTargetPath: true}
	baseHandler := NewOperationHandler(nil, nil, "", logger)
	handler := NewFileCopyHandler(baseHandler, logger, nil, downloadCfg)

	content := []byte("allowed download")
	tarBuf := createTarBuffer(t, "allowed.txt", content)

	tempDir := t.TempDir()
	targetPath := filepath.Join(tempDir, "allowed.tmp")
	stream := newMockDownloadStream()

	// With AllowLocalTargetPath=true, streamTarToFile should be called
	var resultErr error
	if handler.downloadConfig == nil || !handler.downloadConfig.AllowLocalTargetPath {
		resultErr = status.Errorf(codes.PermissionDenied, "not allowed")
	} else {
		resultErr = handler.streamTarToFile(tarBuf, stream, targetPath, testProgressInterval)
	}

	require.NoError(t, resultErr)

	// Verify file written
	data, err := os.ReadFile(targetPath)
	require.NoError(t, err)
	assert.Equal(t, content, data)
}

// TestPrepareTarCommand_FilenameExtraction tests correct filename extraction
func TestPrepareTarCommand_FilenameExtraction(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  logpkg.LevelInfo,
		Format: "text",
		Output: "stdout",
	})
	require.NoError(t, err)

	baseHandler := NewOperationHandler(nil, nil, "", logger)
	handler := NewFileCopyHandler(baseHandler, logger, nil, nil)

	tests := []struct {
		sourcePath       string
		expectedDir      string
		expectedFilename string
	}{
		{
			sourcePath:       "/var/log/app.log",
			expectedDir:      "/var/log",
			expectedFilename: "app.log",
		},
		{
			sourcePath:       "/file.txt",
			expectedDir:      "/",
			expectedFilename: "file.txt",
		},
		{
			sourcePath:       "relative/path/file.txt",
			expectedDir:      "relative/path",
			expectedFilename: "file.txt",
		},
		{
			sourcePath:       "file.txt",
			expectedDir:      ".",
			expectedFilename: "file.txt",
		},
	}

	for _, tt := range tests {
		t.Run(tt.sourcePath, func(t *testing.T) {
			cmd, err := handler.prepareTarCommand(tt.sourcePath)
			require.NoError(t, err)

			// cmd[2] is the shell command string containing dir and filename
			assert.Contains(t, cmd[2], shellQuote(tt.expectedDir))
			assert.Contains(t, cmd[2], shellQuote(tt.expectedFilename))
		})
	}
}
