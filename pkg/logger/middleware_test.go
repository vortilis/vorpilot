// middleware_test.go — the gRPC logging interceptors: trace IDs in the context,
// the chain helpers, and which calls are logged at which level (a successful
// unary call only at DEBUG, without any work below it; failures always).
package logger

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/sirupsen/logrus"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

func TestGenerateTraceID(t *testing.T) {
	tests := []struct {
		name     string
		ctx      context.Context
		hasTrace bool
	}{
		{
			name:     "Empty context",
			ctx:      context.Background(),
			hasTrace: false,
		},
		{
			name: "Context with existing trace ID in metadata",
			ctx: metadata.NewIncomingContext(
				context.Background(),
				metadata.Pairs("x-trace-id", "existing-trace-123"),
			),
			hasTrace: true,
		},
		{
			name: "Context with empty metadata",
			ctx: metadata.NewIncomingContext(
				context.Background(),
				metadata.New(map[string]string{}),
			),
			hasTrace: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			traceID := generateTraceID(tt.ctx)

			if traceID == "" {
				t.Error("Expected non-empty trace ID")
			}

			if tt.hasTrace {
				expectedTrace := "existing-trace-123"
				if traceID != expectedTrace {
					t.Errorf("Expected trace ID %s, got %s", expectedTrace, traceID)
				}
			} else {
				// For new trace IDs check that they look like a UUID
				if len(traceID) < 10 {
					t.Error("Generated trace ID seems too short")
				}
			}
		})
	}
}

func TestAddTraceIDToOutgoingContext(t *testing.T) {
	ctx := context.Background()
	traceID := "test-trace-123"

	newCtx := AddTraceIDToOutgoingContext(ctx, traceID)

	// Check that the trace ID was added to the metadata
	md, ok := metadata.FromOutgoingContext(newCtx)
	if !ok {
		t.Fatal("Expected metadata in outgoing context")
	}

	traceIDs := md.Get("x-trace-id")
	if len(traceIDs) == 0 {
		t.Fatal("Expected trace ID in metadata")
	}

	if traceIDs[0] != traceID {
		t.Errorf("Expected trace ID %s, got %s", traceID, traceIDs[0])
	}
}

func TestGetTraceIDFromContext(t *testing.T) {
	tests := []struct {
		name     string
		ctx      context.Context
		expected string
	}{
		{
			name:     "Empty context",
			ctx:      context.Background(),
			expected: "",
		},
		{
			name:     "Context with trace ID",
			ctx:      context.WithValue(context.Background(), TraceIDKey, "test-trace-123"),
			expected: "test-trace-123",
		},
		{
			name:     "Context with non-string trace ID",
			ctx:      context.WithValue(context.Background(), TraceIDKey, 123),
			expected: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			traceID := GetTraceIDFromContext(tt.ctx)

			if traceID != tt.expected {
				t.Errorf("Expected trace ID %s, got %s", tt.expected, traceID)
			}
		})
	}
}

func TestWithTraceID(t *testing.T) {
	ctx := context.Background()
	traceID := "test-trace-123"

	newCtx := WithTraceID(ctx, traceID)

	retrievedTraceID := GetTraceIDFromContext(newCtx)
	if retrievedTraceID != traceID {
		t.Errorf("Expected trace ID %s, got %s", traceID, retrievedTraceID)
	}
}

func TestWithService(t *testing.T) {
	ctx := context.Background()
	service := "test-service"

	newCtx := WithService(ctx, service)

	retrievedService := newCtx.Value(ServiceKey)
	if retrievedService != service {
		t.Errorf("Expected service %s, got %v", service, retrievedService)
	}
}

func TestWithMethod(t *testing.T) {
	ctx := context.Background()
	method := "test-method"

	newCtx := WithMethod(ctx, method)

	retrievedMethod := newCtx.Value(MethodKey)
	if retrievedMethod != method {
		t.Errorf("Expected method %s, got %v", method, retrievedMethod)
	}
}

func TestWrappedServerStream_Context(t *testing.T) {
	// Create a mock ServerStream
	mockStream := &mockServerStream{
		ctx: context.Background(),
	}

	// Create a new context
	newCtx := WithTraceID(context.Background(), "test-trace")

	// Wrap the stream
	wrapped := &wrappedServerStream{
		ServerStream: mockStream,
		ctx:          newCtx,
	}

	// Check that Context() returns the new context
	ctx := wrapped.Context()
	traceID := GetTraceIDFromContext(ctx)

	if traceID != "test-trace" {
		t.Errorf("Expected trace ID test-trace, got %s", traceID)
	}
}

