// Package operations provides file download implementation.
//
// This file implements file download logic (Pod → Client) using tar.
// The implementation uses Kubernetes exec API to run tar in the pod
// and streams the tar output to the client as chunks.
//
// Algorithm:
// 1. Validate pod and container exist
// 2. Create tar command: tar cf - -C /parent/dir filename, then wait for stdin EOF
// 3. Execute it via Kubernetes exec API, with stdin
// 4. Parse tar header to extract metadata (file name, size, mod time)
// 5. Stream tar data to client using ChunkWriter, up to the archive's end
// 6. Close stdin: the process exits with tar's status (awaited for ExitGrace)
// 7. Handle errors from tar stderr
//
// Error scenarios:
// - File not found: tar exits with "no such file" → NotFound
// - Permission denied: tar exits with "permission denied" → PermissionDenied
// - Directory instead of file: tar exits with error → InvalidArgument
// - Pod/container not found: Kubernetes API error → NotFound
//
// Memory efficiency:
// - Streaming approach (no buffering entire file)
// - Tar streams directly from pod filesystem
// - Async channel buffer prevents SPDY idle timeout during client backpressure
// - ChunkWriter sends chunks immediately
package operations

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	utilexec "k8s.io/client-go/util/exec"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// executeDownload performs file download from pod to client.
//
// Parameters:
//   - req: DownloadFileRequest with pod and file details
//   - stream: Server stream for sending file chunks
//
// Returns:
//   - error: gRPC error if operation fails
//
// Implementation uses tar via exec API to read file from pod.
func (fch *FileCopyHandler) executeDownload(
	req *pbv1.DownloadFileRequest,
	stream pbv1.ActionService_DownloadFileServer,
) error {
	startTime := time.Now()

	// Refused before anything runs in the pod: a local target path is for the
	// embedded mode only.
	if req.LocalTargetPath != "" && !fch.localTargetPathAllowed() {
		return status.Errorf(codes.PermissionDenied,
			"local target path download not allowed in this deployment mode")
	}

	// Get REST client for exec
	restClient, restConfig, err := fch.getRESTClient(stream.Context(), req.ClusterId)
	if err != nil {
		fch.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster_id": req.ClusterId,
			"error":      err.Error(),
		}).Error("Failed to get REST client")
		return status.Errorf(codes.Internal, "failed to get kubernetes client: %v", err)
	}

	ctx := stream.Context()
	containerName, cleanup, err := fch.prepareDownloadContainer(ctx, req)
	if cleanup != nil {
		defer cleanup()
	}
	if err != nil {
		return err
	}

	// Prepare tar command
	tarCommand, err := fch.prepareTarCommand(req.SourcePath)
	if err != nil {
		return status.Errorf(codes.InvalidArgument, "invalid source path: %v", err)
	}

	fch.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"pod":       req.PodName,
		"namespace": req.Namespace,
		"container": containerName,
		"command":   strings.Join(tarCommand, " "),
	}).Info("Executing tar command to read file")

	// Create exec request: with stdin, which the command waits on (prepareTarCommand)
	execRequest := fch.createExecRequestWithStdin(restClient, req.Namespace, req.PodName, containerName, tarCommand)

	// Determine chunk size before creating buffer (needed for buffer size calculation)
	chunkSize := req.ChunkSize
	if chunkSize == 0 {
		chunkSize = fch.getDefaultChunkSize()
	}

	// Setup pipes for stdin/stdout/stderr. stdin carries nothing: closing it
	// tells the pod's process that the archive was read (prepareTarCommand).
	stdinReader, stdinWriter := io.Pipe()
	stdoutReader, stdoutWriter := io.Pipe()
	// Locked: a cancelled exec returns before client-go's stderr copy ends.
	stderrBuf := &syncBuffer{}
	execCtx, cancelExec := context.WithCancel(ctx)
	defer cancelExec()

	// Execute tar command in background
	errChan := make(chan error, 1)
	go func() {
		err := fch.executeRemoteCommand(execCtx, restConfig, execRequest, stdinReader, stdoutWriter, stderrBuf)
		if err != nil {
			// Propagate exec error through pipe — reader gets error instead of clean EOF.
			// This prevents misleading "unexpected EOF" from tar.Reader.
			_ = stdoutWriter.CloseWithError(fmt.Errorf("exec command failed: %w", err))
		} else {
			_ = stdoutWriter.Close()
		}
		errChan <- err
	}()

	err = fch.streamDownloadTar(req, stdoutReader, stream, chunkSize)

	// The archive is read, or reading it failed: let the pod's process end.
	_ = stdinWriter.Close()
	if err == nil {
		// Read what follows the archive's end (tar pads its records) until
		// the process exits: a closed reader would fail the exec's copy.
		go func() { _, _ = io.Copy(io.Discard, stdoutReader) }()
	} else {
		// Nobody reads any more: closing unblocks the exec's pipe write.
		_ = stdoutReader.Close()
	}

	execErr, cancelled := awaitExec(errChan, cancelExec, fch.downloadExitGrace())
	execErr = fch.settledExecErr(ctx, req, err, execErr, cancelled, stderrBuf.String())
	return fch.finishDownload(ctx, req, startTime, err, execErr, stderrBuf.String())
}

