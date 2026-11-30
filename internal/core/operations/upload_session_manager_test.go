// Package operations provides unit tests for upload session management.
//
// This file tests UploadSessionManager and UploadSession functionality:
// - Session creation and validation
// - Chunk appending and state transitions
// - Session finalization
// - TTL-based cleanup
// - Concurrent access safety
//
// These are unit tests - they test individual methods in isolation.
// Full upload flow (including tar execution) is tested in integration tests.
package operations

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/config"
	"vortilis.com/vorpilot/internal/kubernetes"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// testSetup creates test environment for UploadSessionManager tests
type testSetup struct {
	manager  *UploadSessionManager
	tempDir  string
	logger   *logpkg.Logger
	fileCopy *FileCopyHandler
}

// setupTest creates test setup with temp directory
func setupTest(t *testing.T) *testSetup {
	t.Helper()

	// Create temp directory for test
	tempDir := filepath.Join(os.TempDir(), "scout-test-upload-"+time.Now().Format("20060102-150405"))
	err := os.MkdirAll(tempDir, 0700)
	require.NoError(t, err)

	// Create test config
	cfg := &config.UploadSessionConfig{
		SessionTTL:            5 * time.Minute,
		CleanupInterval:       1 * time.Minute,
		MaxConcurrentSessions: 10,
		TempDir:               tempDir,
	}

	// Create test logger
	logger, err := logpkg.New(&logpkg.Config{
		Level:  logpkg.LevelInfo,
		Format: "text",
		Output: "stdout",
	})
	require.NoError(t, err)

	// Note: fileCopy will be nil for unit tests (tar execution tested in integration)
	manager, err := NewUploadSessionManager(cfg, logger, nil)
	require.NoError(t, err)

	return &testSetup{
		manager:  manager,
		tempDir:  tempDir,
		logger:   logger,
		fileCopy: nil,
	}
}

// cleanup removes test temp directory
func (s *testSetup) cleanup(t *testing.T) {
	t.Helper()
	s.manager.Stop()
	_ = os.RemoveAll(s.tempDir)
}

// createTestMetadata creates test FileMetadata
func createTestMetadata() *pbv1.FileMetadata {
	return &pbv1.FileMetadata{
		FileName:        "test.txt",
		FileSize:        100,
		ClusterId:       "test-cluster",
		Namespace:       "default",
		PodName:         "test-pod",
		Container:       "test-container",
		DestinationPath: "/tmp/test.txt",
	}
}

// =============================================================================
// Tests for UploadSession accessors
// =============================================================================

func TestUploadSession_Accessors(t *testing.T) {
	setup := setupTest(t)
	defer setup.cleanup(t)

	// Create session
	metadata := createTestMetadata()
	session, err := setup.manager.CreateSession(metadata)
	require.NoError(t, err)

	t.Run("SessionID returns valid UUID", func(t *testing.T) {
		sessionID := session.SessionID()
		assert.NotEmpty(t, sessionID)
		assert.Len(t, sessionID, 36) // UUID length with dashes
	})

	t.Run("BytesWritten initially zero", func(t *testing.T) {
		bytesWritten := session.BytesWritten()
		assert.Equal(t, int64(0), bytesWritten)
	})

	t.Run("Lock/Unlock works without panic", func(t *testing.T) {
		assert.NotPanics(t, func() {
			session.Lock()
			_ = session.state // Read state under lock
			session.Unlock()
		})
	})

	t.Run("RLock/RUnlock works without panic", func(t *testing.T) {
		assert.NotPanics(t, func() {
			session.RLock()
			_ = session.state // Read state under read lock
			session.RUnlock()
		})
	})
}

// =============================================================================
// Tests for CreateSession
// =============================================================================

func TestUploadSessionManager_CreateSession_Success(t *testing.T) {
	setup := setupTest(t)
	defer setup.cleanup(t)

	metadata := createTestMetadata()

	session, err := setup.manager.CreateSession(metadata)
	require.NoError(t, err)
	assert.NotNil(t, session)

	// Verify session fields
	assert.NotEmpty(t, session.SessionID())
	assert.Equal(t, SessionInitializing, session.state)
	assert.Equal(t, int64(0), session.bytesWritten)
	assert.Equal(t, 0, session.chunksReceived)
	assert.NotNil(t, session.tempFile)

	// Verify temp file created
	_, err = os.Stat(session.tempFilePath)
	assert.NoError(t, err)

	// Verify session in manager
	retrievedSession, err := setup.manager.GetSession(session.SessionID())
	require.NoError(t, err)
	assert.Equal(t, session.SessionID(), retrievedSession.SessionID())
}