func TestUnaryLoggingInterceptor(t *testing.T) {
	// Create a test logger
	logger, err := New(DefaultConfig())
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}

	// Create the interceptor
	interceptor := UnaryLoggingInterceptor(logger)

	// Create a test handler
	handler := func(ctx context.Context, req interface{}) (interface{}, error) {
		// Check that the trace ID was added to the context
		traceID := GetTraceIDFromContext(ctx)
		if traceID == "" {
			t.Error("Expected trace ID in context")
		}

		// Check that the service was added to the context
		service := ctx.Value(ServiceKey)
		if service != "scout" {
			t.Errorf("Expected service scout, got %v", service)
		}

		return "test response", nil
	}

	// Create a test UnaryServerInfo
	info := &grpc.UnaryServerInfo{
		FullMethod: "/test.Service/TestMethod",
	}

	// Run the interceptor
	ctx := context.Background()
	response, err := interceptor(ctx, "test request", info, handler)

	if err != nil {
		t.Errorf("Unexpected error: %v", err)
	}

	if response != "test response" {
		t.Errorf("Expected response 'test response', got %v", response)
	}
}

// renderCounter counts how often a formatter renders it: a successful call
// below DEBUG must not render the request or the response at all.
type renderCounter struct{ renders *int }

func (r renderCounter) String() string {
	*r.renders++
	return "rendered"
}

// bufferLogger is a JSON logger at the given level writing into a buffer.
func bufferLogger(level logrus.Level) (*Logger, *bytes.Buffer) {
	var buf bytes.Buffer
	raw := logrus.New()
	raw.SetOutput(&buf)
	raw.SetFormatter(&logrus.JSONFormatter{})
	raw.SetLevel(level)
	return &Logger{logger: raw, component: "test"}, &buf
}

// logLines decodes the JSON lines of buf.
func logLines(t *testing.T, buf *bytes.Buffer) []map[string]interface{} {
	t.Helper()
	var lines []map[string]interface{}
	for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		if line == "" {
			continue
		}
		var entry map[string]interface{}
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatalf("not a JSON log line: %q: %v", line, err)
		}
		lines = append(lines, entry)
	}
	return lines
}

func TestUnaryLoggingInterceptorLevels(t *testing.T) {
	info := &grpc.UnaryServerInfo{FullMethod: "/test.Service/Poll"}
	renders := 0
	request, response := renderCounter{&renders}, renderCounter{&renders}
	ok := func(context.Context, interface{}) (interface{}, error) { return response, nil }
	failed := func(context.Context, interface{}) (interface{}, error) {
		return nil, status.Error(codes.Unavailable, "cluster down")
	}

	t.Run("a successful call writes nothing below DEBUG and renders nothing", func(t *testing.T) {
		logger, buf := bufferLogger(logrus.InfoLevel)
		if _, err := UnaryLoggingInterceptor(logger)(context.Background(), request, info, ok); err != nil {
			t.Fatal(err)
		}
		if buf.Len() != 0 {
			t.Errorf("expected no log lines at INFO, got %q", buf.String())
		}
		if renders != 0 {
			t.Errorf("request or response rendered %d times at INFO", renders)
		}
	})

	t.Run("at DEBUG a successful call writes the request and the response", func(t *testing.T) {
		logger, buf := bufferLogger(logrus.DebugLevel)
		if _, err := UnaryLoggingInterceptor(logger)(context.Background(), request, info, ok); err != nil {
			t.Fatal(err)
		}
		lines := logLines(t, buf)
		if len(lines) != 2 {
			t.Fatalf("expected 2 lines at DEBUG, got %d: %q", len(lines), buf.String())
		}
		for i, msg := range []string{"gRPC request received", "gRPC response sent"} {
			if lines[i]["msg"] != msg || lines[i]["level"] != "debug" {
				t.Errorf("line %d: got %v at %v, want %q at debug", i, lines[i]["msg"], lines[i]["level"], msg)
			}
		}
	})

	t.Run("a failed call is logged at every level", func(t *testing.T) {
		for _, level := range []logrus.Level{logrus.InfoLevel, logrus.WarnLevel, logrus.ErrorLevel} {
			logger, buf := bufferLogger(level)
			if _, err := UnaryLoggingInterceptor(logger)(context.Background(), request, info, failed); err == nil {
				t.Fatal("expected the handler's error")
			}
			lines := logLines(t, buf)
			if len(lines) != 1 || lines[0]["msg"] != "gRPC request failed" || lines[0]["grpc.code"] != "Unavailable" {
				t.Errorf("at %s: expected one failure line, got %q", level, buf.String())
			}
		}
	})
}

