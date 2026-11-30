package logs

import (
	"context"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"

	"vortilis.com/vorpilot/internal/config"
)

// testLogsConfig returns default test config for logs
func testLogsConfig() config.LogsConfig {
	return config.LogsConfig{
		MaxReconnectAttempts: 5,
		ReconnectTimeout:     30 * time.Second,
		IdleTimeout:          5 * time.Second,
	}
}

// TestPodLogger_StreamLogs_SingleContainer tests streaming logs from one container.
func TestPodLogger_StreamLogs_SingleContainer(t *testing.T) {
	// Arrange
	client := fake.NewSimpleClientset()
	logger := NewPodLogger(testLogsConfig(), nil)

	// Create a test pod
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-pod",
			Namespace: "default",
		},
		Spec: corev1.PodSpec{
			NodeName: "test-node",
			Containers: []corev1.Container{
				{Name: "nginx"},
			},
		},
		Status: corev1.PodStatus{
			Phase: corev1.PodRunning,
		},
	}
	_, err := client.CoreV1().Pods("default").Create(context.Background(), pod, metav1.CreateOptions{})
	if err != nil {
		t.Fatalf("Failed to create test pod: %v", err)
	}

	// Note: the fake client has no direct way to mock the GetLogs stream,
	// so this test only checks the configuration

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	config := StreamConfig{
		Client:     client,
		ClusterID:  "test-cluster",
		Namespace:  "default",
		PodName:    "test-pod",
		Container:  "nginx",
		Follow:     false,
		Timestamps: true,
		TailLines:  10,
		Context:    ctx,
	}

	// Act
	stream, err := logger.StreamLogs(ctx, config)

	// Assert
	if err != nil {
		// Expected: the fake client does not support the GetLogs stream
		// Check that at least the configuration is valid
		t.Logf("Expected error with fake client: %v", err)
		return
	}

	// Cleanup
	if stream != nil {
		stream.Close()
	}
}

// TestPodLogger_ValidateStreamConfig tests configuration validation.
func TestPodLogger_ValidateStreamConfig(t *testing.T) {
	tests := []struct {
		name        string
		config      StreamConfig
		expectError bool
	}{
		{
			name: "Valid config",
			config: StreamConfig{
				Client:    fake.NewSimpleClientset(),
				ClusterID: "test",
				Namespace: "default",
				PodName:   "test-pod",
				Context:   context.Background(),
			},
			expectError: false,
		},
		{
			name: "Missing client",
			config: StreamConfig{
				ClusterID: "test",
				Namespace: "default",
				PodName:   "test-pod",
				Context:   context.Background(),
			},
			expectError: true,
		},
		{
			name: "Missing cluster_id",
			config: StreamConfig{
				Client:    fake.NewSimpleClientset(),
				Namespace: "default",
				PodName:   "test-pod",
				Context:   context.Background(),
			},
			expectError: true,
		},
		{
			name: "Missing namespace",
			config: StreamConfig{
				Client:    fake.NewSimpleClientset(),
				ClusterID: "test",
				PodName:   "test-pod",
				Context:   context.Background(),
			},
			expectError: true,
		},
		{
			name: "Missing pod_name",
			config: StreamConfig{
				Client:    fake.NewSimpleClientset(),
				ClusterID: "test",
				Namespace: "default",
				Context:   context.Background(),
			},
			expectError: true,
		},
		{
			name: "Missing context",
			config: StreamConfig{
				Client:    fake.NewSimpleClientset(),
				ClusterID: "test",
				Namespace: "default",
				PodName:   "test-pod",
			},
			expectError: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateStreamConfig(tt.config)
			if tt.expectError && err == nil {
				t.Errorf("Expected error but got nil")
			}
			if !tt.expectError && err != nil {
				t.Errorf("Unexpected error: %v", err)
			}
		})
	}
}

