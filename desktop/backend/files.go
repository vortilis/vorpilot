// files.go - File transfer methods for container file operations via Scout Action API
//
// Provides Wails bindings for file operations:
// - DownloadFile: Stream file from container via Wails events
// - UploadFileChunk: Chunked upload to container (gRPC-Web compatible)
// - DownloadFileToDisk / UploadFileFromPath: the file browser's transfers,
//   cancelled by CancelDownload / CancelUpload (file_transfers.go)
//
// CRITICAL: Uses []int for byte arrays (not []byte) for Wails JSON serialization.
// Go's []byte serializes to base64 string, breaking binary data.
// Exception: FileChunk.DataBase64 uses explicit base64 to reduce WebKit GC pressure.
// Pattern from session.go

package backend

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/google/uuid"
	"github.com/wailsapp/wails/v2/pkg/runtime"
	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

// === Download Types ===

// DownloadFileRequest - request from frontend
// Matches proto DownloadFileRequest (action.proto:648-670)
type DownloadFileRequest struct {
	ClusterID  string `json:"clusterId"`
	Namespace  string `json:"namespace"`
	PodName    string `json:"podName"`
	Container  string `json:"container"`
	SourcePath string `json:"sourcePath"`
	ChunkSize  int32  `json:"chunkSize,omitempty"` // optional, default 32KB (32768), range 16-256KB
}

// FileChunkEvent - emitted via Wails events for download progress
// Event name: scout:file:chunk
type FileChunkEvent struct {
	SessionID string `json:"sessionId"`
	Data      []int  `json:"data"`      // []byte as []int for Wails JSON serialization
	Offset    int64  `json:"offset"`    // byte offset in file
	TotalSize int64  `json:"totalSize"` // total file size (from metadata)
	IsLast    bool   `json:"isLast"`
	FileName  string `json:"fileName"` // from metadata (first chunk only has this populated)
}

// FileCompleteEvent - emitted when download completes
// Event name: scout:file:complete
type FileCompleteEvent struct {
	SessionID  string `json:"sessionId"`
	TotalBytes int64  `json:"totalBytes"`
	FilePath   string `json:"filePath,omitempty"` // populated by DownloadFileToDisk only
}

// FileProgressEvent - emitted per chunk in DownloadFileToDisk (no data, progress only)
// Event name: scout:file:progress
type FileProgressEvent struct {
	SessionID    string `json:"sessionId"`
	BytesWritten int64  `json:"bytesWritten"`
	TotalSize    int64  `json:"totalSize"` // 0 if unknown
	FileName     string `json:"fileName"`
}

// FileErrorEvent - emitted on download error
// Event name: scout:file:error
type FileErrorEvent struct {
	SessionID string `json:"sessionId"`
	Error     string `json:"error"`
}

// === Upload Types ===

// UploadChunkRequest - request for uploading one chunk
// Matches proto UploadChunkRequest (action.proto:742-759)
type UploadChunkRequest struct {
	SessionID string    `json:"sessionId"` // empty for first chunk
	Chunk     FileChunk `json:"chunk"`
}

// FileChunk - chunk data for upload
// Matches proto FileChunk (action.proto:674-695)
// DataBase64 preferred over Data — single string vs 393K JSValues per 384KB chunk.
type FileChunk struct {
	Metadata   *FileMetadata `json:"metadata,omitempty"`   // only first chunk
	Data       []int         `json:"data,omitempty"`       // chunk data as []int (legacy, kept for backward compat)
	DataBase64 string        `json:"dataBase64,omitempty"` // chunk data as base64 — preferred (reduces WebKit GC pressure)
	Offset     int64         `json:"offset"`
	TotalSize  int64         `json:"totalSize"`
	IsLast     bool          `json:"isLast"`
}

// FileMetadata - metadata for upload (first chunk only)
// Matches proto FileMetadata (action.proto:698-733)
type FileMetadata struct {
	FileName        string `json:"fileName"`
	FileSize        int64  `json:"fileSize"`
	ClusterID       string `json:"clusterId,omitempty"`
	Namespace       string `json:"namespace,omitempty"`
	PodName         string `json:"podName,omitempty"`
	Container       string `json:"container,omitempty"`
	DestinationPath string `json:"destinationPath,omitempty"`
}