// settledExecErr is the exec's error as the download reports it. After an
// archive read in full, three ends take nothing from the file and are no
// error: the client leaving after the last chunk, the exec cancelled past the
// exit grace, and GNU tar's status 1 for a file that changed as it was read.
// With a failed read (streamErr) the exec's error stays for the mapping.
func (fch *FileCopyHandler) settledExecErr(
	ctx context.Context,
	req *pbv1.DownloadFileRequest,
	streamErr, execErr error,
	cancelled bool,
	stderr string,
) error {
	fields := map[string]any{"pod": req.PodName, "file": req.SourcePath}
	switch {
	case streamErr != nil:
		return execErr
	case ctx.Err() != nil:
		// The web client and Desktop's backend close the stream at is_last,
		// which cancels the exec.
		fch.logger.TypedWithFields(logpkg.LogTypeKubernetes, fields).
			Debug("Client closed the stream after the whole file; exec ended with it")
		return nil
	case cancelled:
		fch.logger.TypedWithFields(logpkg.LogTypeKubernetes, fields).
			Warn("Tar process did not end after stdin was closed; exec cancelled (the file was received in full)")
		return nil
	case exitStatus(execErr) == 1:
		// The copy is as of the read, as before the process waited for stdin.
		fields["stderr"] = stderr
		fch.logger.TypedWithFields(logpkg.LogTypeKubernetes, fields).
			Warn("Tar exited 1 after a complete archive (file changed as it was read); download kept")
		return nil
	}
	return execErr
}

// syncBuffer is a bytes.Buffer safe for one writer and concurrent readers.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// exitStatus is the remote command's exit status carried by err, -1 when err
// is not an exit (or is nil).
func exitStatus(err error) int {
	var exitErr utilexec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitStatus()
	}
	return -1
}

// awaitExec waits for the exec's result; past grace it cancels the exec and
// reports that it did (the result is then the cancellation's error).
func awaitExec(errChan <-chan error, cancel context.CancelFunc, grace time.Duration) (error, bool) {
	timer := time.NewTimer(grace)
	defer timer.Stop()
	select {
	case err := <-errChan:
		return err, false
	case <-timer.C:
		cancel()
		return <-errChan, true
	}
}

// downloadExitGrace is DownloadConfig.ExitGrace, its default without a config.
func (fch *FileCopyHandler) downloadExitGrace() time.Duration {
	if fch.downloadConfig != nil && fch.downloadConfig.ExitGrace > 0 {
		return fch.downloadConfig.ExitGrace
	}
	return defaultDownloadExitGrace
}

// defaultDownloadExitGrace matches the lifecycle default (DownloadConfig.ExitGrace).
const defaultDownloadExitGrace = 2 * time.Second