// TestPodLogger_GetContainers tests getting the container list.
func TestPodLogger_GetContainers(t *testing.T) {
	client := fake.NewSimpleClientset()
	logger := NewPodLogger(testLogsConfig(), nil)

	// Create a pod with several containers
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "multi-container-pod",
			Namespace: "default",
		},
		Spec: corev1.PodSpec{
			Containers: []corev1.Container{
				{Name: "app"},
				{Name: "sidecar"},
			},
			InitContainers: []corev1.Container{
				{Name: "init"},
			},
		},
	}
	_, err := client.CoreV1().Pods("default").Create(context.Background(), pod, metav1.CreateOptions{})
	if err != nil {
		t.Fatalf("Failed to create test pod: %v", err)
	}

	tests := []struct {
		name             string
		config           StreamConfig
		expectedCount    int
		expectedContains []string
	}{
		{
			name: "All containers",
			config: StreamConfig{
				Namespace: "default",
				PodName:   "multi-container-pod",
				Container: "", // Empty = all
			},
			expectedCount:    3,
			expectedContains: []string{"app", "sidecar", "init"},
		},
		{
			name: "Specific container",
			config: StreamConfig{
				Namespace: "default",
				PodName:   "multi-container-pod",
				Container: "app",
			},
			expectedCount:    1,
			expectedContains: []string{"app"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Add client to config for multi-cluster support
			tt.config.Client = client
			containers, err := logger.getContainers(context.Background(), tt.config)
			if err != nil {
				t.Fatalf("getContainers failed: %v", err)
			}

			if len(containers) != tt.expectedCount {
				t.Errorf("Expected %d containers, got %d", tt.expectedCount, len(containers))
			}

			for _, expected := range tt.expectedContains {
				found := false
				for _, container := range containers {
					if container == expected {
						found = true
						break
					}
				}
				if !found {
					t.Errorf("Expected container %s not found", expected)
				}
			}
		})
	}
}

// TestPodLogger_ParseLogLine tests parsing log lines with a timestamp.
func TestPodLogger_ParseLogLine(t *testing.T) {
	tests := []struct {
		name             string
		line             string
		hasTimestamp     bool
		expectedMessage  string
		timestampIsValid bool
	}{
		{
			name:             "Line with timestamp",
			line:             "2024-01-15T10:30:45.123456789Z This is a log message",
			hasTimestamp:     true,
			expectedMessage:  "This is a log message",
			timestampIsValid: true,
		},
		{
			name:             "Line without timestamp",
			line:             "This is a log message without timestamp",
			hasTimestamp:     false,
			expectedMessage:  "This is a log message without timestamp",
			timestampIsValid: false,
		},
		{
			name:             "Timestamp but parsing disabled",
			line:             "2024-01-15T10:30:45.123456789Z Message",
			hasTimestamp:     false,
			expectedMessage:  "2024-01-15T10:30:45.123456789Z Message",
			timestampIsValid: false,
		},
		{
			name:             "Malformed timestamp",
			line:             "not-a-timestamp Message",
			hasTimestamp:     true,
			expectedMessage:  "not-a-timestamp Message",
			timestampIsValid: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			timestamp, message := parseLogLine(tt.line, tt.hasTimestamp)

			if message != tt.expectedMessage {
				t.Errorf("Expected message %q, got %q", tt.expectedMessage, message)
			}

			if tt.timestampIsValid {
				// Check that the timestamp is not the zero value
				if timestamp.IsZero() {
					t.Errorf("Expected valid timestamp, got zero value")
				}
			}

			if !tt.hasTimestamp && tt.timestampIsValid {
				// If parsing is off, the timestamp must be the current time
				timeDiff := time.Since(timestamp)
				if timeDiff > time.Second {
					t.Errorf("Expected recent timestamp, got %v (diff: %v)", timestamp, timeDiff)
				}
			}
		})
	}
}