func TestUploadSessionManager_CreateSession_MaxLimitReached(t *testing.T) {
	setup := setupTest(t)
	defer setup.cleanup(t)

	// Create max sessions (10 in test config)
	for i := 0; i < 10; i++ {
		metadata := createTestMetadata()
		_, err := setup.manager.CreateSession(metadata)
		require.NoError(t, err)
	}

	// Try to create one more - should fail
	metadata := createTestMetadata()
	_, err := setup.manager.CreateSession(metadata)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "max concurrent upload sessions reached")
}

func TestUploadSessionManager_CreateSession_TempDirCreationError(t *testing.T) {
	// Use invalid temp dir (file instead of directory)
	tempFile := filepath.Join(os.TempDir(), "scout-test-invalid-"+time.Now().Format("20060102-150405"))
	err := os.WriteFile(tempFile, []byte("test"), 0644)
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = os.Remove(tempFile)
	})

	cfg := &config.UploadSessionConfig{
		SessionTTL:            5 * time.Minute,
		CleanupInterval:       1 * time.Minute,
		MaxConcurrentSessions: 10,
		TempDir:               tempFile, // File instead of directory
	}

	logger, err := logpkg.New(&logpkg.Config{
		Level:  logpkg.LevelInfo,
		Format: "text",
		Output: "stdout",
	})
	require.NoError(t, err)

	_, err = NewUploadSessionManager(cfg, logger, nil)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "failed to create temp directory")
}

// =============================================================================
// Tests for GetSession
// =============================================================================

func TestUploadSessionManager_GetSession_Success(t *testing.T) {
	setup := setupTest(t)
	defer setup.cleanup(t)

	// Create session
	metadata := createTestMetadata()
	session, err := setup.manager.CreateSession(metadata)
	require.NoError(t, err)

	// Retrieve session
	retrievedSession, err := setup.manager.GetSession(session.SessionID())
	require.NoError(t, err)
	assert.Equal(t, session.SessionID(), retrievedSession.SessionID())
}

func TestUploadSessionManager_GetSession_NotFound(t *testing.T) {
	setup := setupTest(t)
	defer setup.cleanup(t)

	_, err := setup.manager.GetSession("non-existent-session-id")
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "session not found")
}

// =============================================================================
// Tests for AppendChunk
// =============================================================================

func TestUploadSessionManager_AppendChunk_Success(t *testing.T) {
	setup := setupTest(t)
	defer setup.cleanup(t)

	// Create session
	metadata := createTestMetadata()
	session, err := setup.manager.CreateSession(metadata)
	require.NoError(t, err)

	// Append first chunk
	data1 := []byte("hello ")
	bytesWritten, err := setup.manager.AppendChunk(session.SessionID(), data1, false)
	require.NoError(t, err)
	assert.Equal(t, int64(len(data1)), bytesWritten)
	assert.Equal(t, SessionReceiving, session.state)

	// Append second chunk
	data2 := []byte("world")
	bytesWritten, err = setup.manager.AppendChunk(session.SessionID(), data2, false)
	require.NoError(t, err)
	assert.Equal(t, int64(len(data1)+len(data2)), bytesWritten)

	// Append last chunk
	data3 := []byte("!")
	bytesWritten, err = setup.manager.AppendChunk(session.SessionID(), data3, true)
	require.NoError(t, err)
	assert.Equal(t, int64(len(data1)+len(data2)+len(data3)), bytesWritten)
	assert.Equal(t, SessionFinalizing, session.state)

	// Verify data written to temp file
	require.NoError(t, session.tempFile.Close())
	fileData, err := os.ReadFile(session.tempFilePath)
	require.NoError(t, err)
	assert.Equal(t, "hello world!", string(fileData))
}

func TestUploadSessionManager_AppendChunk_SessionNotFound(t *testing.T) {
	setup := setupTest(t)
	defer setup.cleanup(t)

	_, err := setup.manager.AppendChunk("non-existent", []byte("data"), false)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "session not found")
}

func TestUploadSessionManager_AppendChunk_InvalidState(t *testing.T) {
	setup := setupTest(t)
	defer setup.cleanup(t)

	// Create session
	metadata := createTestMetadata()
	session, err := setup.manager.CreateSession(metadata)
	require.NoError(t, err)

	// Mark as completed
	session.mu.Lock()
	session.state = SessionCompleted
	session.mu.Unlock()

	// Try to append - should fail
	_, err = setup.manager.AppendChunk(session.SessionID(), []byte("data"), false)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "invalid state")
}