// UploadChunkResponse - response for upload chunk
// Matches proto UploadChunkResponse (action.proto:763-777)
type UploadChunkResponse struct {
	SessionID     string               `json:"sessionId"`
	BytesWritten  int64                `json:"bytesWritten"`
	FinalResponse *UploadFinalResponse `json:"finalResponse,omitempty"` // only for last chunk
}

// UploadFinalResponse - final response for upload
// Matches proto UploadFileResponse (action.proto:780-798)
type UploadFinalResponse struct {
	Status          string `json:"status"` // "SUCCESS" | "FAILED"
	BytesWritten    int64  `json:"bytesWritten"`
	DestinationPath string `json:"destinationPath,omitempty"`
	ErrorMessage    string `json:"errorMessage,omitempty"`
}

// UploadFromPathRequest — upload file by local filesystem path.
// Embedded mode only: Scout reads file directly, no temp file.
type UploadFromPathRequest struct {
	LocalPath       string `json:"localPath"` // Absolute path to file on host
	ClusterID       string `json:"clusterId"`
	Namespace       string `json:"namespace"`
	PodName         string `json:"podName"`
	Container       string `json:"container,omitempty"`
	DestinationPath string `json:"destinationPath"` // Target path in pod
	// OperationID (optional, unique per call) lets CancelUpload end the call.
	OperationID string `json:"operationId,omitempty"`
}

// UploadFromPathResponse — result of path-based upload.
type UploadFromPathResponse struct {
	Success      bool   `json:"success"`
	BytesWritten int64  `json:"bytesWritten"`
	Error        string `json:"error,omitempty"`
}

// Chunk size constant - 256KB (larger chunks reduce gRPC round-trips and increase Scout exec→tar buffer)
const defaultChunkSize = 256 * 1024

// === Wails-exposed methods ===

// DownloadFile initiates file download from container.
// Returns sessionId immediately, streams chunks via Wails events:
// - scout:file:chunk: FileChunkEvent for each chunk
// - scout:file:complete: FileCompleteEvent on success
// - scout:file:error: FileErrorEvent on failure
func (b *ScoutBackend) DownloadFile(req DownloadFileRequest) string {
	// Generate unique session ID for tracking
	sessionID := uuid.New().String()

	// Determine chunk size
	chunkSize := req.ChunkSize
	if chunkSize <= 0 {
		chunkSize = defaultChunkSize
	}

	// Create gRPC request
	protoReq := &scoutv1.DownloadFileRequest{
		ClusterId:  req.ClusterID,
		Namespace:  req.Namespace,
		PodName:    req.PodName,
		Container:  req.Container,
		SourcePath: req.SourcePath,
		ChunkSize:  chunkSize,
	}

	// Recorded for CancelDownload; sessionID is a fresh UUID, never in flight.
	ctx, end, _ := b.transfers.start(b.serverCtx, downloadKey(sessionID))

	// Start streaming goroutine
	go func() {
		defer end()

		// Call Scout DownloadFile (server streaming)
		stream, err := b.actionClient.DownloadFile(ctx, protoReq)
		if err != nil {
			runtime.EventsEmit(b.wailsCtx, "scout:file:error", FileErrorEvent{
				SessionID: sessionID,
				Error:     err.Error(),
			})
			return
		}

		var totalBytes int64
		var fileName string

		for {
			chunk, err := stream.Recv()
			if err != nil {
				// Check if context cancelled (intentional stop)
				if ctx.Err() != nil {
					return
				}
				runtime.EventsEmit(b.wailsCtx, "scout:file:error", FileErrorEvent{
					SessionID: sessionID,
					Error:     err.Error(),
				})
				return
			}

			// Extract metadata from first chunk
			if chunk.Metadata != nil {
				fileName = chunk.Metadata.FileName
			}

			// Track total bytes received
			if len(chunk.Data) > 0 {
				totalBytes += int64(len(chunk.Data))
			}

			// Emit chunk event
			runtime.EventsEmit(b.wailsCtx, "scout:file:chunk", FileChunkEvent{
				SessionID: sessionID,
				Data:      bytesToInts(chunk.Data),
				Offset:    chunk.Offset,
				TotalSize: chunk.TotalSize,
				IsLast:    chunk.IsLast,
				FileName:  fileName,
			})

			// Check for last chunk
			if chunk.IsLast {
				runtime.EventsEmit(b.wailsCtx, "scout:file:complete", FileCompleteEvent{
					SessionID:  sessionID,
					TotalBytes: totalBytes,
				})
				return
			}
		}
	}()

	return sessionID
}