func (fch *FileCopyHandler) finishDownload(
	ctx context.Context,
	req *pbv1.DownloadFileRequest,
	startTime time.Time,
	streamErr, execErr error,
	stderr string,
) error {
	if streamErr != nil {
		// Streaming error (tar parsing or gRPC send error)
		// Diagnostic: log ctx state and exec result to distinguish
		// context cancellation vs SPDY drop vs data truncation
		ctxErrStr := "<nil>"
		if ctxErr := ctx.Err(); ctxErr != nil {
			ctxErrStr = ctxErr.Error()
		}
		execErrStr := "<nil>"
		if execErr != nil {
			execErrStr = execErr.Error()
		}
		fch.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"pod":      req.PodName,
			"file":     req.SourcePath,
			"error":    streamErr.Error(),
			"stderr":   stderr,
			"ctx_err":  ctxErrStr,
			"exec_err": execErrStr,
		}).Error("Failed to stream file")
		return fch.mapDownloadError(streamErr, stderr)
	}
	if execErr != nil {
		fch.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"pod":    req.PodName,
			"file":   req.SourcePath,
			"error":  execErr.Error(),
			"stderr": stderr,
		}).Error("Tar command failed")
		return fch.mapDownloadError(execErr, stderr)
	}
	fch.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"pod":         req.PodName,
		"namespace":   req.Namespace,
		"file":        req.SourcePath,
		"duration_ms": time.Since(startTime).Milliseconds(),
	}).Info("File download completed successfully")
	if fch.metrics != nil {
		fch.logger.TypedDebug(logpkg.LogTypeKubernetes, "Metrics recording skipped (will be added in integration)")
	}
	return nil
}

func (fch *FileCopyHandler) prepareDownloadContainer(
	ctx context.Context,
	req *pbv1.DownloadFileRequest,
) (string, func(), error) {
	clientset, cleanup, err := fch.handler.GetTypedClient(ctx, req.ClusterId)
	if err != nil {
		return "", nil, status.Errorf(codes.Internal, "failed to get kubernetes client: %v", err)
	}
	containerName, err := fch.selectContainer(clientset, req.Namespace, req.PodName, req.Container)
	if err == nil {
		return containerName, cleanup, nil
	}
	fch.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"pod": req.PodName, "namespace": req.Namespace, "container": req.Container, "error": err.Error(),
	}).Error("Failed to select container")
	if strings.Contains(err.Error(), "not found") {
		return "", cleanup, status.Errorf(codes.NotFound, "pod or container not found: %v", err)
	}
	return "", cleanup, status.Errorf(codes.Internal, "failed to select container: %v", err)
}

// streamDownloadTar reads the archive to the client, or to the local target
// path. executeDownload refuses a disallowed path before the exec starts; the
// check is repeated here because writing a client-named path on Scout's host
// must never depend on one caller.
func (fch *FileCopyHandler) streamDownloadTar(
	req *pbv1.DownloadFileRequest,
	stdoutReader *io.PipeReader,
	stream pbv1.ActionService_DownloadFileServer,
	chunkSize int32,
) error {
	if req.LocalTargetPath == "" {
		return fch.streamTarToClient(stdoutReader, stream, chunkSize)
	}
	if !fch.localTargetPathAllowed() {
		return status.Errorf(codes.PermissionDenied,
			"local target path download not allowed in this deployment mode")
	}
	return fch.streamTarToFile(stdoutReader, stream, req.LocalTargetPath, int64(chunkSize))
}

// localTargetPathAllowed reports whether this deployment writes downloads to
// a host path (embedded mode only).
func (fch *FileCopyHandler) localTargetPathAllowed() bool {
	return fch.downloadConfig != nil && fch.downloadConfig.AllowLocalTargetPath
}

// shellQuote wraps a string in single quotes for safe shell interpolation.
// Handles embedded single quotes by breaking out and using escaped quote.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'"
}

