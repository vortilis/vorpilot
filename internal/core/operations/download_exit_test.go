// Package operations - the download's end: the archive is read up to its
// end-of-archive marker without waiting for the stream's EOF (the pod's
// process waits for Scout to close stdin first, so the file's tail is not
// dropped with the exec transport), and the exec is awaited with a bounded
// grace.
package operations

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	utilexec "k8s.io/client-go/util/exec"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/config"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

func exitTestHandler(t *testing.T) *FileCopyHandler {
	t.Helper()
	logger, err := logpkg.New(&logpkg.Config{Level: logpkg.LevelInfo, Format: "text", Output: "stdout"})
	require.NoError(t, err)
	return NewFileCopyHandler(NewOperationHandler(nil, nil, "", logger), logger, nil, nil)
}

// openTarStream is the pod's stdout as Scout sees it before the process
// exits: the archive, then nothing — no EOF until the test closes it.
func openTarStream(t *testing.T, content []byte) (io.Reader, func()) {
	t.Helper()
	blockReader, blockWriter := io.Pipe()
	t.Cleanup(func() { _ = blockWriter.Close() })
	return io.MultiReader(createTarBuffer(t, "big.bin", content), blockReader), func() { _ = blockWriter.Close() }
}

func returnsWithin(t *testing.T, d time.Duration, f func() error) error {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- f() }()
	select {
	case err := <-done:
		return err
	case <-time.After(d):
		t.Fatalf("did not return within %v: it waits for the stream's EOF", d)
		return nil
	}
}

func TestStreamTarToClient_ReturnsAtArchiveEnd(t *testing.T) {
	handler := exitTestHandler(t)
	content := make([]byte, 200*1024)
	stream, _ := openTarStream(t, content)
	sink := newMockDownloadStream()

	err := returnsWithin(t, 5*time.Second, func() error {
		return handler.streamTarToClient(stream, sink, 32768)
	})
	require.NoError(t, err)

	var received int
	for _, chunk := range sink.chunks {
		received += len(chunk.Data)
	}
	assert.Equal(t, len(content), received)
}

func TestStreamTarToFile_ReturnsAtArchiveEnd(t *testing.T) {
	handler := exitTestHandler(t)
	stream, _ := openTarStream(t, []byte("local path download"))
	target := filepath.Join(t.TempDir(), "out.tmp")

	err := returnsWithin(t, 5*time.Second, func() error {
		return handler.streamTarToFile(stream, newMockDownloadStream(), target, testProgressInterval)
	})
	require.NoError(t, err)
}

func TestAwaitExec_ResultBeforeGrace(t *testing.T) {
	errChan := make(chan error, 1)
	errChan <- errors.New("exit code 2")
	cancelled := false

	err, didCancel := awaitExec(errChan, func() { cancelled = true }, time.Second)
	assert.EqualError(t, err, "exit code 2")
	assert.False(t, didCancel)
	assert.False(t, cancelled)
}

func TestAwaitExec_CancelsPastGrace(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	errChan := make(chan error, 1)
	go func() { // an exec whose transport never carries the stdin close
		<-ctx.Done()
		errChan <- ctx.Err()
	}()

	err, didCancel := awaitExec(errChan, cancel, 50*time.Millisecond)
	assert.True(t, didCancel)
	assert.ErrorIs(t, err, context.Canceled)
}

// exitStatus finds tar's status through the wrapping executeDownload adds: a
// complete archive with status 1 (GNU tar's "file changed as we read it") is
// kept as a success.
func TestExitStatus(t *testing.T) {
	wrapped := fmt.Errorf("exec command failed: %w",
		fmt.Errorf("failed to execute command: %w", utilexec.CodeExitError{Err: errors.New("exit 1"), Code: 1}))
	assert.Equal(t, 1, exitStatus(wrapped))
	assert.Equal(t, -1, exitStatus(errors.New("stream reset")))
	assert.Equal(t, -1, exitStatus(nil))
}

// settledExecErr: after an archive read in full, a client that left, a cancel
// past the grace and tar's status 1 are no error; a failed read keeps the
// exec's error, and so does any other exit status.
func TestSettledExecErr(t *testing.T) {
	handler := exitTestHandler(t)
	req := &pbv1.DownloadFileRequest{PodName: "p", SourcePath: "/f"}
	live := context.Background()
	gone, cancel := context.WithCancel(context.Background())
	cancel()
	exit := func(code int) error {
		return fmt.Errorf("exec command failed: %w", utilexec.CodeExitError{Err: errors.New("exit"), Code: code})
	}

	tests := []struct {
		name      string
		ctx       context.Context
		streamErr error
		execErr   error
		cancelled bool
		wantErr   bool
	}{
		{"client left after the whole file", gone, nil, context.Canceled, false, false},
		{"read failed, client gone", gone, errors.New("unexpected EOF"), context.Canceled, false, true},
		{"cancelled past the grace", live, nil, context.Canceled, true, false},
		{"file changed as it was read", live, nil, exit(1), false, false},
		{"other exit status", live, nil, exit(2), false, true},
		{"clean exit", live, nil, nil, false, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := handler.settledExecErr(tt.ctx, req, tt.streamErr, tt.execErr, tt.cancelled, "")
			if (err != nil) != tt.wantErr {
				t.Errorf("settledExecErr = %v, want error: %v", err, tt.wantErr)
			}
		})
	}
}

func TestDownloadExitGrace(t *testing.T) {
	handler := exitTestHandler(t)
	assert.Equal(t, defaultDownloadExitGrace, handler.downloadExitGrace())

	handler.downloadConfig = &config.DownloadConfig{ExitGrace: 3 * time.Second}
	assert.Equal(t, 3*time.Second, handler.downloadExitGrace())

	handler.downloadConfig = &config.DownloadConfig{}
	assert.Equal(t, defaultDownloadExitGrace, handler.downloadExitGrace())
}
