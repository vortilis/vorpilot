// Package service implements gRPC upload file chunk handlers.
//
// This file implements UploadFileChunk RPC - gRPC-Web compatible file upload
// using sequential unary calls instead of client streaming.
//
// Architecture:
// - First chunk creates session and may contain data
// - Subsequent chunks append data to session temp file
// - Last chunk triggers finalization (tar to pod)
package service

import (
	"context"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// UploadFileChunk handles single chunk upload (gRPC-Web compatible)
//
// This method implements unary RPC approach for file uploads, replacing
// client streaming which is not supported by gRPC-Web.
//
// Flow:
//  1. First chunk (session_id=""): Create session, optionally append data
//  2. Subsequent chunks (session_id set): Append data to temp file
//  3. Last chunk (is_last=true): Finalize upload (tar to pod)
//
// Parameters:
//   - ctx: Request context
//   - req: UploadChunkRequest with session_id and chunk data
//
// Returns:
//   - UploadChunkResponse: session_id, bytes_written, final_response (if last)
//   - error: gRPC error with appropriate status code
//
// Error codes:
//   - InvalidArgument: Missing metadata or invalid chunk data
//   - NotFound: Session not found
//   - FailedPrecondition: Session in invalid state
//   - ResourceExhausted: Max concurrent sessions reached
//   - Internal: Temp file errors or Kubernetes API errors
//   - DataLoss: File size mismatch
func (s *ActionService) UploadFileChunk(
	ctx context.Context,
	req *pbv1.UploadChunkRequest,
) (*pbv1.UploadChunkResponse, error) {
	s.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]any{
		"session_id":   req.SessionId,
		"has_metadata": req.Chunk != nil && req.Chunk.Metadata != nil,
		"data_size":    getChunkDataSize(req),
		"is_last":      req.Chunk != nil && req.Chunk.IsLast,
	}).Debug("UploadFileChunk request received")

	// Check if upload session manager is available
	if s.uploadSessionManager == nil {
		s.logger.TypedError(logpkg.LogTypeGRPC, "Upload session manager not initialized")
		return nil, status.Error(codes.Internal, "upload session manager not available")
	}

	// Case 1: First chunk (session_id empty, metadata present)
	if req.SessionId == "" {
		return s.handleFirstChunk(ctx, req)
	}

	// Case 2: Subsequent chunks (session_id present)
	return s.handleSubsequentChunk(ctx, req)
}

// handleFirstChunk handles first chunk with metadata
func (s *ActionService) handleFirstChunk(
	ctx context.Context,
	req *pbv1.UploadChunkRequest,
) (*pbv1.UploadChunkResponse, error) {
	// Validate metadata present
	if req.Chunk == nil || req.Chunk.Metadata == nil {
		return nil, status.Error(codes.InvalidArgument,
			"first chunk must contain metadata")
	}

	metadata := req.Chunk.Metadata

	// Validate metadata fields
	if err := s.validateUploadMetadata(metadata); err != nil {
		return nil, err
	}

	// Create session
	session, err := s.uploadSessionManager.CreateSession(metadata)
	if err != nil {
		return nil, err
	}

	sessionID := session.SessionID()

	s.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]any{
		"session_id":       sessionID,
		"cluster_id":       metadata.ClusterId,
		"namespace":        metadata.Namespace,
		"pod_name":         metadata.PodName,
		"destination_path": metadata.DestinationPath,
		"file_size":        metadata.FileSize,
	}).Info("Created upload session from first chunk")

	// If first chunk has data, append it
	var bytesWritten int64 = 0
	if len(req.Chunk.Data) > 0 {
		bytesWritten, err = s.uploadSessionManager.AppendChunk(
			sessionID,
			req.Chunk.Data,
			req.Chunk.IsLast,
		)
		if err != nil {
			return nil, err
		}
	}

	// If single chunk file (is_last=true in first chunk)
	if req.Chunk.IsLast {
		finalResponse, err := s.uploadSessionManager.FinalizeSession(ctx, sessionID)
		if err != nil {
			return nil, err
		}

		// For local path mode, bytesWritten is 0 (AppendChunk was skipped).
		// Get actual value from session which was set in CreateSession.
		actualBytesWritten := bytesWritten
		if actualBytesWritten == 0 {
			if sess, sessErr := s.uploadSessionManager.GetSession(sessionID); sessErr == nil && sess != nil {
				actualBytesWritten = sess.BytesWritten()
			}
		}

		return &pbv1.UploadChunkResponse{
			SessionId:     sessionID,
			BytesWritten:  actualBytesWritten,
			FinalResponse: finalResponse,
		}, nil
	}

	// Return session ID for subsequent chunks
	return &pbv1.UploadChunkResponse{
		SessionId:     sessionID,
		BytesWritten:  bytesWritten,
		FinalResponse: nil,
	}, nil
}

