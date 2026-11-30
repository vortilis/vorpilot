// Package operations provides upload session management for chunked file uploads.
//
// This file implements UploadSessionManager - coordinator for upload sessions.
// Manages lifecycle of upload sessions with TTL-based cleanup.
//
// Architecture:
// - Each upload gets unique session ID
// - Chunks accumulated in temp file (per-user os.TempDir()/scout-uploads-<uid>/)
// - Last chunk triggers finalization (tar to pod)
// - TTL cleanup for abandoned sessions
//
// Memory efficiency:
// - Temp files on disk (not in memory)
// - Session structs ~500 bytes each
// - Max 100 concurrent sessions by default
//
// Thread safety:
// - Manager-level RWMutex for sessions map
// - Session-level Mutex for individual session state
package operations

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/config"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// UploadSessionManager manages all active upload sessions
type UploadSessionManager struct {
	sessions map[string]*UploadSession // sessionID → session
	mu       sync.RWMutex
	logger   *logpkg.Logger
	config   *config.UploadSessionConfig
	tempDir  string
	stopChan chan struct{}
	wg       sync.WaitGroup
	fileCopy *FileCopyHandler // For tar execution
}

// NewUploadSessionManager creates a new upload session manager
func NewUploadSessionManager(
	cfg *config.UploadSessionConfig,
	logger *logpkg.Logger,
	fileCopy *FileCopyHandler,
) (*UploadSessionManager, error) {
	// Ensure base temp directory exists
	if err := os.MkdirAll(cfg.TempDir, 0700); err != nil {
		return nil, fmt.Errorf("failed to create temp directory: %w", err)
	}

	// Instance-specific subdirectory for multi-instance isolation.
	// Each Scout process uses pid-{PID}/ to avoid temp file collisions.
	instanceDir := filepath.Join(cfg.TempDir, fmt.Sprintf("pid-%d", os.Getpid()))
	if err := os.MkdirAll(instanceDir, 0700); err != nil {
		return nil, fmt.Errorf("failed to create instance temp directory: %w", err)
	}

	// Cleanup orphaned directories from dead processes
	cleanupOrphanedInstanceDirs(cfg.TempDir, logger)

	manager := &UploadSessionManager{
		sessions: make(map[string]*UploadSession),
		logger:   logger,
		config:   cfg,
		tempDir:  instanceDir,
		stopChan: make(chan struct{}),
		fileCopy: fileCopy,
	}

	// Start cleanup worker
	manager.StartCleanupWorker()

	logger.TypedWithFields(logpkg.LogTypeSystem, map[string]any{
		"temp_dir":     cfg.TempDir,
		"session_ttl":  cfg.SessionTTL,
		"max_sessions": cfg.MaxConcurrentSessions,
	}).Info("Upload session manager initialized")

	return manager, nil
}

// CreateSession creates a new upload session
func (m *UploadSessionManager) CreateSession(
	metadata *pbv1.FileMetadata,
) (*UploadSession, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	// Check max sessions limit
	if len(m.sessions) >= m.config.MaxConcurrentSessions {
		return nil, status.Errorf(codes.ResourceExhausted,
			"max concurrent upload sessions reached: %d",
			m.config.MaxConcurrentSessions)
	}

	// Security: reject local_file_path if not explicitly allowed
	if metadata.LocalFilePath != "" && !m.config.AllowLocalFilePath {
		return nil, status.Errorf(codes.PermissionDenied,
			"local file path upload not allowed in this deployment mode")
	}

	// Generate session ID
	sessionID := uuid.New().String()

	var session *UploadSession
	var err error
	if metadata.LocalFilePath != "" {
		session, err = m.createLocalUploadSession(sessionID, metadata)
	} else {
		session, err = m.createTemporaryUploadSession(sessionID, metadata)
	}
	if err != nil {
		return nil, err
	}

	m.sessions[sessionID] = session

	return session, nil
}