func TestUploadSessionManager_AppendChunk_UpdatesActivity(t *testing.T) {
	setup := setupTest(t)
	defer setup.cleanup(t)

	// Create session
	metadata := createTestMetadata()
	session, err := setup.manager.CreateSession(metadata)
	require.NoError(t, err)

	// Get initial activity time
	session.mu.RLock()
	initialActivity := session.lastActivityAt
	session.mu.RUnlock()

	// Wait a bit
	time.Sleep(10 * time.Millisecond)

	// Append chunk
	_, err = setup.manager.AppendChunk(session.SessionID(), []byte("data"), false)
	require.NoError(t, err)

	// Verify activity time updated
	session.mu.RLock()
	newActivity := session.lastActivityAt
	session.mu.RUnlock()

	assert.True(t, newActivity.After(initialActivity))
}

// =============================================================================
// Tests for CleanupSession
// =============================================================================

func TestUploadSessionManager_CleanupSession_Success(t *testing.T) {
	setup := setupTest(t)
	defer setup.cleanup(t)

	// Create session
	metadata := createTestMetadata()
	session, err := setup.manager.CreateSession(metadata)
	require.NoError(t, err)

	sessionID := session.SessionID()
	tempFilePath := session.tempFilePath

	// Verify temp file exists
	_, err = os.Stat(tempFilePath)
	require.NoError(t, err)

	// Cleanup session
	setup.manager.CleanupSession(sessionID)

	// Verify session removed from manager
	_, err = setup.manager.GetSession(sessionID)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "session not found")

	// Verify temp file deleted
	_, err = os.Stat(tempFilePath)
	assert.True(t, os.IsNotExist(err))
}

func TestUploadSessionManager_CleanupSession_NonExistent(t *testing.T) {
	setup := setupTest(t)
	defer setup.cleanup(t)

	// Cleanup non-existent session - should not panic
	assert.NotPanics(t, func() {
		setup.manager.CleanupSession("non-existent")
	})
}

// =============================================================================
// Tests for Cleanup Worker (TTL expiration)
// =============================================================================

func TestUploadSessionManager_CleanupWorker_ExpiredSessions(t *testing.T) {
	// Create manager with short TTL for testing
	tempDir := filepath.Join(os.TempDir(), "scout-test-cleanup-"+time.Now().Format("20060102-150405"))
	err := os.MkdirAll(tempDir, 0700)
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = os.RemoveAll(tempDir)
	})

	cfg := &config.UploadSessionConfig{
		SessionTTL:            100 * time.Millisecond, // Short TTL
		CleanupInterval:       50 * time.Millisecond,  // Frequent cleanup
		MaxConcurrentSessions: 10,
		TempDir:               tempDir,
	}

	logger, err := logpkg.New(&logpkg.Config{
		Level:  logpkg.LevelInfo,
		Format: "text",
		Output: "stdout",
	})
	require.NoError(t, err)

	manager, err := NewUploadSessionManager(cfg, logger, nil)
	require.NoError(t, err)
	defer manager.Stop()

	// Create session
	metadata := createTestMetadata()
	session, err := manager.CreateSession(metadata)
	require.NoError(t, err)

	sessionID := session.SessionID()

	// Verify session exists
	_, err = manager.GetSession(sessionID)
	require.NoError(t, err)

	// Wait for TTL to expire + cleanup to run
	time.Sleep(200 * time.Millisecond)

	// Verify session cleaned up
	_, err = manager.GetSession(sessionID)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "session not found")
}

func TestUploadSessionManager_CleanupWorker_CompletedSessions(t *testing.T) {
	// Create manager with short cleanup interval
	tempDir := filepath.Join(os.TempDir(), "scout-test-completed-"+time.Now().Format("20060102-150405"))
	err := os.MkdirAll(tempDir, 0700)
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = os.RemoveAll(tempDir)
	})

	cfg := &config.UploadSessionConfig{
		SessionTTL:            5 * time.Minute,
		CleanupInterval:       50 * time.Millisecond,
		MaxConcurrentSessions: 10,
		TempDir:               tempDir,
	}

	logger, err := logpkg.New(&logpkg.Config{
		Level:  logpkg.LevelInfo,
		Format: "text",
		Output: "stdout",
	})
	require.NoError(t, err)

	manager, err := NewUploadSessionManager(cfg, logger, nil)
	require.NoError(t, err)
	defer manager.Stop()

	// Create session and mark as completed
	metadata := createTestMetadata()
	session, err := manager.CreateSession(metadata)
	require.NoError(t, err)

	sessionID := session.SessionID()

	// Mark as completed
	session.mu.Lock()
	session.state = SessionCompleted
	session.lastActivityAt = time.Now().Add(-2 * time.Minute) // 2 minutes ago
	session.mu.Unlock()

	// Wait for cleanup
	time.Sleep(150 * time.Millisecond)

	// Verify session cleaned up (completed sessions cleaned after 1 minute)
	_, err = manager.GetSession(sessionID)
	assert.Error(t, err)
}