// handleSubsequentChunk handles subsequent chunks with session_id
func (s *ActionService) handleSubsequentChunk(
	ctx context.Context,
	req *pbv1.UploadChunkRequest,
) (*pbv1.UploadChunkResponse, error) {
	sessionID := req.SessionId

	// Validate chunk data present
	if req.Chunk == nil || len(req.Chunk.Data) == 0 {
		if req.Chunk != nil && req.Chunk.IsLast {
			return s.finalizeEmptyUploadChunk(ctx, sessionID)
		}

		return nil, status.Error(codes.InvalidArgument,
			"chunk data is required for subsequent chunks")
	}

	// Append chunk
	bytesWritten, err := s.uploadSessionManager.AppendChunk(
		sessionID,
		req.Chunk.Data,
		req.Chunk.IsLast,
	)
	if err != nil {
		return nil, err
	}

	// If last chunk, finalize
	if req.Chunk.IsLast {
		finalResponse, err := s.uploadSessionManager.FinalizeSession(ctx, sessionID)
		if err != nil {
			return nil, err
		}

		return &pbv1.UploadChunkResponse{
			SessionId:     sessionID,
			BytesWritten:  bytesWritten,
			FinalResponse: finalResponse,
		}, nil
	}

	// Return progress
	return &pbv1.UploadChunkResponse{
		SessionId:     sessionID,
		BytesWritten:  bytesWritten,
		FinalResponse: nil,
	}, nil
}

func (s *ActionService) finalizeEmptyUploadChunk(
	ctx context.Context,
	sessionID string,
) (*pbv1.UploadChunkResponse, error) {
	finalResponse, err := s.uploadSessionManager.FinalizeSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	uploadSession, _ := s.uploadSessionManager.GetSession(sessionID)
	var bytesWritten int64
	if uploadSession != nil {
		bytesWritten = uploadSession.BytesWritten()
	}
	return &pbv1.UploadChunkResponse{
		SessionId: sessionID, BytesWritten: bytesWritten, FinalResponse: finalResponse,
	}, nil
}

// validateUploadMetadata validates metadata from first chunk
func (s *ActionService) validateUploadMetadata(metadata *pbv1.FileMetadata) error {
	if metadata.ClusterId == "" {
		return status.Error(codes.InvalidArgument, "cluster_id is required")
	}
	if metadata.Namespace == "" {
		return status.Error(codes.InvalidArgument, "namespace is required")
	}
	if metadata.PodName == "" {
		return status.Error(codes.InvalidArgument, "pod_name is required")
	}
	if metadata.DestinationPath == "" {
		return status.Error(codes.InvalidArgument, "destination_path is required")
	}
	if metadata.FileSize <= 0 {
		return status.Error(codes.InvalidArgument, "file_size must be > 0")
	}
	if metadata.FileName == "" {
		return status.Error(codes.InvalidArgument, "file_name is required")
	}

	return nil
}

// getChunkDataSize safely gets chunk data size
func getChunkDataSize(req *pbv1.UploadChunkRequest) int {
	if req.Chunk == nil {
		return 0
	}
	return len(req.Chunk.Data)
}