// prepareTarCommand prepares tar command for reading file from pod.
//
// Parameters:
//   - sourcePath: Path to file in pod (absolute or relative)
//
// Returns:
//   - []string: Command array for exec
//   - error: Error if path is invalid
//
// Command format: tar cf - -C /parent/dir filename, then wait for stdin EOF
// when tar wrote an archive (see below). The tar stream goes to stdout.
func (fch *FileCopyHandler) prepareTarCommand(sourcePath string) ([]string, error) {
	// Clean path
	sourcePath = filepath.Clean(sourcePath)

	// Split into directory and file name
	dir := filepath.Dir(sourcePath)
	fileName := filepath.Base(sourcePath)

	// Validate file name
	if fileName == "" || fileName == "." || fileName == ".." {
		return nil, fmt.Errorf("invalid file name: %s", fileName)
	}

	// Build tar command wrapped in sh -c that outlives tar until Scout closes
	// stdin. When the process exits, the K8s exec transport (SPDY/WebSocket)
	// closes, and data still in flight is dropped: exec returns nil with the
	// file's tail missing (a sleep after tar lost megabytes of a 100 MB file).
	// So the process waits for stdin EOF, which Scout sends once it has read
	// the whole archive (executeDownload), and exits with tar's status.
	//
	// It waits only when tar wrote an archive: status 0, or status 1 on a
	// readable file — GNU tar's "file changed as we read it", a growing log
	// in a Debian or RHEL image, with the archive written in full. A failed
	// tar may write no archive at all (busybox exits 1 on any error), and a
	// process kept alive would leave Scout waiting for a header that never
	// comes. cat is not the last command, so sh does not exec it: the main
	// process keeps stdout, and containerd ≥ 2.2 does not cut stdin early (it
	// does once the main process releases stdout).
	tarCmd := fmt.Sprintf(
		"tar cf - -C %s %s; rc=$?; if [ $rc -eq 0 ] || { [ $rc -eq 1 ] && [ -r %s ]; }; then cat; fi; exit $rc",
		shellQuote(dir), shellQuote(fileName), shellQuote(sourcePath))
	command := []string{"sh", "-c", tarCmd}

	return command, nil
}

// streamTarToClient reads tar stream, parses header, and sends chunks to client.
//
// Parameters:
//   - tarStream: Reader with tar output from pod (buffered for backpressure tolerance)
//   - stream: gRPC stream for sending chunks
//   - chunkSize: Size of each chunk in bytes
//
// Returns:
//   - error: Error if tar parsing or streaming fails
func (fch *FileCopyHandler) streamTarToClient(
	tarStream io.Reader,
	stream pbv1.ActionService_DownloadFileServer,
	chunkSize int32,
) error {
	tarReader := tar.NewReader(tarStream)
	header, err := readFileHeader(tarReader)
	if err != nil {
		return err
	}

	fch.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"file_name": header.Name,
		"file_size": header.Size,
		"mod_time":  header.ModTime,
	}).Info("Parsed tar header")

	// Create chunk writer
	chunkWriter := NewChunkWriter(stream, chunkSize, fch.logger)

	// Send metadata in first chunk
	if err := chunkWriter.WriteMetadata(header.Name, header.Size, header.ModTime); err != nil {
		return fmt.Errorf("failed to send metadata: %w", err)
	}

	// Stream file data as chunks
	if err := chunkWriter.WriteChunk(tarReader); err != nil {
		return fmt.Errorf("failed to stream file data (received %d of %d bytes): %w",
			chunkWriter.GetBytesWritten(), header.Size, err)
	}

	// Verify we read expected number of bytes
	if chunkWriter.GetBytesWritten() != header.Size {
		fch.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"expected": header.Size,
			"actual":   chunkWriter.GetBytesWritten(),
		}).Warn("Bytes written mismatch")
	}

	fch.readTarEnd(tarReader)
	return nil
}

// readFileHeader reads the archive's first (and only) entry, which must be a
// regular file.
func readFileHeader(tarReader *tar.Reader) (*tar.Header, error) {
	header, err := tarReader.Next()
	if err != nil {
		if err == io.EOF {
			return nil, fmt.Errorf("tar archive is empty")
		}
		return nil, fmt.Errorf("failed to read tar header: %w", err)
	}
	if header.Typeflag != tar.TypeReg {
		return nil, fmt.Errorf("source is not a regular file (type: %c)", header.Typeflag)
	}
	return header, nil
}