func (m *UploadSessionManager) createLocalUploadSession(
	sessionID string,
	metadata *pbv1.FileMetadata,
) (*UploadSession, error) {
	info, err := os.Stat(metadata.LocalFilePath)
	if err != nil {
		return nil, status.Errorf(codes.InvalidArgument, "local file not accessible: %v", err)
	}
	if info.IsDir() {
		return nil, status.Errorf(codes.InvalidArgument, "local path is a directory: %s", metadata.LocalFilePath)
	}
	if info.Size() != metadata.FileSize {
		return nil, status.Errorf(codes.InvalidArgument, "file size mismatch: metadata says %d, actual is %d",
			metadata.FileSize, info.Size())
	}
	session := newUploadSession(sessionID, metadata)
	session.state = SessionFinalizing
	session.tempFilePath = metadata.LocalFilePath
	session.bytesWritten = info.Size()
	session.isLocalPath = true
	m.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"session_id": sessionID, "local_file_path": metadata.LocalFilePath,
		"file_size": info.Size(), "destination_path": metadata.DestinationPath,
	}).Info("Created upload session with local file path (embedded mode)")
	return session, nil
}

func (m *UploadSessionManager) createTemporaryUploadSession(
	sessionID string,
	metadata *pbv1.FileMetadata,
) (*UploadSession, error) {
	tempFilePath := filepath.Join(m.tempDir, fmt.Sprintf("upload-%s.tmp", sessionID))
	tempFile, err := os.OpenFile(tempFilePath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "failed to create temp file: %v", err)
	}
	session := newUploadSession(sessionID, metadata)
	session.state = SessionInitializing
	session.tempFile = tempFile
	session.tempFilePath = tempFilePath
	m.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"session_id": sessionID, "cluster_id": metadata.ClusterId, "namespace": metadata.Namespace,
		"pod_name": metadata.PodName, "destination_path": metadata.DestinationPath,
		"file_name": metadata.FileName, "file_size": metadata.FileSize,
	}).Info("Created upload session")
	return session, nil
}

func newUploadSession(sessionID string, metadata *pbv1.FileMetadata) *UploadSession {
	return &UploadSession{
		sessionID: sessionID, clusterID: metadata.ClusterId, namespace: metadata.Namespace,
		podName: metadata.PodName, container: metadata.Container, destinationPath: metadata.DestinationPath,
		fileName: metadata.FileName, expectedSize: metadata.FileSize,
		createdAt: time.Now(), lastActivityAt: time.Now(),
	}
}

// GetSession returns existing session by ID
func (m *UploadSessionManager) GetSession(sessionID string) (*UploadSession, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	session, ok := m.sessions[sessionID]
	if !ok {
		return nil, status.Errorf(codes.NotFound,
			"session not found: %s", sessionID)
	}

	return session, nil
}

// AppendChunk appends chunk data to session temp file
func (m *UploadSessionManager) AppendChunk(
	sessionID string,
	data []byte,
	isLast bool,
) (int64, error) {
	session, err := m.GetSession(sessionID)
	if err != nil {
		return 0, err
	}

	session.mu.Lock()
	defer session.mu.Unlock()

	// Validate state
	if session.state != SessionInitializing && session.state != SessionReceiving {
		return 0, status.Errorf(codes.FailedPrecondition,
			"session in invalid state for appending chunks: %s",
			session.state)
	}

	// Transition to RECEIVING if first data chunk
	if session.state == SessionInitializing {
		session.state = SessionReceiving
	}

	// Write to temp file
	n, err := session.tempFile.Write(data)
	if err != nil {
		session.state = SessionFailed
		m.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"session_id": sessionID,
			"error":      err.Error(),
		}).Error("Failed to write chunk to temp file")

		return 0, status.Errorf(codes.Internal,
			"failed to write chunk: %v", err)
	}

	session.bytesWritten += int64(n)
	session.chunksReceived++
	session.lastActivityAt = time.Now()

	m.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"session_id":    sessionID,
		"chunk_size":    n,
		"bytes_written": session.bytesWritten,
		"chunks":        session.chunksReceived,
		"expected_size": session.expectedSize,
		"is_last":       isLast,
	}).Debug("Appended chunk to upload session")

	// If last chunk, transition to finalizing
	if isLast {
		session.state = SessionFinalizing
	}

	return session.bytesWritten, nil
}

