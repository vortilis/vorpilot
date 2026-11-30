package session

import (
	"context"
	"errors"
	"io"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// mockSPDYConn simulates a SPDY connection for tests.
type mockSPDYConn struct {
	mu sync.Mutex

	readData  []byte
	readErr   error
	readCalls int

	writeErr   error
	writeCalls int

	closed     bool
	closeCalls int
}

func (m *mockSPDYConn) Read(p []byte) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.readCalls++

	if m.readErr != nil {
		return 0, m.readErr
	}

	if len(m.readData) == 0 {
		return 0, io.EOF
	}

	n := copy(p, m.readData)
	m.readData = m.readData[n:]
	return n, nil
}

func (m *mockSPDYConn) Write(p []byte) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.writeCalls++

	if m.writeErr != nil {
		return 0, m.writeErr
	}

	return len(p), nil
}

func (m *mockSPDYConn) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.closeCalls++
	m.closed = true
	return nil
}

// TestResilientSPDYWrapper_SuccessfulReadWrite checks a successful Read/Write
func TestResilientSPDYWrapper_SuccessfulReadWrite(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  logpkg.LevelInfo,
		Format: "json",
		Output: "stdout",
	})
	require.NoError(t, err)

	testData := []byte("hello from SPDY")
	mock := &mockSPDYConn{
		readData: testData,
	}

	var errorCallCount int
	var reconnectCallCount int

	factory := func(ctx context.Context) (SPDYConnection, error) {
		return mock, nil
	}

	wrapper := NewResilientSPDYWrapper(ResilientSPDYWrapperConfig{
		CreateSPDY: factory,
		OnError: func(err error, attempt int) {
			errorCallCount++
		},
		OnReconnected: func(attempt int) {
			reconnectCallCount++
		},
		MaxAttempts: 3,
		Timeout:     5 * time.Second,
		Logger:      logger,
	})

	// Init
	err = wrapper.Init()
	require.NoError(t, err)

	// Write
	n, err := wrapper.Write([]byte("test write"))
	assert.NoError(t, err)
	assert.Equal(t, 10, n)
	assert.Equal(t, 1, mock.writeCalls)

	// Read
	buf := make([]byte, 100)
	n, err = wrapper.Read(buf)
	assert.NoError(t, err)
	assert.Equal(t, len(testData), n)
	assert.Equal(t, testData, buf[:n])
	assert.Equal(t, 1, mock.readCalls)

	// Callbacks must NOT be called (success)
	assert.Equal(t, 0, errorCallCount)
	assert.Equal(t, 0, reconnectCallCount)

	// Close
	err = wrapper.Close()
	assert.NoError(t, err)
	assert.Equal(t, 1, mock.closeCalls)
}

// TestResilientSPDYWrapper_ReadError_AutoReconnect checks auto-reconnect on a Read error
func TestResilientSPDYWrapper_ReadError_AutoReconnect(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  logpkg.LevelInfo,
		Format: "json",
		Output: "stdout",
	})
	require.NoError(t, err)

	testData := []byte("success after reconnect")
	var connCount int

	var errorCallCount int
	var reconnectCallCount int

	factory := func(ctx context.Context) (SPDYConnection, error) {
		connCount++

		// The first conn returns an error
		if connCount == 1 {
			return &mockSPDYConn{
				readErr: errors.New("connection reset"),
			}, nil
		}

		// The second conn succeeds
		return &mockSPDYConn{
			readData: testData,
		}, nil
	}

	wrapper := NewResilientSPDYWrapper(ResilientSPDYWrapperConfig{
		CreateSPDY: factory,
		OnError: func(err error, attempt int) {
			errorCallCount++
			assert.Contains(t, err.Error(), "connection reset")
		},
		OnReconnected: func(attempt int) {
			reconnectCallCount++
			assert.Equal(t, 1, attempt) // Success on the first reconnect attempt
		},
		MaxAttempts: 3,
		Timeout:     5 * time.Second,
		Logger:      logger,
	})

	// Init
	err = wrapper.Init()
	require.NoError(t, err)
	assert.Equal(t, 1, connCount)

	// Read - must reconnect and return the data
	buf := make([]byte, 100)
	n, err := wrapper.Read(buf)
	assert.NoError(t, err)
	assert.Equal(t, len(testData), n)
	assert.Equal(t, testData, buf[:n])

	// Check that a reconnect happened
	assert.Equal(t, 2, connCount, "2 connections must be created")
	assert.Equal(t, 1, errorCallCount, "onError must be called once")
	assert.Equal(t, 1, reconnectCallCount, "onReconnected must be called once")
}

