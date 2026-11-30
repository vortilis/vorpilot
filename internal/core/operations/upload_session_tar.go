// Package operations provides tar execution for upload sessions.
//
// This file implements executeTarToContainer method which copies
// accumulated temp file to pod using tar command through Kubernetes exec API.
// Uses WebSocket executor (KEP-4006) with SPDY fallback for reliable transport.
package operations

import (
	"archive/tar"
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/remotecommand"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// executeTarToContainer executes tar to copy file from temp file to pod
//
// This method is called by UploadSessionManager.FinalizeSession
func (m *UploadSessionManager) executeTarToContainer(
	ctx context.Context,
	clusterID string,
	namespace string,
	podName string,
	container string,
	destinationPath string,
	tempFilePath string,
	fileName string,
	fileSize int64,
) (*pbv1.UploadFileResponse, error) {
	startTime := time.Now()

	restClient, restConfig, containerName, cleanup, err := m.prepareUploadExecution(
		ctx, clusterID, namespace, podName, container,
	)
	if cleanup != nil {
		defer cleanup()
	}
	if err != nil {
		return nil, err
	}

	// Prepare tar command
	tarCommand, destDir, _ := m.fileCopy.prepareTarUploadCommand(destinationPath)

	m.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"pod":       podName,
		"namespace": namespace,
		"container": containerName,
		"command":   strings.Join(tarCommand, " "),
		"dest_dir":  destDir,
		"file_size": fileSize,
		"temp_file": tempFilePath,
	}).Info("Executing tar command to write file from temp file")

	// Create exec request with stdin
	execRequest := m.fileCopy.createExecRequestWithStdin(
		restClient, namespace, podName, containerName, tarCommand)

	// Execute tar with temp file as input
	bytesWritten, err := m.executeTarWithTempFile(
		ctx, restConfig, execRequest, tempFilePath, destinationPath, fileSize)
	if err != nil {
		return nil, m.fileCopy.mapUploadError(err, "")
	}

	// Verify file size matches
	if bytesWritten != fileSize {
		m.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"expected": fileSize,
			"actual":   bytesWritten,
		}).Error("File size mismatch in tar execution")
		return nil, status.Errorf(codes.DataLoss,
			"file size mismatch: expected %d bytes, wrote %d bytes",
			fileSize, bytesWritten)
	}

	duration := time.Since(startTime)

	m.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"pod":           podName,
		"namespace":     namespace,
		"file":          destinationPath,
		"bytes_written": bytesWritten,
		"duration_ms":   duration.Milliseconds(),
	}).Info("File upload to pod completed successfully")

	return &pbv1.UploadFileResponse{
		Status:          pbv1.UploadFileResponse_SUCCESS,
		BytesWritten:    bytesWritten,
		DestinationPath: destinationPath,
	}, nil
}

func (m *UploadSessionManager) prepareUploadExecution(
	ctx context.Context,
	clusterID, namespace, podName, container string,
) (*rest.RESTClient, *rest.Config, string, func(), error) {
	restClient, restConfig, err := m.fileCopy.getRESTClient(ctx, clusterID)
	if err != nil {
		m.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster_id": clusterID, "error": err.Error(),
		}).Error("Failed to get REST client")
		return nil, nil, "", nil, status.Errorf(codes.Internal, "failed to get kubernetes client: %v", err)
	}
	clientset, cleanup, err := m.fileCopy.handler.GetTypedClient(ctx, clusterID)
	if err != nil {
		return nil, nil, "", nil, status.Errorf(codes.Internal, "failed to get kubernetes client: %v", err)
	}
	containerName, err := m.fileCopy.selectContainer(clientset, namespace, podName, container)
	if err == nil {
		return restClient, restConfig, containerName, cleanup, nil
	}
	m.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"pod": podName, "namespace": namespace, "container": container, "error": err.Error(),
	}).Error("Failed to select container")
	if strings.Contains(err.Error(), "not found") {
		return nil, nil, "", cleanup, status.Errorf(codes.NotFound, "pod or container not found: %v", err)
	}
	return nil, nil, "", cleanup, status.Errorf(codes.Internal, "failed to select container: %v", err)
}