// =============================================================================
// Tests for GetStats
// =============================================================================

func TestUploadSessionManager_GetStats(t *testing.T) {
	setup := setupTest(t)
	defer setup.cleanup(t)

	// Get initial stats
	stats := setup.manager.GetStats()
	assert.Equal(t, 0, stats["active_sessions"])
	assert.Equal(t, 10, stats["max_sessions"])

	// Create sessions
	metadata := createTestMetadata()
	session1, err := setup.manager.CreateSession(metadata)
	require.NoError(t, err)

	session2, err := setup.manager.CreateSession(metadata)
	require.NoError(t, err)

	// Get stats after creating sessions
	stats = setup.manager.GetStats()
	assert.Equal(t, 2, stats["active_sessions"])

	// Verify state counts
	stateCounts := stats["state_counts"].(map[string]int)
	assert.Equal(t, 2, stateCounts["INITIALIZING"])

	// Transition one session to RECEIVING
	_, err = setup.manager.AppendChunk(session1.SessionID(), []byte("data"), false)
	require.NoError(t, err)

	stats = setup.manager.GetStats()
	stateCounts = stats["state_counts"].(map[string]int)
	assert.Equal(t, 1, stateCounts["INITIALIZING"])
	assert.Equal(t, 1, stateCounts["RECEIVING"])

	// Cleanup one session
	setup.manager.CleanupSession(session2.SessionID())

	stats = setup.manager.GetStats()
	assert.Equal(t, 1, stats["active_sessions"])
}

// =============================================================================
// Tests for Concurrent Access
// =============================================================================

func TestUploadSessionManager_ConcurrentCreateSession(t *testing.T) {
	setup := setupTest(t)
	defer setup.cleanup(t)

	// Create sessions concurrently
	concurrency := 5
	sessionIDs := make(chan string, concurrency)
	errors := make(chan error, concurrency)

	for i := 0; i < concurrency; i++ {
		go func() {
			metadata := createTestMetadata()
			session, err := setup.manager.CreateSession(metadata)
			if err != nil {
				errors <- err
				return
			}
			sessionIDs <- session.SessionID()
		}()
	}

	// Collect results
	createdIDs := make([]string, 0, concurrency)
	for i := 0; i < concurrency; i++ {
		select {
		case sessionID := <-sessionIDs:
			createdIDs = append(createdIDs, sessionID)
		case err := <-errors:
			t.Errorf("Unexpected error: %v", err)
		case <-time.After(1 * time.Second):
			t.Fatal("Timeout waiting for concurrent creates")
		}
	}

	// Verify all sessions created with unique IDs
	assert.Len(t, createdIDs, concurrency)
	uniqueIDs := make(map[string]bool)
	for _, id := range createdIDs {
		uniqueIDs[id] = true
	}
	assert.Len(t, uniqueIDs, concurrency)
}

func TestUploadSessionManager_ConcurrentAppendChunk(t *testing.T) {
	setup := setupTest(t)
	defer setup.cleanup(t)

	// Create session
	metadata := createTestMetadata()
	session, err := setup.manager.CreateSession(metadata)
	require.NoError(t, err)

	// Append chunks concurrently
	concurrency := 10
	errors := make(chan error, concurrency)

	for i := 0; i < concurrency; i++ {
		go func(n int) {
			data := []byte{byte(n)}
			_, err := setup.manager.AppendChunk(session.SessionID(), data, false)
			errors <- err
		}(i)
	}

	// Collect results
	for i := 0; i < concurrency; i++ {
		select {
		case err := <-errors:
			assert.NoError(t, err)
		case <-time.After(1 * time.Second):
			t.Fatal("Timeout waiting for concurrent appends")
		}
	}

	// Verify all data written
	assert.Equal(t, int64(concurrency), session.BytesWritten())
}