// FinalizeSession completes upload by copying temp file to pod
func (m *UploadSessionManager) FinalizeSession(
	ctx context.Context,
	sessionID string,
) (*pbv1.UploadFileResponse, error) {
	session, err := m.GetSession(sessionID)
	if err != nil {
		return nil, err
	}
	details, err := m.prepareSessionFinalization(sessionID, session)
	if err != nil {
		m.discardIfFailed(sessionID, session)
		return nil, err
	}

	// Execute tar to copy file to pod
	m.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"session_id":       sessionID,
		"cluster_id":       details.clusterID,
		"namespace":        details.namespace,
		"pod_name":         details.podName,
		"destination_path": details.destinationPath,
		"bytes_written":    details.bytesWritten,
	}).Info("Finalizing upload session - executing tar to pod")

	// Execute tar command
	response, err := m.executeTarToContainer(
		ctx,
		details.clusterID,
		details.namespace,
		details.podName,
		details.container,
		details.destinationPath,
		details.tempFilePath,
		details.fileName,
		details.bytesWritten,
	)

	// Update session state based on result
	session.mu.Lock()
	if err != nil {
		session.state = SessionFailed
		session.mu.Unlock()

		m.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"session_id": sessionID,
			"error":      err.Error(),
		}).Error("Failed to execute tar to container")

		m.discardIfFailed(sessionID, session)
		return nil, err
	}

	session.state = SessionCompleted
	session.lastActivityAt = time.Now()
	session.mu.Unlock()

	m.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"session_id":    sessionID,
		"bytes_written": details.bytesWritten,
		"destination":   details.destinationPath,
	}).Info("Upload session completed successfully")

	// Schedule cleanup (async)
	go func() {
		time.Sleep(1 * time.Minute)
		m.CleanupSession(sessionID)
	}()

	return response, nil
}

// discardIfFailed removes a session that finalization left failed, with its
// temporary file, at once: a failed session takes no more chunks and cannot
// be finalized again, and a cancelled upload would otherwise hold its slot
// and disk space until the session expires. A session in another state (a
// finalize call that came too early or twice) is left to its upload.
func (m *UploadSessionManager) discardIfFailed(sessionID string, session *UploadSession) {
	session.mu.Lock()
	failed := session.state == SessionFailed
	session.mu.Unlock()
	if failed {
		m.CleanupSession(sessionID)
	}
}

type uploadFinalizationDetails struct {
	clusterID       string
	namespace       string
	podName         string
	container       string
	destinationPath string
	tempFilePath    string
	fileName        string
	bytesWritten    int64
}

func (m *UploadSessionManager) prepareSessionFinalization(
	sessionID string,
	session *UploadSession,
) (uploadFinalizationDetails, error) {
	session.mu.Lock()
	if session.state != SessionFinalizing {
		state := session.state
		session.mu.Unlock()
		return uploadFinalizationDetails{}, status.Errorf(codes.FailedPrecondition,
			"session not in finalizing state: %s", state)
	}
	if session.bytesWritten != session.expectedSize {
		session.state = SessionFailed
		expected, actual := session.expectedSize, session.bytesWritten
		session.mu.Unlock()
		m.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"session_id": sessionID, "expected": expected, "actual": actual,
		}).Error("File size mismatch in upload session")
		return uploadFinalizationDetails{}, status.Errorf(codes.DataLoss,
			"file size mismatch: expected %d bytes, received %d bytes", expected, actual)
	}
	if session.tempFile != nil {
		if err := session.tempFile.Close(); err != nil {
			session.state = SessionFailed
			session.mu.Unlock()
			return uploadFinalizationDetails{}, status.Errorf(codes.Internal, "failed to close temp file: %v", err)
		}
	}
	details := uploadFinalizationDetails{
		clusterID: session.clusterID, namespace: session.namespace, podName: session.podName,
		container: session.container, destinationPath: session.destinationPath,
		tempFilePath: session.tempFilePath, fileName: session.fileName, bytesWritten: session.bytesWritten,
	}
	session.mu.Unlock()
	return details, nil
}