// TestResilientSPDYWrapper_WriteError_AutoReconnect checks auto-reconnect on a Write error
func TestResilientSPDYWrapper_WriteError_AutoReconnect(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  logpkg.LevelInfo,
		Format: "json",
		Output: "stdout",
	})
	require.NoError(t, err)

	var connCount int
	var errorCallCount int
	var reconnectCallCount int

	factory := func(ctx context.Context) (SPDYConnection, error) {
		connCount++

		// The first conn returns an error on Write
		if connCount == 1 {
			return &mockSPDYConn{
				writeErr: errors.New("write failed"),
			}, nil
		}

		// The second conn succeeds
		return &mockSPDYConn{}, nil
	}

	wrapper := NewResilientSPDYWrapper(ResilientSPDYWrapperConfig{
		CreateSPDY: factory,
		OnError: func(err error, attempt int) {
			errorCallCount++
		},
		OnReconnected: func(attempt int) {
			reconnectCallCount++
		},
		MaxAttempts: 3,
		Timeout:     5 * time.Second,
		Logger:      logger,
	})

	err = wrapper.Init()
	require.NoError(t, err)

	// Write - must reconnect and write successfully
	n, err := wrapper.Write([]byte("test"))
	assert.NoError(t, err)
	assert.Equal(t, 4, n)

	assert.Equal(t, 2, connCount)
	assert.Equal(t, 1, errorCallCount)
	assert.Equal(t, 1, reconnectCallCount)
}

// TestResilientSPDYWrapper_MaxAttemptsExceeded checks that max attempts is exceeded
func TestResilientSPDYWrapper_MaxAttemptsExceeded(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  logpkg.LevelInfo,
		Format: "json",
		Output: "stdout",
	})
	require.NoError(t, err)

	var connCount int
	var errorCallCount int
	var reconnectCallCount int

	factory := func(ctx context.Context) (SPDYConnection, error) {
		connCount++
		// Always return a conn with an error
		return &mockSPDYConn{
			writeErr: errors.New("persistent error"),
		}, nil
	}

	wrapper := NewResilientSPDYWrapper(ResilientSPDYWrapperConfig{
		CreateSPDY: factory,
		OnError: func(err error, attempt int) {
			errorCallCount++
		},
		OnReconnected: func(attempt int) {
			reconnectCallCount++
		},
		MaxAttempts: 3,
		Timeout:     5 * time.Second,
		Logger:      logger,
	})

	err = wrapper.Init()
	require.NoError(t, err)

	// Write - must fail after initial + 3 reconnect attempts
	n, err := wrapper.Write([]byte("test"))
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "failed after 3 reconnect attempts")
	assert.Equal(t, 0, n)

	// Semantics with MaxAttempts=3:
	// - attempt 0 (initial): Write fail → errorCallCount=1
	// - reconnect 1 success → reconnectCallCount=1
	// - attempt 1: Write fail → errorCallCount=2
	// - reconnect 2 success → reconnectCallCount=2
	// - attempt 2: Write fail → errorCallCount=3
	// - reconnect 3 success → reconnectCallCount=3
	// - attempt 3: Write fail → errorCallCount=4, max exceeded

	assert.Equal(t, 4, connCount, "expected 4 connections: init + 3 reconnects")
	assert.Equal(t, 4, errorCallCount, "expected 4 errors: initial + 3 reconnect attempts")
	assert.Equal(t, 3, reconnectCallCount, "expected 3 reconnects (all successful)")
}