// =============================================================================
// Tests for Stop
// =============================================================================

func TestUploadSessionManager_Stop_CleansUpAllSessions(t *testing.T) {
	setup := setupTest(t)
	// Note: Not calling defer cleanup to test Stop() manually

	// Create multiple sessions
	sessions := make([]*UploadSession, 3)
	for i := 0; i < 3; i++ {
		metadata := createTestMetadata()
		session, err := setup.manager.CreateSession(metadata)
		require.NoError(t, err)
		sessions[i] = session
	}

	// Verify sessions exist
	stats := setup.manager.GetStats()
	assert.Equal(t, 3, stats["active_sessions"])

	// Collect temp file paths
	tempFiles := make([]string, 3)
	for i, session := range sessions {
		session.mu.RLock()
		tempFiles[i] = session.tempFilePath
		session.mu.RUnlock()
	}

	// Stop manager
	setup.manager.Stop()

	// Verify all sessions cleaned up
	stats = setup.manager.GetStats()
	assert.Equal(t, 0, stats["active_sessions"])

	// Verify all temp files deleted
	for _, tempFile := range tempFiles {
		_, err := os.Stat(tempFile)
		assert.True(t, os.IsNotExist(err), "Temp file should be deleted: %s", tempFile)
	}

	// Cleanup temp dir
	_ = os.RemoveAll(setup.tempDir)
}

func TestUploadSessionManager_Stop_StopsCleanupWorker(t *testing.T) {
	tempDir := filepath.Join(os.TempDir(), "scout-test-stop-"+time.Now().Format("20060102-150405"))
	err := os.MkdirAll(tempDir, 0700)
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = os.RemoveAll(tempDir)
	})

	cfg := &config.UploadSessionConfig{
		SessionTTL:            1 * time.Minute,
		CleanupInterval:       100 * time.Millisecond,
		MaxConcurrentSessions: 10,
		TempDir:               tempDir,
	}

	logger, err := logpkg.New(&logpkg.Config{
		Level:  logpkg.LevelInfo,
		Format: "text",
		Output: "stdout",
	})
	require.NoError(t, err)

	manager, err := NewUploadSessionManager(cfg, logger, nil)
	require.NoError(t, err)

	// Stop immediately
	manager.Stop()

	// Wait a bit
	time.Sleep(200 * time.Millisecond)

	// If cleanup worker is stopped, this should complete without hanging
	// (WaitGroup.Wait() in Stop() should return)
}

// =============================================================================
// Tests for FinalizeSession (without tar execution - mocked)
// =============================================================================

func TestUploadSessionManager_FinalizeSession_InvalidState(t *testing.T) {
	setup := setupTest(t)
	defer setup.cleanup(t)

	// Create session
	metadata := createTestMetadata()
	session, err := setup.manager.CreateSession(metadata)
	require.NoError(t, err)

	// Try to finalize without appending any chunks (still in INITIALIZING)
	ctx := context.Background()
	_, err = setup.manager.FinalizeSession(ctx, session.SessionID())
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "not in finalizing state")

	// A finalize call that came too early leaves the upload going.
	_, err = setup.manager.GetSession(session.SessionID())
	assert.NoError(t, err)
}

func TestUploadSessionManager_FinalizeSession_SizeMismatch(t *testing.T) {
	setup := setupTest(t)
	defer setup.cleanup(t)

	// Create session with expected size 100
	metadata := createTestMetadata()
	metadata.FileSize = 100
	session, err := setup.manager.CreateSession(metadata)
	require.NoError(t, err)

	// Append only 10 bytes
	data := []byte("0123456789")
	_, err = setup.manager.AppendChunk(session.SessionID(), data, true)
	require.NoError(t, err)

	// Try to finalize - should fail due to size mismatch
	ctx := context.Background()
	_, err = setup.manager.FinalizeSession(ctx, session.SessionID())
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "file size mismatch")

	// The failed session is gone at once with its temporary file, not at
	// its expiry.
	_, err = setup.manager.GetSession(session.SessionID())
	assert.Error(t, err)
	assert.NoFileExists(t, session.tempFilePath)
}