// executeTarWithTempFile streams temp file to tar stdin
func (m *UploadSessionManager) executeTarWithTempFile(
	ctx context.Context,
	restConfig *rest.Config,
	execRequest *rest.Request,
	tempFilePath string,
	destinationPath string,
	fileSize int64,
) (int64, error) {
	// Open temp file for reading
	tempFile, err := os.Open(tempFilePath)
	if err != nil {
		return 0, fmt.Errorf("failed to open temp file: %w", err)
	}
	defer func() {
		_ = tempFile.Close()
	}()

	// Create pipes for exec stdin/stdout/stderr
	stdinReader, stdinWriter := io.Pipe()
	var stdoutBuf, stderrBuf bytes.Buffer

	// Create WebSocket + SPDY fallback executor (KEP-4006)
	executor, err := m.fileCopy.createFallbackExecutor(restConfig, execRequest)
	if err != nil {
		return 0, fmt.Errorf("failed to create executor: %w", err)
	}

	// Start tar command in background
	errChan := make(chan error, 1)
	go func() {
		defer func() {
			_ = stdinReader.Close()
		}()
		err := executor.StreamWithContext(ctx, remotecommand.StreamOptions{
			Stdin:  stdinReader,
			Stdout: &stdoutBuf,
			Stderr: &stderrBuf,
			Tty:    false,
		})
		errChan <- err
	}()

	bytesWritten, err := m.writeUploadTar(
		tempFile, tempFilePath, destinationPath, fileSize, stdinWriter, errChan,
	)
	if err != nil {
		return 0, err
	}

	// Wait for exec to complete
	execErr := <-errChan

	// Check for errors
	if execErr != nil {
		stderrStr := stderrBuf.String()
		m.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"error":  execErr.Error(),
			"stderr": stderrStr,
		}).Error("Tar command failed")
		return 0, m.fileCopy.mapUploadError(execErr, stderrStr)
	}

	// Log stderr if present (warnings)
	if stderrBuf.Len() > 0 {
		m.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"stderr": stderrBuf.String(),
		}).Warn("Tar command stderr output")
	}

	return bytesWritten, nil
}

func (m *UploadSessionManager) writeUploadTar(
	tempFile *os.File,
	tempFilePath, destinationPath string,
	fileSize int64,
	stdinWriter *io.PipeWriter,
	errChan <-chan error,
) (int64, error) {
	tarWriter := tar.NewWriter(stdinWriter)
	header := &tar.Header{
		Name: filepath.Base(destinationPath), Size: fileSize, Mode: 0644,
		ModTime: time.Now(), Typeflag: tar.TypeReg,
	}
	if err := tarWriter.WriteHeader(header); err != nil {
		m.abortUploadExec(stdinWriter, errChan)
		return 0, fmt.Errorf("failed to write tar header: %w", err)
	}
	bytesWritten, err := io.Copy(tarWriter, tempFile)
	if err != nil {
		m.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"error": err.Error(), "temp_file": tempFilePath,
		}).Error("Failed to copy temp file to tar")
		m.abortUploadExec(stdinWriter, errChan)
		return 0, fmt.Errorf("failed to copy temp file to tar: %w", err)
	}
	if err := tarWriter.Close(); err != nil {
		m.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"error": err.Error(),
		}).Error("Failed to close tar writer")
		m.abortUploadExec(stdinWriter, errChan)
		return 0, fmt.Errorf("failed to close tar writer: %w", err)
	}
	if err := stdinWriter.Close(); err != nil {
		m.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"error": err.Error(),
		}).Warn("Failed to close stdin writer")
	}
	return bytesWritten, nil
}

// abortUploadExec ends the exec after a tar write failed: closing its stdin
// makes the remote tar exit, and its result is waited for so the exec goroutine
// is done before the caller returns. The caller reports the tar error, which
// caused the exit; the exec's own result is only logged.
func (m *UploadSessionManager) abortUploadExec(stdinWriter *io.PipeWriter, errChan <-chan error) {
	_ = stdinWriter.Close()
	if err := <-errChan; err != nil {
		m.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"error": err.Error(),
		}).Debug("Upload exec ended after the tar write failed")
	}
}