// readTarEnd reads the archive up to its end-of-archive marker — not to the
// stream's EOF, which comes only after the pod's process exits, and the
// process waits for Scout to close its stdin once this returns
// (prepareTarCommand). A failure is logged, not returned: the file's data
// was already received in full.
func (fch *FileCopyHandler) readTarEnd(tarReader *tar.Reader) {
	next, err := tarReader.Next()
	switch {
	case err == io.EOF:
	case err != nil:
		fch.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"error": err.Error(),
		}).Warn("Failed to read the tar archive's end")
	default:
		fch.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"entry": next.Name,
		}).Warn("Tar archive holds more than one entry; ignoring the rest")
	}
}

// streamTarToFile reads tar stream, parses header, and writes file data directly
// to a local path on the host filesystem (embedded mode optimization).
//
// Instead of sending chunk data over gRPC, it:
// 1. Sends one metadata FileChunk (first message, data empty, total_size set)
// 2. Writes tar content to local_target_path using O_CREATE|O_WRONLY|O_TRUNC
// 3. Sends progress FileChunk messages every progressInterval bytes (data empty)
// 4. Sends final FileChunk with is_last=true (data empty, offset == total_size)
//
// The progress interval is the request's chunk size, the size a streamed
// download's chunks would have: a client that takes a gap in progress for a
// stall sees both modes alike.
//
// The client manages the file lifecycle:
// - Passes a .tmp path as local_target_path
// - On success (is_last received): renames .tmp → final
// - On error: removes .tmp
//
// Scout removes the file it created on its own failure too: a cancelled
// client may have removed it before it existed.
func (fch *FileCopyHandler) streamTarToFile(
	tarStream io.Reader,
	stream pbv1.ActionService_DownloadFileServer,
	localTargetPath string,
	progressInterval int64,
) error {
	if progressInterval <= 0 {
		progressInterval = int64(fch.getDefaultChunkSize())
	}

	tarReader := tar.NewReader(tarStream)
	header, err := readFileHeader(tarReader)
	if err != nil {
		return err
	}

	fch.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"file_name":         header.Name,
		"file_size":         header.Size,
		"local_target_path": localTargetPath,
	}).Info("Writing tar content to local path (embedded mode)")

	// Send metadata message first (no data — signals start to the client).
	// Intentionally sparse: only FileName is set. The client in local path mode
	// already knows file details from its own state. TotalSize is in FileChunk field.
	if err := stream.Send(&pbv1.FileChunk{
		Metadata: &pbv1.FileMetadata{
			FileName: header.Name,
		},
		TotalSize: header.Size,
		IsLast:    false,
	}); err != nil {
		return fmt.Errorf("failed to send metadata: %w", err)
	}

	// Open local target path for writing.
	// O_CREATE|O_WRONLY|O_TRUNC: creates if not exists, truncates if exists.
	// Does NOT add O_NOFOLLOW — it would break on macOS where ~/Downloads
	// itself may involve symlinks (/Users → /private/var/...).
	// The client controls the path (always a .tmp in OS Downloads folder).
	// A client gone already (a cancelled download) gets no file created.
	if err := stream.Context().Err(); err != nil {
		return err
	}
	outFile, err := os.OpenFile(localTargetPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		return fmt.Errorf("failed to open local target path: %w", err)
	}
	// No defer outFile.Close() — explicit Close before sending is_last (see below).
	// Error paths before explicit Close must close outFile manually.

	// From here on a failure removes the file Scout created: the client removes
	// it too on an error, but after a cancelled download it may do so before the
	// file was opened, and nobody would rename or remove it after.
	bytesWritten, err := writeTarContentToFile(tarReader, outFile, stream, header.Size, progressInterval)
	if err != nil {
		_ = os.Remove(localTargetPath)
		return err
	}

	// Close file before sending is_last — the client renames it on receipt
	if err := outFile.Close(); err != nil {
		_ = os.Remove(localTargetPath)
		return fmt.Errorf("failed to close local file: %w", err)
	}

	fch.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"file_name":     header.Name,
		"bytes_written": bytesWritten,
	}).Info("File written to local path, sending final progress message")

	// Verify byte count
	if bytesWritten != header.Size {
		fch.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"expected": header.Size,
			"actual":   bytesWritten,
		}).Warn("Bytes written mismatch (local file mode)")
	}

	fch.readTarEnd(tarReader)

	// Send final progress message (is_last=true, no data)
	// The client receives this and triggers rename .tmp → final
	if err := stream.Send(&pbv1.FileChunk{
		Offset:    bytesWritten,
		TotalSize: header.Size,
		IsLast:    true,
	}); err != nil {
		// The client never learns the file is complete, so never renames it.
		_ = os.Remove(localTargetPath)
		return fmt.Errorf("failed to send final progress: %w", err)
	}

	return nil
}