// DownloadFileToDisk downloads a file from container directly to ~/Downloads/.
// Unlike DownloadFile, no data passes through JavaScript — only progress events.
// Events emitted:
//
//	scout:file:progress — FileProgressEvent per chunk
//	scout:file:complete — FileCompleteEvent{SessionID, TotalBytes, FilePath} on success
//	scout:file:error   — FileErrorEvent on failure
func (b *ScoutBackend) DownloadFileToDisk(req DownloadFileRequest) string {
	sessionID := uuid.New().String()

	chunkSize := req.ChunkSize
	if chunkSize <= 0 {
		chunkSize = defaultChunkSize
	}

	protoReq := &scoutv1.DownloadFileRequest{
		ClusterId:  req.ClusterID,
		Namespace:  req.Namespace,
		PodName:    req.PodName,
		Container:  req.Container,
		SourcePath: req.SourcePath,
		ChunkSize:  chunkSize,
	}

	// Recorded for CancelDownload, as in DownloadFile above. A cancelled
	// download emits no event: the frontend has settled it already.
	ctx, end, _ := b.transfers.start(b.serverCtx, downloadKey(sessionID))

	go func() {
		defer end()

		downloadsPath := b.GetDownloadsPath()
		if downloadsPath == "" {
			runtime.EventsEmit(b.wailsCtx, "scout:file:error", FileErrorEvent{
				SessionID: sessionID,
				Error:     "could not determine Downloads folder",
			})
			return
		}

		// Embedded mode optimization: pass local .tmp path to Scout,
		// receive only progress messages (no chunk data).
		if b.isLocalDownloadEnabled() {
			b.downloadFileToDiskLocal(ctx, req, sessionID, downloadsPath, chunkSize)
			return
		}

		// Standard mode: Scout streams chunk data, the app writes to disk
		stream, err := b.actionClient.DownloadFile(ctx, protoReq)
		if err != nil {
			runtime.EventsEmit(b.wailsCtx, "scout:file:error", FileErrorEvent{
				SessionID: sessionID, Error: err.Error(),
			})
			return
		}

		var (
			outFile    *os.File
			tmpPath    string
			finalPath  string
			totalBytes int64
			fileName   string
		)

		for {
			chunk, err := stream.Recv()
			if err != nil {
				// io.EOF = stream closed normally (expected after IsLast,
				// but also possible if server closes without IsLast flag).
				// If we have data, finalize the file; otherwise treat as error.
				if err == io.EOF {
					if outFile != nil && totalBytes > 0 {
						if err := finishDownload(ctx, outFile, tmpPath, finalPath); err != nil {
							b.emitDownloadFailure(sessionID, err)
							return
						}
						runtime.EventsEmit(b.wailsCtx, "scout:file:complete", FileCompleteEvent{
							SessionID:  sessionID,
							TotalBytes: totalBytes,
							FilePath:   finalPath,
						})
						return
					}
					// EOF with no data — emit complete with 0 bytes so JS Promise resolves
					// (silent return would leave the Promise hanging indefinitely); an
					// empty temporary file opened by a data-less first chunk is removed.
					if outFile != nil {
						discardDownload(outFile, tmpPath)
					}
					runtime.EventsEmit(b.wailsCtx, "scout:file:complete", FileCompleteEvent{
						SessionID:  sessionID,
						TotalBytes: 0,
					})
					return
				}
				if outFile != nil {
					discardDownload(outFile, tmpPath)
				}
				if ctx.Err() != nil {
					return // cancelled
				}
				runtime.EventsEmit(b.wailsCtx, "scout:file:error", FileErrorEvent{
					SessionID: sessionID, Error: err.Error(),
				})
				return
			}

			// Open tmp file on first chunk (after we have the fileName)
			if outFile == nil {
				if chunk.Metadata != nil {
					fileName = chunk.Metadata.FileName
				}
				if fileName == "" {
					// Fallback: derive from SourcePath
					fileName = filepath.Base(req.SourcePath)
				}
				targetPath := uniqueFilePath(filepath.Join(downloadsPath, fileName))
				finalPath = targetPath
				tmpPath = targetPath + ".tmp"
				outFile, err = os.Create(tmpPath)
				if err != nil {
					runtime.EventsEmit(b.wailsCtx, "scout:file:error", FileErrorEvent{
						SessionID: sessionID, Error: fmt.Sprintf("failed to create file: %v", err),
					})
					return
				}
			}

			// Write chunk to disk
			if len(chunk.Data) > 0 {
				if _, err := outFile.Write(chunk.Data); err != nil {
					discardDownload(outFile, tmpPath)
					runtime.EventsEmit(b.wailsCtx, "scout:file:error", FileErrorEvent{
						SessionID: sessionID, Error: fmt.Sprintf("failed to write chunk: %v", err),
					})
					return
				}
				totalBytes += int64(len(chunk.Data))
			}

			// Emit progress (no data)
			runtime.EventsEmit(b.wailsCtx, "scout:file:progress", FileProgressEvent{
				SessionID:    sessionID,
				BytesWritten: totalBytes,
				TotalSize:    chunk.TotalSize,
				FileName:     fileName,
			})

			if chunk.IsLast {
				if err := finishDownload(ctx, outFile, tmpPath, finalPath); err != nil {
					b.emitDownloadFailure(sessionID, err)
					return
				}
				runtime.EventsEmit(b.wailsCtx, "scout:file:complete", FileCompleteEvent{
					SessionID:  sessionID,
					TotalBytes: totalBytes,
					FilePath:   finalPath,
				})
				return
			}
		}
	}()

	return sessionID
}