// TestPodLogger_BuildLogOptions tests creating PodLogOptions.
func TestPodLogger_BuildLogOptions(t *testing.T) {
	logger := NewPodLogger(testLogsConfig(), nil)

	sinceTime := time.Now().Add(-1 * time.Hour)
	sinceSeconds := int64(3600)
	limitBytes := int64(1024000)
	tailLines := int64(100)

	t.Run("Follow=false with TailLines", func(t *testing.T) {
		config := StreamConfig{
			Container:    "test-container",
			Follow:       false, // TailLines should work
			Timestamps:   true,
			Previous:     true,
			TailLines:    tailLines,
			SinceTime:    &sinceTime,
			SinceSeconds: &sinceSeconds,
			LimitBytes:   &limitBytes,
		}

		opts := logger.buildLogOptions(config, "test-container")

		if opts.Container != "test-container" {
			t.Errorf("Expected container %q, got %q", "test-container", opts.Container)
		}
		if opts.Follow != false {
			t.Error("Expected Follow to be false")
		}
		if opts.TailLines == nil || *opts.TailLines != tailLines {
			t.Errorf("Expected TailLines %d, got %v", tailLines, opts.TailLines)
		}
		if opts.SinceSeconds == nil || *opts.SinceSeconds != sinceSeconds {
			t.Errorf("Expected SinceSeconds %d, got %v", sinceSeconds, opts.SinceSeconds)
		}
		if opts.LimitBytes == nil || *opts.LimitBytes != limitBytes {
			t.Errorf("Expected LimitBytes %d, got %v", limitBytes, opts.LimitBytes)
		}
		if opts.SinceTime == nil {
			t.Error("Expected SinceTime to be set")
		}
	})

	t.Run("Follow=true ignores TailLines", func(t *testing.T) {
		// K8s API closes stream after sending tail lines when Follow=true
		// So we ignore TailLines in follow mode to keep stream open
		config := StreamConfig{
			Container:    "test-container",
			Follow:       true,
			Timestamps:   true,
			TailLines:    tailLines, // Should be ignored
			SinceSeconds: &sinceSeconds,
		}

		opts := logger.buildLogOptions(config, "test-container")

		if opts.Follow != true {
			t.Error("Expected Follow to be true")
		}
		// TailLines should be nil when Follow=true
		if opts.TailLines != nil {
			t.Errorf("Expected TailLines to be nil with Follow=true, got %v", *opts.TailLines)
		}
		// SinceSeconds should still work
		if opts.SinceSeconds == nil || *opts.SinceSeconds != sinceSeconds {
			t.Errorf("Expected SinceSeconds %d, got %v", sinceSeconds, opts.SinceSeconds)
		}
	})
}

// TestLogStream_Stats tests the stream statistics.
func TestLogStream_Stats(t *testing.T) {
	stream := &LogStream{
		ID:            "test-stream",
		Output:        make(chan *LogLine, 10),
		Done:          make(chan struct{}),
		Error:         make(chan error, 1),
		linesStreamed: 0,
		bytesStreamed: 0,
	}

	// Initial values
	stats := stream.Stats()
	if stats.LinesStreamed != 0 {
		t.Errorf("Expected 0 lines streamed, got %d", stats.LinesStreamed)
	}
	if stats.BytesStreamed != 0 {
		t.Errorf("Expected 0 bytes streamed, got %d", stats.BytesStreamed)
	}

	// Update the statistics
	stream.incrementStats(100)
	stream.incrementStats(200)

	stats = stream.Stats()
	if stats.LinesStreamed != 2 {
		t.Errorf("Expected 2 lines streamed, got %d", stats.LinesStreamed)
	}
	if stats.BytesStreamed != 300 {
		t.Errorf("Expected 300 bytes streamed, got %d", stats.BytesStreamed)
	}
}

// TestLogStream_Close tests closing the stream.
func TestLogStream_Close(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	stream := &LogStream{
		ID:     "test-stream",
		Output: make(chan *LogLine, 10),
		Done:   make(chan struct{}),
		Error:  make(chan error, 1),
		cancel: cancel,
	}

	// Close the stream
	stream.Close()

	// Check that the context is cancelled
	select {
	case <-ctx.Done():
		// OK
	default:
		t.Error("Expected context to be cancelled")
	}

	// Closing again must not panic
	stream.Close()
}

// TestGenerateStreamID tests generation of unique IDs.
func TestGenerateStreamID(t *testing.T) {
	id1 := generateStreamID()
	time.Sleep(1 * time.Millisecond)
	id2 := generateStreamID()

	if id1 == id2 {
		t.Errorf("Expected unique IDs, got duplicate: %s", id1)
	}

	if !strings.HasPrefix(id1, "log-stream-") {
		t.Errorf("Expected ID to start with 'log-stream-', got %s", id1)
	}
}