func TestSuccessfulCallLogsAllocateNothingBelowDebug(t *testing.T) {
	logger, _ := bufferLogger(logrus.InfoLevel)
	ctx := context.WithValue(context.Background(), TraceIDKey, "trace-1")
	request, response := wrapperspb.String("request"), wrapperspb.String("response")
	allocs := testing.AllocsPerRun(100, func() {
		logger.LogGRPCRequest(ctx, "/test.Service/Poll", request)
		logger.LogGRPCResponse(ctx, "/test.Service/Poll", response, time.Millisecond)
	})
	if allocs != 0 {
		t.Errorf("a successful call allocates %.0f times per call at INFO, want 0", allocs)
	}
}

func TestMessageSize(t *testing.T) {
	message := wrapperspb.String("forty-two")
	if got, want := messageSize(message), proto.Size(message); got != want {
		t.Errorf("a protobuf message: size %d, want its wire size %d", got, want)
	}
	if got := messageSize("abc"); got != 3 {
		t.Errorf("a plain value: size %d, want the length of its printed form 3", got)
	}
}

func TestRequestBodyNeverReachesTheLog(t *testing.T) {
	logger, buf := bufferLogger(logrus.DebugLevel)
	secret := wrapperspb.String("license-key-0123456789")

	logger.LogGRPCRequest(context.Background(), "/test.Service/Activate", secret)

	if strings.Contains(buf.String(), "license-key-0123456789") {
		t.Fatalf("the request body reached the log: %q", buf.String())
	}
	lines := logLines(t, buf)
	if len(lines) != 1 {
		t.Fatalf("expected one line, got %q", buf.String())
	}
	if lines[0]["request_type"] != "*wrapperspb.StringValue" {
		t.Errorf("request_type: got %v", lines[0]["request_type"])
	}
	if lines[0]["request_size"] != float64(proto.Size(secret)) {
		t.Errorf("request_size: got %v, want %d", lines[0]["request_size"], proto.Size(secret))
	}
}

func TestChainUnaryInterceptors(t *testing.T) {
	// Call order tracker
	callOrder := []string{}

	// Create test interceptors
	interceptor1 := func(ctx context.Context, req interface{}, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (interface{}, error) {
		callOrder = append(callOrder, "interceptor1")
		return handler(ctx, req)
	}

	interceptor2 := func(ctx context.Context, req interface{}, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (interface{}, error) {
		callOrder = append(callOrder, "interceptor2")
		return handler(ctx, req)
	}

	// Create the handler
	handler := func(ctx context.Context, req interface{}) (interface{}, error) {
		callOrder = append(callOrder, "handler")
		return "response", nil
	}

	// Create the chain of interceptors
	chained := ChainUnaryInterceptors(interceptor1, interceptor2)

	// Run the chain
	info := &grpc.UnaryServerInfo{FullMethod: "/test.Service/TestMethod"}
	response, err := chained(context.Background(), "request", info, handler)

	if err != nil {
		t.Errorf("Unexpected error: %v", err)
	}

	if response != "response" {
		t.Errorf("Expected response 'response', got %v", response)
	}

	// Check the call order
	expectedOrder := []string{"interceptor1", "interceptor2", "handler"}
	if len(callOrder) != len(expectedOrder) {
		t.Errorf("Expected %d calls, got %d", len(expectedOrder), len(callOrder))
	}

	for i, expected := range expectedOrder {
		if i >= len(callOrder) || callOrder[i] != expected {
			t.Errorf("Expected call %d to be %s, got %v", i, expected, callOrder)
			break
		}
	}
}

// Mock ServerStream for testing
type mockServerStream struct {
	ctx context.Context
}

func (m *mockServerStream) SetHeader(metadata.MD) error  { return nil }
func (m *mockServerStream) SendHeader(metadata.MD) error { return nil }
func (m *mockServerStream) SetTrailer(metadata.MD)       {}
func (m *mockServerStream) Context() context.Context     { return m.ctx }
func (m *mockServerStream) SendMsg(interface{}) error    { return nil }
func (m *mockServerStream) RecvMsg(interface{}) error    { return nil }