// The tar into the pod fails — the path a cancelled upload takes (its exec
// context ends): the failed session is gone at once with its temporary file.
// The cluster is unknown to an empty kubeconfig, so the exec fails before it
// reaches any cluster.
func TestUploadSessionManager_FinalizeSession_FailedTarRemovesTheSession(t *testing.T) {
	kubeconfig := filepath.Join(t.TempDir(), "config")
	require.NoError(t, os.WriteFile(kubeconfig, []byte("apiVersion: v1\nkind: Config\n"), 0o600))
	t.Setenv("KUBECONFIG", kubeconfig)

	setup := setupTest(t)
	defer setup.cleanup(t)
	cm, err := kubernetes.NewClusterManager(nil, setup.logger)
	require.NoError(t, err)
	setup.manager.fileCopy = NewFileCopyHandler(NewOperationHandler(nil, cm, "", setup.logger), setup.logger, nil, nil)

	metadata := createTestMetadata()
	metadata.FileSize = 10
	session, err := setup.manager.CreateSession(metadata)
	require.NoError(t, err)
	_, err = setup.manager.AppendChunk(session.SessionID(), []byte("0123456789"), true)
	require.NoError(t, err)

	_, err = setup.manager.FinalizeSession(context.Background(), session.SessionID())
	require.Error(t, err)

	_, err = setup.manager.GetSession(session.SessionID())
	assert.Error(t, err)
	assert.NoFileExists(t, session.tempFilePath)
}

func TestUploadSessionManager_FinalizeSession_SessionNotFound(t *testing.T) {
	setup := setupTest(t)
	defer setup.cleanup(t)

	ctx := context.Background()
	_, err := setup.manager.FinalizeSession(ctx, "non-existent")
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "session not found")
}

// =============================================================================
// Tests for PID-based instance directory and orphan cleanup
// =============================================================================

func TestNewUploadSessionManager_CreatesInstanceDir(t *testing.T) {
	tempDir := filepath.Join(os.TempDir(), "scout-test-instancedir-"+time.Now().Format("20060102-150405.000"))
	t.Cleanup(func() {
		_ = os.RemoveAll(tempDir)
	})

	cfg := &config.UploadSessionConfig{
		SessionTTL:            5 * time.Minute,
		CleanupInterval:       1 * time.Minute,
		MaxConcurrentSessions: 10,
		TempDir:               tempDir,
	}

	logger, err := logpkg.New(&logpkg.Config{
		Level:  logpkg.LevelInfo,
		Format: "text",
		Output: "stdout",
	})
	require.NoError(t, err)

	manager, err := NewUploadSessionManager(cfg, logger, nil)
	require.NoError(t, err)
	defer manager.Stop()

	// Verify instance subdirectory was created
	expectedDir := filepath.Join(tempDir, fmt.Sprintf("pid-%d", os.Getpid()))
	_, err = os.Stat(expectedDir)
	assert.NoError(t, err, "instance directory should exist")

	// Verify manager.tempDir points to instance subdir
	assert.Equal(t, expectedDir, manager.tempDir)
}

func TestCleanupOrphanedInstanceDirs(t *testing.T) {
	tempDir := filepath.Join(os.TempDir(), "scout-test-orphan-"+time.Now().Format("20060102-150405.000"))
	err := os.MkdirAll(tempDir, 0700)
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = os.RemoveAll(tempDir)
	})

	logger, err := logpkg.New(&logpkg.Config{
		Level:  logpkg.LevelInfo,
		Format: "text",
		Output: "stdout",
	})
	require.NoError(t, err)

	// Create orphaned dir (PID 99999 — should not exist)
	orphanDir := filepath.Join(tempDir, "pid-99999")
	err = os.MkdirAll(orphanDir, 0700)
	require.NoError(t, err)
	err = os.WriteFile(filepath.Join(orphanDir, "upload-fake.tmp"), []byte("orphaned data"), 0600)
	require.NoError(t, err)

	// Create dir for current PID (should be skipped by myPID check)
	myDir := filepath.Join(tempDir, fmt.Sprintf("pid-%d", os.Getpid()))
	err = os.MkdirAll(myDir, 0700)
	require.NoError(t, err)
	err = os.WriteFile(filepath.Join(myDir, "upload-active.tmp"), []byte("active data"), 0600)
	require.NoError(t, err)

	// Create non-pid directory (should be ignored)
	otherDir := filepath.Join(tempDir, "other-dir")
	err = os.MkdirAll(otherDir, 0700)
	require.NoError(t, err)

	// Run cleanup
	cleanupOrphanedInstanceDirs(tempDir, logger)

	// Assert: orphaned dir deleted
	_, err = os.Stat(orphanDir)
	assert.True(t, os.IsNotExist(err), "orphaned dir pid-99999 should be deleted")

	// Assert: current PID dir NOT deleted
	_, err = os.Stat(myDir)
	assert.NoError(t, err, "current PID dir should NOT be deleted")

	// Assert: non-pid dir NOT deleted
	_, err = os.Stat(otherDir)
	assert.NoError(t, err, "non-pid dir should NOT be deleted")
}