// CleanupSession removes session and deletes temp file
func (m *UploadSessionManager) CleanupSession(sessionID string) {
	m.mu.Lock()
	defer m.mu.Unlock()

	session, ok := m.sessions[sessionID]
	if !ok {
		return
	}

	// Close temp file if still open
	if session.tempFile != nil {
		if err := session.tempFile.Close(); err != nil {
			m.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
				"session_id": sessionID,
				"error":      err.Error(),
			}).Warn("Failed to close temp file")
		}
	}

	// Delete temp file — but NOT original local file
	if session.tempFilePath != "" && !session.isLocalPath {
		if err := os.Remove(session.tempFilePath); err != nil {
			m.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
				"session_id": sessionID,
				"temp_file":  session.tempFilePath,
				"error":      err.Error(),
			}).Warn("Failed to delete temp file")
		}
	}

	// Remove from map
	delete(m.sessions, sessionID)

	m.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"session_id":    sessionID,
		"bytes_written": session.bytesWritten,
		"chunks":        session.chunksReceived,
		"state":         session.state,
	}).Info("Upload session cleaned up")
}

// StartCleanupWorker starts background cleanup worker
func (m *UploadSessionManager) StartCleanupWorker() {
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		ticker := time.NewTicker(m.config.CleanupInterval)
		defer ticker.Stop()

		for {
			select {
			case <-ticker.C:
				m.cleanupExpiredSessions()
			case <-m.stopChan:
				return
			}
		}
	}()
}

// cleanupExpiredSessions removes expired sessions
func (m *UploadSessionManager) cleanupExpiredSessions() {
	m.mu.Lock()
	defer m.mu.Unlock()

	expiredIDs := []string{}

	for sessionID, session := range m.sessions {
		session.mu.RLock()
		lastActivity := session.lastActivityAt
		state := session.state
		session.mu.RUnlock()

		shouldCleanup := false

		// Cleanup if TTL expired (no activity for SessionTTL)
		if time.Since(lastActivity) > m.config.SessionTTL {
			shouldCleanup = true
			m.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
				"session_id":    sessionID,
				"last_activity": lastActivity,
				"state":         state,
			}).Warn("Cleaning up expired upload session")
		}

		// Cleanup terminal states after 1 minute
		if (state == SessionCompleted || state == SessionFailed) &&
			time.Since(lastActivity) > 1*time.Minute {
			shouldCleanup = true
		}

		if shouldCleanup {
			expiredIDs = append(expiredIDs, sessionID)
		}
	}

	// Cleanup expired sessions
	for _, sessionID := range expiredIDs {
		m.cleanupSessionLocked(sessionID)
	}

	if len(expiredIDs) > 0 {
		m.logger.TypedWithFields(logpkg.LogTypeSystem, map[string]any{
			"cleaned_sessions": len(expiredIDs),
			"active_sessions":  len(m.sessions),
		}).Info("Cleaned up expired upload sessions")
	}
}