// errDownloadCancelled: the download was cancelled while its end was already
// on the way — grpc-go still hands out messages buffered before the cancel.
// Its file is removed and nothing is emitted: the frontend has reported the
// cancel ("not saved") already.
var errDownloadCancelled = errors.New("download cancelled")

// finishDownload closes a download's temporary file and moves it to its final
// name. A failed close means the data may not have reached the disk, so the
// file is removed and the download fails instead of being reported complete.
func finishDownload(ctx context.Context, f *os.File, tmpPath, finalPath string) error {
	if err := f.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("failed to write file: %w", err)
	}
	return keepDownload(ctx, tmpPath, finalPath)
}

// keepDownload moves a complete download's temporary file to its final name,
// unless the download was cancelled meanwhile (errDownloadCancelled).
func keepDownload(ctx context.Context, tmpPath, finalPath string) error {
	if ctx.Err() != nil {
		_ = os.Remove(tmpPath)
		return errDownloadCancelled
	}
	if err := os.Rename(tmpPath, finalPath); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("failed to finalize file: %w", err)
	}
	return nil
}

// emitDownloadFailure reports a failed download to the frontend; a cancelled
// one is not reported.
func (b *ScoutBackend) emitDownloadFailure(sessionID string, err error) {
	if errors.Is(err, errDownloadCancelled) {
		return
	}
	runtime.EventsEmit(b.wailsCtx, "scout:file:error", FileErrorEvent{
		SessionID: sessionID, Error: err.Error(),
	})
}

// discardDownload closes and removes the temporary file of a download that has
// already failed; both are best effort, the failure is reported by the caller.
func discardDownload(f *os.File, tmpPath string) {
	_ = f.Close()
	_ = os.Remove(tmpPath)
}

// CancelDownload cancels an ongoing download by session ID; its temporary
// file is removed. Unknown or finished IDs are a no-op.
func (b *ScoutBackend) CancelDownload(sessionID string) {
	b.transfers.cancel(downloadKey(sessionID))
}

// CancelUpload cancels an UploadFileFromPath call by its OperationID: the
// call returns with an error and Scout's exec into the pod ends. What the
// pod's tar already wrote stays there. Unknown or finished IDs are a no-op.
func (b *ScoutBackend) CancelUpload(operationID string) {
	b.transfers.cancel(uploadKey(operationID))
}