// TestResilientSPDYWrapper_ExponentialBackoff checks exponential backoff
func TestResilientSPDYWrapper_ExponentialBackoff(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping backoff test in short mode")
	}

	logger, err := logpkg.New(&logpkg.Config{
		Level:  logpkg.LevelInfo,
		Format: "json",
		Output: "stdout",
	})
	require.NoError(t, err)

	var timestamps []time.Time
	mu := sync.Mutex{}

	var connCount int

	factory := func(ctx context.Context) (SPDYConnection, error) {
		mu.Lock()
		connCount++
		timestamps = append(timestamps, time.Now())
		mu.Unlock()

		// All attempts fail (init + 3 reconnects = 4 total)
		// MaxAttempts=3 means: initial + 3 reconnects = 4 connections
		return &mockSPDYConn{
			writeErr: errors.New("error"),
		}, nil
	}

	wrapper := NewResilientSPDYWrapper(ResilientSPDYWrapperConfig{
		CreateSPDY:  factory,
		MaxAttempts: 3,
		Timeout:     5 * time.Second,
		Logger:      logger,
	})

	err = wrapper.Init()
	require.NoError(t, err)

	// Write - must fail after initial + 3 reconnects
	_, err = wrapper.Write([]byte("test"))
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "failed after 3 reconnect attempts")

	// Check the timestamps against the backoff
	// Init (count=1): t0
	// Initial Write fail
	// Backoff 1s
	// Reconnect 1 (count=2): t0 + 1s
	// Write fail
	// Backoff 2s
	// Reconnect 2 (count=3): t0 + 3s
	// Write fail
	// Backoff 4s
	// Reconnect 3 (count=4): t0 + 7s
	// Write fail → max attempts exceeded

	mu.Lock()
	assert.Len(t, timestamps, 4, "expected 4 connection creates: init + 3 reconnect")

	// Check the intervals (with tolerance)
	if len(timestamps) >= 3 {
		// Between init and the first reconnect: ~1s
		diff1 := timestamps[1].Sub(timestamps[0])
		assert.GreaterOrEqual(t, diff1, 900*time.Millisecond)
		assert.LessOrEqual(t, diff1, 1500*time.Millisecond)

		// Between the first and the second reconnect: ~2s
		diff2 := timestamps[2].Sub(timestamps[1])
		assert.GreaterOrEqual(t, diff2, 1800*time.Millisecond)
		assert.LessOrEqual(t, diff2, 2500*time.Millisecond)
	}
	mu.Unlock()
}

// TestResilientSPDYWrapper_CloseGraceful checks graceful close
func TestResilientSPDYWrapper_CloseGraceful(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  logpkg.LevelInfo,
		Format: "json",
		Output: "stdout",
	})
	require.NoError(t, err)

	mock := &mockSPDYConn{
		readData: []byte("test"),
	}

	factory := func(ctx context.Context) (SPDYConnection, error) {
		return mock, nil
	}

	wrapper := NewResilientSPDYWrapper(ResilientSPDYWrapperConfig{
		CreateSPDY:  factory,
		MaxAttempts: 3,
		Timeout:     5 * time.Second,
		Logger:      logger,
	})

	err = wrapper.Init()
	require.NoError(t, err)

	// Close
	err = wrapper.Close()
	assert.NoError(t, err)
	assert.Equal(t, 1, mock.closeCalls)
	assert.True(t, mock.closed)

	// Read/Write after close must return EOF
	n, err := wrapper.Read(make([]byte, 10))
	assert.Equal(t, io.EOF, err)
	assert.Equal(t, 0, n)

	n, err = wrapper.Write([]byte("test"))
	assert.Equal(t, io.EOF, err)
	assert.Equal(t, 0, n)

	// A repeated Close must be idempotent
	err = wrapper.Close()
	assert.NoError(t, err)
	assert.Equal(t, 1, mock.closeCalls, "Close must be idempotent")
}