// cleanupSessionLocked removes session (caller must hold m.mu)
func (m *UploadSessionManager) cleanupSessionLocked(sessionID string) {
	session, ok := m.sessions[sessionID]
	if !ok {
		return
	}

	// Close temp file if still open
	if session.tempFile != nil {
		if err := session.tempFile.Close(); err != nil {
			m.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
				"session_id": sessionID,
				"error":      err.Error(),
			}).Warn("Failed to close temp file")
		}
	}

	// Delete temp file — but NOT original local file
	if session.tempFilePath != "" && !session.isLocalPath {
		if err := os.Remove(session.tempFilePath); err != nil {
			m.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
				"session_id": sessionID,
				"temp_file":  session.tempFilePath,
				"error":      err.Error(),
			}).Warn("Failed to delete temp file")
		}
	}

	// Remove from map
	delete(m.sessions, sessionID)
}

// Stop stops the session manager and cleanup worker
func (m *UploadSessionManager) Stop() {
	close(m.stopChan)
	m.wg.Wait()

	// Cleanup all remaining sessions
	m.mu.Lock()
	defer m.mu.Unlock()

	for sessionID := range m.sessions {
		m.cleanupSessionLocked(sessionID)
	}

	// Remove empty instance directory (best-effort)
	_ = os.Remove(m.tempDir)

	m.logger.TypedInfo(logpkg.LogTypeSystem, "Upload session manager stopped")
}

// GetStats returns current statistics
func (m *UploadSessionManager) GetStats() map[string]interface{} {
	m.mu.RLock()
	defer m.mu.RUnlock()

	stats := map[string]interface{}{
		"active_sessions": len(m.sessions),
		"max_sessions":    m.config.MaxConcurrentSessions,
		"temp_dir":        m.tempDir,
	}

	// Count by state
	stateCounts := make(map[string]int)
	for _, session := range m.sessions {
		session.mu.RLock()
		state := session.state.String()
		session.mu.RUnlock()
		stateCounts[state]++
	}
	stats["state_counts"] = stateCounts

	return stats
}

// cleanupOrphanedInstanceDirs removes temp directories of dead Scout processes.
// Each instance uses {baseDir}/pid-{PID}/ subdirectory.
// If PID is not alive (ESRCH), the directory is orphaned and safe to remove.
func cleanupOrphanedInstanceDirs(baseDir string, logger *logpkg.Logger) {
	entries, err := os.ReadDir(baseDir)
	if err != nil {
		return
	}

	myPID := os.Getpid()
	var cleanedCount int
	var cleanedBytes int64

	for _, entry := range entries {
		dirSize, cleaned := cleanupOrphanedInstanceDir(baseDir, entry, myPID, logger)
		if cleaned {
			cleanedCount++
			cleanedBytes += dirSize
		}
	}

	if cleanedCount > 0 {
		logger.TypedWithFields(logpkg.LogTypeSystem, map[string]any{
			"count":       cleanedCount,
			"total_bytes": cleanedBytes,
		}).Warn("Removed orphaned upload temp directories from dead processes")
	}
}

func cleanupOrphanedInstanceDir(
	baseDir string,
	entry os.DirEntry,
	myPID int,
	logger *logpkg.Logger,
) (int64, bool) {
	if !entry.IsDir() || !strings.HasPrefix(entry.Name(), "pid-") {
		return 0, false
	}
	pid, err := strconv.Atoi(strings.TrimPrefix(entry.Name(), "pid-"))
	if err != nil || pid == myPID || isProcessAlive(pid) {
		return 0, false
	}
	dirPath := filepath.Join(baseDir, entry.Name())
	dirSize := directorySize(dirPath)
	if err := os.RemoveAll(dirPath); err != nil {
		logger.TypedWithFields(logpkg.LogTypeSystem, map[string]any{
			"dir": dirPath, "pid": pid, "error": err.Error(),
		}).Warn("Failed to remove orphaned instance directory")
		return 0, false
	}
	return dirSize, true
}

func directorySize(path string) int64 {
	var size int64
	_ = filepath.WalkDir(path, func(_ string, entry os.DirEntry, _ error) error {
		if entry != nil && !entry.IsDir() {
			if info, err := entry.Info(); err == nil {
				size += info.Size()
			}
		}
		return nil
	})
	return size
}