// UploadFileChunk uploads a single chunk of a file.
// First chunk must have Metadata populated with target info.
// Returns session ID (created by server on first chunk) and progress info.
// Final chunk (IsLast=true) returns FinalResponse with status.
func (b *ScoutBackend) UploadFileChunk(req UploadChunkRequest) UploadChunkResponse {
	// Last chunk triggers FinalizeSession (tar xf to pod) — needs proportional timeout.
	// Regular chunks: 30s. Last chunk: max(30s, totalSize / 10MB * 10s), capped at 10min.
	timeout := 30 * time.Second
	if req.Chunk.IsLast && req.Chunk.TotalSize > 0 {
		proportional := time.Duration(req.Chunk.TotalSize/(10<<20)) * 10 * time.Second
		if proportional > timeout {
			timeout = proportional
		}
		if timeout > 10*time.Minute {
			timeout = 10 * time.Minute
		}
	}
	ctx, cancel := context.WithTimeout(b.serverCtx, timeout)
	defer cancel()

	// Decode chunk data: prefer base64 (1 string) over []int (393K JSValues per 384KB chunk).
	// Base64 reduces WebKit GC pressure ~6-7× during bulk uploads of large files.
	chunkData, err := decodeChunkData(req.Chunk)
	if err != nil {
		return UploadChunkResponse{
			SessionID: req.SessionID,
			FinalResponse: &UploadFinalResponse{
				Status:       "FAILED",
				ErrorMessage: fmt.Sprintf("invalid base64 chunk data: %v", err),
			},
		}
	}

	// Build proto FileChunk
	protoChunk := &scoutv1.FileChunk{
		Data:      chunkData,
		Offset:    req.Chunk.Offset,
		TotalSize: req.Chunk.TotalSize,
		IsLast:    req.Chunk.IsLast,
	}

	// First chunk: include metadata
	if req.Chunk.Metadata != nil {
		protoChunk.Metadata = &scoutv1.FileMetadata{
			FileName:        req.Chunk.Metadata.FileName,
			FileSize:        req.Chunk.Metadata.FileSize,
			ClusterId:       req.Chunk.Metadata.ClusterID,
			Namespace:       req.Chunk.Metadata.Namespace,
			PodName:         req.Chunk.Metadata.PodName,
			Container:       req.Chunk.Metadata.Container,
			DestinationPath: req.Chunk.Metadata.DestinationPath,
		}
	}

	// Build proto request
	protoReq := &scoutv1.UploadChunkRequest{
		SessionId: req.SessionID,
		Chunk:     protoChunk,
	}

	// Call Scout UploadFileChunk (unary RPC)
	resp, err := b.actionClient.UploadFileChunk(ctx, protoReq)
	if err != nil {
		return UploadChunkResponse{
			SessionID: req.SessionID,
			FinalResponse: &UploadFinalResponse{
				Status:       "FAILED",
				ErrorMessage: err.Error(),
			},
		}
	}

	// Map response
	result := UploadChunkResponse{
		SessionID:    resp.SessionId,
		BytesWritten: resp.BytesWritten,
	}

	// Map final response if present (last chunk)
	if resp.FinalResponse != nil {
		status := "SUCCESS"
		if resp.FinalResponse.Status == scoutv1.UploadFileResponse_FAILED {
			status = "FAILED"
		}
		result.FinalResponse = &UploadFinalResponse{
			Status:          status,
			BytesWritten:    resp.FinalResponse.BytesWritten,
			DestinationPath: resp.FinalResponse.DestinationPath,
			ErrorMessage:    resp.FinalResponse.ErrorMessage,
		}
	}

	return result
}

