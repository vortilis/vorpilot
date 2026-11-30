// Package operations provides chunked streaming utilities for file copy.
//
// This file implements ChunkWriter - utility for writing file data to gRPC stream
// in chunks with metadata and progress tracking.
//
// Features:
// - Configurable chunk size (4KB - 1MB)
// - Metadata in first chunk (file name, size, modified time)
// - Progress tracking (offset, total_size)
// - Automatic last chunk detection
// - Error handling for stream failures
//
// Memory efficiency:
// - No buffering of entire file
// - Reuses chunk buffer for each write
// - Immediate stream send (no internal buffering)
package operations

import (
	"fmt"
	"io"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"
	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// ChunkWriter writes file data to gRPC stream in chunks.
// Handles metadata, progress tracking, and stream sending.
type ChunkWriter struct {
	stream    pbv1.ActionService_DownloadFileServer
	chunkSize int32
	offset    int64
	totalSize int64
	sentFirst bool
	logger    *logpkg.Logger
	startTime time.Time
}

// NewChunkWriter creates a new ChunkWriter.
//
// Parameters:
//   - stream: gRPC stream for sending file chunks
//   - chunkSize: Size of each chunk in bytes (4KB - 1MB)
//   - logger: Logger for debug/error logging
//
// Returns:
//   - *ChunkWriter: Initialized chunk writer
func NewChunkWriter(
	stream pbv1.ActionService_DownloadFileServer,
	chunkSize int32,
	logger *logpkg.Logger,
) *ChunkWriter {
	return &ChunkWriter{
		stream:    stream,
		chunkSize: chunkSize,
		offset:    0,
		totalSize: 0,
		sentFirst: false,
		logger:    logger,
		startTime: time.Now(),
	}
}

// WriteMetadata sends first chunk with file metadata.
//
// Parameters:
//   - fileName: Name of the file (without path)
//   - fileSize: Total file size in bytes
//   - modTime: File modification time
//
// Returns:
//   - error: Error if stream send fails
//
// Must be called before WriteChunk.
func (cw *ChunkWriter) WriteMetadata(fileName string, fileSize int64, modTime time.Time) error {
	if cw.sentFirst {
		return fmt.Errorf("metadata already sent")
	}

	cw.totalSize = fileSize

	// Create first chunk with metadata
	firstChunk := &pbv1.FileChunk{
		Metadata: &pbv1.FileMetadata{
			FileName:     fileName,
			FileSize:     fileSize,
			ModifiedTime: timestamppb.New(modTime),
		},
		Data:      nil, // No data in first chunk
		Offset:    0,
		TotalSize: fileSize,
		IsLast:    fileSize == 0, // If empty file, mark as last
	}

	cw.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"file_name":  fileName,
		"file_size":  fileSize,
		"chunk_size": cw.chunkSize,
	}).Info("Sending file metadata chunk")

	// Send metadata chunk
	if err := cw.stream.Send(firstChunk); err != nil {
		return fmt.Errorf("failed to send metadata chunk: %w", err)
	}

	cw.sentFirst = true
	return nil
}

// WriteChunk reads data from reader and sends chunks to stream.
//
// Parameters:
//   - reader: Source reader (typically tar stream)
//
// Returns:
//   - error: Error if read or stream send fails
//
// Reads data in chunks and sends each chunk to stream.
// Sets is_last flag on final chunk.
// Updates offset for progress tracking.
func (cw *ChunkWriter) WriteChunk(reader io.Reader) error {
	if !cw.sentFirst {
		return fmt.Errorf("metadata must be sent first")
	}

	// Allocate chunk buffer (reused for each chunk)
	buffer := make([]byte, cw.chunkSize)
	chunkCount := 0

	for {
		// Read chunk from source
		n, err := reader.Read(buffer)
		if err != nil && err != io.EOF {
			return fmt.Errorf("failed to read chunk: %w", err)
		}

		// If no data read, we're done
		// This happens when reader returns (0, io.EOF) or (0, nil)
		if n == 0 {
			break
		}

		chunkCount++

		// Determine if this is the last chunk
		// It's last if we got EOF on this read
		isLast := (err == io.EOF)

		// Copy data to avoid buffer reuse issues
		// (buffer is reused in next iteration, so we need to make a copy)
		dataCopy := make([]byte, n)
		copy(dataCopy, buffer[:n])

		// Create data chunk
		chunk := &pbv1.FileChunk{
			Metadata:  nil, // Metadata only in first chunk
			Data:      dataCopy,
			Offset:    cw.offset,
			TotalSize: cw.totalSize,
			IsLast:    isLast,
		}

		// Send chunk
		if err := cw.stream.Send(chunk); err != nil {
			return fmt.Errorf("failed to send chunk %d: %w", chunkCount, err)
		}

		// Update offset
		cw.offset += int64(n)

		// Log progress periodically (every 100 chunks)
		if chunkCount%100 == 0 {
			cw.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
				"chunks_sent": chunkCount,
				"bytes_sent":  cw.offset,
				"total_size":  cw.totalSize,
				"progress":    fmt.Sprintf("%.1f%%", float64(cw.offset)/float64(cw.totalSize)*100),
			}).Debug("File download progress")
		}

		// If we got EOF, we're done
		// Don't break immediately - we've already sent the chunk with IsLast=true
		if err == io.EOF {
			break
		}
	}

	duration := time.Since(cw.startTime)

	cw.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"total_chunks": chunkCount,
		"total_bytes":  cw.offset,
		"duration_ms":  duration.Milliseconds(),
		"throughput":   fmt.Sprintf("%.2f MB/s", float64(cw.offset)/(1024*1024)/duration.Seconds()),
	}).Info("File download completed")

	return nil
}

// GetBytesWritten returns total bytes written so far.
func (cw *ChunkWriter) GetBytesWritten() int64 {
	return cw.offset
}

// GetDuration returns time elapsed since ChunkWriter creation.
func (cw *ChunkWriter) GetDuration() time.Duration {
	return time.Since(cw.startTime)
}