func writeTarContentToFile(
	tarReader *tar.Reader,
	outFile *os.File,
	stream pbv1.ActionService_DownloadFileServer,
	totalSize int64,
	progressInterval int64,
) (int64, error) {
	buf := make([]byte, 32*1024)
	var bytesWritten, lastProgressAt int64
	for {
		n, readErr := tarReader.Read(buf)
		if n > 0 {
			var err error
			bytesWritten, lastProgressAt, err = writeTarFileChunk(
				outFile, stream, buf[:n], totalSize, progressInterval, bytesWritten, lastProgressAt,
			)
			if err != nil {
				return 0, err
			}
		}
		if readErr == io.EOF {
			return bytesWritten, nil
		}
		if readErr != nil {
			_ = outFile.Close()
			return 0, fmt.Errorf("failed to read tar content (read %d of %d bytes): %w",
				bytesWritten, totalSize, readErr)
		}
	}
}

func writeTarFileChunk(
	outFile *os.File,
	stream pbv1.ActionService_DownloadFileServer,
	data []byte,
	totalSize, progressInterval, bytesWritten, lastProgressAt int64,
) (int64, int64, error) {
	if _, err := outFile.Write(data); err != nil {
		_ = outFile.Close()
		return 0, 0, fmt.Errorf("failed to write to local file (wrote %d of %d bytes): %w",
			bytesWritten, totalSize, err)
	}
	bytesWritten += int64(len(data))
	if bytesWritten-lastProgressAt < progressInterval {
		return bytesWritten, lastProgressAt, nil
	}
	lastProgressAt = bytesWritten
	if ctx := stream.Context(); ctx.Err() != nil {
		_ = outFile.Close()
		return 0, 0, ctx.Err()
	}
	if err := stream.Send(&pbv1.FileChunk{Offset: bytesWritten, TotalSize: totalSize}); err != nil {
		_ = outFile.Close()
		return 0, 0, fmt.Errorf("failed to send progress: %w", err)
	}
	return bytesWritten, lastProgressAt, nil
}

// mapDownloadError maps download errors to appropriate gRPC status codes.
//
// Parameters:
//   - err: Original error
//   - stderr: Stderr output from tar command
//
// Returns:
//   - error: gRPC error with appropriate status code
func (fch *FileCopyHandler) mapDownloadError(err error, stderr string) error {
	errMsg := err.Error()
	stderrLower := strings.ToLower(stderr)

	// Check stderr for common tar errors
	if strings.Contains(stderrLower, "no such file") ||
		strings.Contains(stderrLower, "not found") {
		return status.Errorf(codes.NotFound, "file not found: %v", err)
	}

	if strings.Contains(stderrLower, "permission denied") ||
		strings.Contains(stderrLower, "operation not permitted") {
		return status.Errorf(codes.PermissionDenied, "permission denied: %v", err)
	}

	if strings.Contains(stderrLower, "is a directory") {
		return status.Errorf(codes.InvalidArgument, "source is a directory, not a file: %v", err)
	}

	// Check error message
	if strings.Contains(strings.ToLower(errMsg), "not found") {
		return status.Errorf(codes.NotFound, "resource not found: %v", err)
	}

	if strings.Contains(strings.ToLower(errMsg), "invalid") {
		return status.Errorf(codes.InvalidArgument, "invalid argument: %v", err)
	}

	// Default to Internal error
	if stderr != "" {
		return status.Errorf(codes.Internal, "download failed: %v (stderr: %s)", err, stderr)
	}
	return status.Errorf(codes.Internal, "download failed: %v", err)
}