// UploadFileFromPath uploads file to pod by reading directly from host path.
// Embedded mode optimization: no JS chunking, no temp file.
// Sends single UploadFileChunk RPC with local_file_path in metadata.
func (b *ScoutBackend) UploadFileFromPath(req UploadFromPathRequest) UploadFromPathResponse {
	// 1. Validate local file exists and get size
	info, err := os.Stat(req.LocalPath)
	if err != nil {
		return UploadFromPathResponse{Error: fmt.Sprintf("file not found: %v", err)}
	}
	if info.IsDir() {
		return UploadFromPathResponse{Error: "path is a directory, not a file"}
	}
	fileSize := info.Size()

	// 2. Proportional timeout: max(30s, fileSize / 10MB * 10s), capped at 10min
	timeout := 30 * time.Second
	if fileSize > 0 {
		proportional := time.Duration(fileSize/(10<<20)) * 10 * time.Second
		if proportional > timeout {
			timeout = proportional
		}
		if timeout > 10*time.Minute {
			timeout = 10 * time.Minute
		}
	}
	parent := b.serverCtx
	if req.OperationID != "" {
		transferCtx, end, ok := b.transfers.start(b.serverCtx, uploadKey(req.OperationID))
		defer end()
		if !ok {
			return UploadFromPathResponse{Error: "an upload with this operation ID is already in progress"}
		}
		parent = transferCtx
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()

	// 3. Single UploadFileChunk RPC — Scout reads from localFilePath
	protoReq := &scoutv1.UploadChunkRequest{
		Chunk: &scoutv1.FileChunk{
			Metadata: &scoutv1.FileMetadata{
				FileName:        filepath.Base(req.LocalPath),
				FileSize:        fileSize,
				ClusterId:       req.ClusterID,
				Namespace:       req.Namespace,
				PodName:         req.PodName,
				Container:       req.Container,
				DestinationPath: req.DestinationPath,
				LocalFilePath:   req.LocalPath,
			},
			TotalSize: fileSize,
			IsLast:    true, // Immediate finalization — no chunks to accumulate
		},
	}

	resp, err := b.actionClient.UploadFileChunk(ctx, protoReq)
	if err != nil {
		if errors.Is(parent.Err(), context.Canceled) {
			return UploadFromPathResponse{Error: "upload cancelled"}
		}
		// No sanitizeError in Go — use err.Error() directly, as UploadFileChunk does
		return UploadFromPathResponse{Error: err.Error()}
	}

	// Check final response — enum is UploadFileResponse_FAILED (not UploadStatus),
	// as in UploadFileChunk
	if resp.FinalResponse != nil && resp.FinalResponse.Status == scoutv1.UploadFileResponse_FAILED {
		return UploadFromPathResponse{
			Error: resp.FinalResponse.ErrorMessage,
		}
	}

	// BytesWritten from FinalResponse (not top-level resp.BytesWritten), the
	// same mapping as UploadFileChunk's
	bytesWritten := resp.BytesWritten
	if resp.FinalResponse != nil {
		bytesWritten = resp.FinalResponse.BytesWritten
	}

	return UploadFromPathResponse{
		Success:      true,
		BytesWritten: bytesWritten,
	}
}

// SelectFilesForUpload opens native file dialog and returns selected paths.
// Desktop only — called via WailsAdapter.selectFilesForUpload().
func (b *ScoutBackend) SelectFilesForUpload() ([]string, error) {
	// IMPORTANT: use wailsCtx (not serverCtx) — Wails runtime dialogs
	// require the context passed via OnStartup/SetContext.
	// ScoutBackend.wailsCtx is set in SetContext() (scout.go).
	paths, err := runtime.OpenMultipleFilesDialog(b.wailsCtx, runtime.OpenDialogOptions{
		Title: "Select Files to Upload",
	})
	if err != nil {
		return nil, err
	}
	return paths, nil
}

// isLocalDownloadEnabled returns true when embedded mode download optimization is active.
// Scout writes file to disk directly; the app receives only progress messages.
func (b *ScoutBackend) isLocalDownloadEnabled() bool {
	return b.localDownloadEnabled
}

// downloadFileToDiskLocal performs download in embedded mode:
// passes .tmp path to Scout, receives only progress messages (no data).
// Scout writes the file; the app handles rename on success, cleanup on error.
//
// Called from DownloadFileToDisk goroutine — watcher cleanup is handled
// by the caller's defer, so watchKey/myGen are not needed here.
//
// Events emitted (same as standard DownloadFileToDisk):
//
//	scout:file:progress — FileProgressEvent per progress message
//	scout:file:complete — FileCompleteEvent{SessionID, TotalBytes, FilePath} on success
//	scout:file:error   — FileErrorEvent on failure
func (b *ScoutBackend) downloadFileToDiskLocal(
	ctx context.Context,
	req DownloadFileRequest,
	sessionID string,
	downloadsPath string,
	chunkSize int32,
) {
	// Determine file name and paths
	fileName := filepath.Base(req.SourcePath)
	targetPath := uniqueFilePath(filepath.Join(downloadsPath, fileName))
	finalPath := targetPath
	tmpPath := targetPath + ".tmp"

	// Build proto request with local_target_path
	protoReq := &scoutv1.DownloadFileRequest{
		ClusterId:       req.ClusterID,
		Namespace:       req.Namespace,
		PodName:         req.PodName,
		Container:       req.Container,
		SourcePath:      req.SourcePath,
		ChunkSize:       chunkSize, // Controls progress reporting granularity in local mode (Scout sends ~1 message per ChunkSize bytes written)
		LocalTargetPath: tmpPath,
	}

	stream, err := b.actionClient.DownloadFile(ctx, protoReq)
	if err != nil {
		runtime.EventsEmit(b.wailsCtx, "scout:file:error", FileErrorEvent{
			SessionID: sessionID, Error: err.Error(),
		})
		return
	}

	var totalBytes int64

	for {
		chunk, err := stream.Recv()
		if err != nil {
			if err == io.EOF {
				// Fallback: stream closed before is_last — finalize what we have
				if totalBytes > 0 {
					if err := keepDownload(ctx, tmpPath, finalPath); err != nil {
						b.emitDownloadFailure(sessionID, err)
						return
					}
					runtime.EventsEmit(b.wailsCtx, "scout:file:complete", FileCompleteEvent{
						SessionID:  sessionID,
						TotalBytes: totalBytes,
						FilePath:   finalPath,
					})
					return
				}
				// EOF with no data
				runtime.EventsEmit(b.wailsCtx, "scout:file:complete", FileCompleteEvent{
					SessionID:  sessionID,
					TotalBytes: 0,
				})
				return
			}
			// Non-EOF error — Scout may have partially written .tmp.
			// NOTE (Windows): os.Remove may fail if Scout still holds the fd open.
			// On macOS/Linux unlink succeeds with open fd (safe). On Windows this
			// would leave an orphaned .tmp file. If Windows support is added,
			// consider a retry loop or background cleanup sweeper here.
			_ = os.Remove(tmpPath)
			if ctx.Err() != nil {
				return // cancelled
			}
			runtime.EventsEmit(b.wailsCtx, "scout:file:error", FileErrorEvent{
				SessionID: sessionID, Error: err.Error(),
			})
			return
		}

		// First message: update fileName from metadata for progress display.
		// IMPORTANT: Do NOT update tmpPath — Scout is already writing to the
		// original tmpPath sent in the RPC request. Only update finalPath.
		if chunk.Metadata != nil && chunk.Metadata.FileName != "" {
			newFileName := chunk.Metadata.FileName
			if newFileName != fileName {
				fileName = newFileName
				targetPath = uniqueFilePath(filepath.Join(downloadsPath, fileName))
				finalPath = targetPath
			}
		}

		// Progress-only message (data is always empty in local path mode).
		// totalBytes tracks last reported offset — may be 0 if EOF arrives before
		// any progress message (the totalBytes > 0 guard on EOF above prevents
		// renaming an empty file).
		totalBytes = chunk.Offset
		runtime.EventsEmit(b.wailsCtx, "scout:file:progress", FileProgressEvent{
			SessionID:    sessionID,
			BytesWritten: chunk.Offset,
			TotalSize:    chunk.TotalSize,
			FileName:     fileName,
		})

		if chunk.IsLast {
			// Scout finished writing — rename .tmp → final
			if err := keepDownload(ctx, tmpPath, finalPath); err != nil {
				b.emitDownloadFailure(sessionID, err)
				return
			}
			runtime.EventsEmit(b.wailsCtx, "scout:file:complete", FileCompleteEvent{
				SessionID:  sessionID,
				TotalBytes: chunk.Offset,
				FilePath:   finalPath,
			})
			return
		}
	}
}

// decodeChunkData extracts raw bytes from FileChunk.
// Prefers DataBase64 (single string, low GC pressure) over Data ([]int, legacy).
func decodeChunkData(chunk FileChunk) ([]byte, error) {
	if chunk.DataBase64 != "" {
		return base64.StdEncoding.DecodeString(chunk.DataBase64)
	}
	return intsToBytes(chunk.Data), nil
}