// =============================================================================
// Tests for Local Path Mode
// =============================================================================

// setupTestWithLocalPath creates test setup with AllowLocalFilePath enabled
func setupTestWithLocalPath(t *testing.T) *testSetup {
	t.Helper()

	tempDir := filepath.Join(os.TempDir(), "scout-test-localpath-"+time.Now().Format("20060102-150405.000"))
	err := os.MkdirAll(tempDir, 0700)
	require.NoError(t, err)

	cfg := &config.UploadSessionConfig{
		SessionTTL:            5 * time.Minute,
		CleanupInterval:       1 * time.Minute,
		MaxConcurrentSessions: 10,
		TempDir:               tempDir,
		AllowLocalFilePath:    true,
	}

	logger, err := logpkg.New(&logpkg.Config{
		Level:  logpkg.LevelInfo,
		Format: "text",
		Output: "stdout",
	})
	require.NoError(t, err)

	manager, err := NewUploadSessionManager(cfg, logger, nil)
	require.NoError(t, err)

	return &testSetup{
		manager:  manager,
		tempDir:  tempDir,
		logger:   logger,
		fileCopy: nil,
	}
}

func TestCreateSession_LocalPath_Success(t *testing.T) {
	setup := setupTestWithLocalPath(t)
	defer setup.cleanup(t)

	// Create a real file to reference
	localFile := filepath.Join(setup.tempDir, "source-file.bin")
	fileContent := []byte("hello local path mode")
	err := os.WriteFile(localFile, fileContent, 0600)
	require.NoError(t, err)

	metadata := createTestMetadata()
	metadata.LocalFilePath = localFile
	metadata.FileSize = int64(len(fileContent))

	session, err := setup.manager.CreateSession(metadata)
	require.NoError(t, err)

	// Session should be in SessionFinalizing state (ready immediately)
	assert.Equal(t, SessionFinalizing, session.state)
	assert.True(t, session.isLocalPath)
	assert.Nil(t, session.tempFile)
	assert.Equal(t, localFile, session.tempFilePath)
	assert.Equal(t, int64(len(fileContent)), session.bytesWritten)
	assert.Equal(t, int64(len(fileContent)), session.BytesWritten())
}

func TestCreateSession_LocalPath_FileNotFound(t *testing.T) {
	setup := setupTestWithLocalPath(t)
	defer setup.cleanup(t)

	metadata := createTestMetadata()
	metadata.LocalFilePath = "/nonexistent/path/file.bin"
	metadata.FileSize = 100

	_, err := setup.manager.CreateSession(metadata)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "local file not accessible")
}

func TestCreateSession_LocalPath_IsDirectory(t *testing.T) {
	setup := setupTestWithLocalPath(t)
	defer setup.cleanup(t)

	metadata := createTestMetadata()
	metadata.LocalFilePath = setup.tempDir // directory, not a file
	metadata.FileSize = 100

	_, err := setup.manager.CreateSession(metadata)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "local path is a directory")
}

func TestCreateSession_LocalPath_SizeMismatch(t *testing.T) {
	setup := setupTestWithLocalPath(t)
	defer setup.cleanup(t)

	localFile := filepath.Join(setup.tempDir, "size-mismatch.bin")
	err := os.WriteFile(localFile, []byte("12345"), 0600)
	require.NoError(t, err)

	metadata := createTestMetadata()
	metadata.LocalFilePath = localFile
	metadata.FileSize = 999 // doesn't match actual 5 bytes

	_, err = setup.manager.CreateSession(metadata)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "file size mismatch")
}

func TestCreateSession_LocalPath_NotAllowed(t *testing.T) {
	// Use standard setup (AllowLocalFilePath = false)
	setup := setupTest(t)
	defer setup.cleanup(t)

	localFile := filepath.Join(setup.tempDir, "blocked.bin")
	err := os.WriteFile(localFile, []byte("data"), 0600)
	require.NoError(t, err)

	metadata := createTestMetadata()
	metadata.LocalFilePath = localFile
	metadata.FileSize = 4

	_, err = setup.manager.CreateSession(metadata)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "not allowed")
}

func TestCleanupSession_LocalPath_DoesNotDeleteOriginalFile(t *testing.T) {
	setup := setupTestWithLocalPath(t)
	defer setup.cleanup(t)

	// Create local file
	localFile := filepath.Join(setup.tempDir, "keep-me.bin")
	fileContent := []byte("important data")
	err := os.WriteFile(localFile, fileContent, 0600)
	require.NoError(t, err)

	metadata := createTestMetadata()
	metadata.LocalFilePath = localFile
	metadata.FileSize = int64(len(fileContent))

	session, err := setup.manager.CreateSession(metadata)
	require.NoError(t, err)
	sessionID := session.SessionID()

	// Cleanup session
	setup.manager.CleanupSession(sessionID)

	// Session removed
	_, err = setup.manager.GetSession(sessionID)
	assert.Error(t, err)

	// Original file must still exist
	data, err := os.ReadFile(localFile)
	require.NoError(t, err)
	assert.Equal(t, fileContent, data)
}

func TestCleanupSessionLocked_LocalPath_DoesNotDeleteOriginalFile(t *testing.T) {
	// Test via expired session cleanup (cleanupSessionLocked path)
	tempDir := filepath.Join(os.TempDir(), "scout-test-localpath-ttl-"+time.Now().Format("20060102-150405.000"))
	err := os.MkdirAll(tempDir, 0700)
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = os.RemoveAll(tempDir)
	})

	cfg := &config.UploadSessionConfig{
		SessionTTL:            100 * time.Millisecond,
		CleanupInterval:       50 * time.Millisecond,
		MaxConcurrentSessions: 10,
		TempDir:               tempDir,
		AllowLocalFilePath:    true,
	}

	logger, err := logpkg.New(&logpkg.Config{
		Level:  logpkg.LevelInfo,
		Format: "text",
		Output: "stdout",
	})
	require.NoError(t, err)

	manager, err := NewUploadSessionManager(cfg, logger, nil)
	require.NoError(t, err)
	defer manager.Stop()

	// Create local file
	localFile := filepath.Join(tempDir, "ttl-protected.bin")
	fileContent := []byte("must survive TTL cleanup")
	err = os.WriteFile(localFile, fileContent, 0600)
	require.NoError(t, err)

	metadata := createTestMetadata()
	metadata.LocalFilePath = localFile
	metadata.FileSize = int64(len(fileContent))

	_, err = manager.CreateSession(metadata)
	require.NoError(t, err)

	// Wait for TTL expiry + cleanup
	time.Sleep(250 * time.Millisecond)

	// Original file must still exist after TTL cleanup
	data, err := os.ReadFile(localFile)
	require.NoError(t, err)
	assert.Equal(t, fileContent, data)
}

func TestAppendChunk_RejectsFinalizingState(t *testing.T) {
	setup := setupTestWithLocalPath(t)
	defer setup.cleanup(t)

	// Create local path session (state = SessionFinalizing)
	localFile := filepath.Join(setup.tempDir, "no-append.bin")
	err := os.WriteFile(localFile, []byte("data"), 0600)
	require.NoError(t, err)

	metadata := createTestMetadata()
	metadata.LocalFilePath = localFile
	metadata.FileSize = 4

	session, err := setup.manager.CreateSession(metadata)
	require.NoError(t, err)

	// AppendChunk should be rejected (session is SessionFinalizing)
	_, err = setup.manager.AppendChunk(session.SessionID(), []byte("malicious"), false)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "invalid state")
}

func TestStopRemovesEmptyInstanceDir(t *testing.T) {
	tempDir := filepath.Join(os.TempDir(), "scout-test-stoprm-"+time.Now().Format("20060102-150405.000"))
	t.Cleanup(func() {
		_ = os.RemoveAll(tempDir)
	})

	cfg := &config.UploadSessionConfig{
		SessionTTL:            5 * time.Minute,
		CleanupInterval:       1 * time.Minute,
		MaxConcurrentSessions: 10,
		TempDir:               tempDir,
	}

	logger, err := logpkg.New(&logpkg.Config{
		Level:  logpkg.LevelInfo,
		Format: "text",
		Output: "stdout",
	})
	require.NoError(t, err)

	manager, err := NewUploadSessionManager(cfg, logger, nil)
	require.NoError(t, err)

	instanceDir := manager.tempDir

	// Verify instance dir exists before Stop
	_, err = os.Stat(instanceDir)
	require.NoError(t, err)

	// Stop manager
	manager.Stop()

	// Instance dir should be removed (was empty)
	_, err = os.Stat(instanceDir)
	assert.True(t, os.IsNotExist(err), "empty instance dir should be removed after Stop")
}
