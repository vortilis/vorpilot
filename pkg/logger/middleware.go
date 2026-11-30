package logger

import (
	"context"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
)

// UnaryLoggingInterceptor creates middleware that logs unary gRPC calls.
func UnaryLoggingInterceptor(logger *Logger) grpc.UnaryServerInterceptor {
	return func(
		ctx context.Context,
		req interface{},
		info *grpc.UnaryServerInfo,
		handler grpc.UnaryHandler,
	) (interface{}, error) {
		// Generate a trace ID for the request
		traceID := generateTraceID(ctx)

		// Add the trace ID to the context
		ctx = context.WithValue(ctx, TraceIDKey, traceID)
		ctx = context.WithValue(ctx, ServiceKey, "scout")
		ctx = context.WithValue(ctx, MethodKey, info.FullMethod)

		// Log the incoming request
		start := time.Now()
		logger.LogGRPCRequest(ctx, info.FullMethod, req)

		// Run the handler
		resp, err := handler(ctx, req)
		duration := time.Since(start)

		// Log the result
		if err != nil {
			logger.LogGRPCError(ctx, info.FullMethod, err, duration)
		} else {
			logger.LogGRPCResponse(ctx, info.FullMethod, resp, duration)
		}

		return resp, err
	}
}

// StreamLoggingInterceptor creates middleware that logs streaming gRPC calls.
func StreamLoggingInterceptor(logger *Logger) grpc.StreamServerInterceptor {
	return func(
		srv interface{},
		stream grpc.ServerStream,
		info *grpc.StreamServerInfo,
		handler grpc.StreamHandler,
	) error {
		// Get the context from the stream
		ctx := stream.Context()

		// Generate a trace ID for the request
		traceID := generateTraceID(ctx)

		// Create a new context with the trace ID
		ctx = context.WithValue(ctx, TraceIDKey, traceID)
		ctx = context.WithValue(ctx, ServiceKey, "scout")
		ctx = context.WithValue(ctx, MethodKey, info.FullMethod)

		// Wrap the stream so it uses the new context
		wrappedStream := &wrappedServerStream{
			ServerStream: stream,
			ctx:          ctx,
		}

		// Log the start of the streaming request
		start := time.Now()
		logger.TypedWithContext(ctx, LogTypeGRPC).WithField("grpc.method", info.FullMethod).Info("gRPC stream started")

		// Run the handler
		err := handler(srv, wrappedStream)
		duration := time.Since(start)

		// Log the end of the streaming request with correct classification
		logger.LogGRPCStreamEnd(ctx, info.FullMethod, err, duration)

		return err
	}
}

// wrappedServerStream wraps ServerStream so it uses a custom context.
type wrappedServerStream struct {
	grpc.ServerStream
	ctx context.Context
}

// Context returns the custom context.
func (w *wrappedServerStream) Context() context.Context {
	return w.ctx
}

// generateTraceID generates a unique trace ID for a request.
func generateTraceID(ctx context.Context) string {
	// First try to take the trace ID from metadata (if the client sent one)
	if md, ok := metadata.FromIncomingContext(ctx); ok {
		if traceIDs := md.Get("x-trace-id"); len(traceIDs) > 0 {
			return traceIDs[0]
		}
	}

	// Generate a new UUID if none was found
	return uuid.New().String()
}

// AddTraceIDToOutgoingContext adds the trace ID to the outgoing context.
func AddTraceIDToOutgoingContext(ctx context.Context, traceID string) context.Context {
	md := metadata.Pairs("x-trace-id", traceID)
	return metadata.NewOutgoingContext(ctx, md)
}

// GetTraceIDFromContext extracts the trace ID from the context.
func GetTraceIDFromContext(ctx context.Context) string {
	if traceID := ctx.Value(TraceIDKey); traceID != nil {
		if id, ok := traceID.(string); ok {
			return id
		}
	}
	return ""
}

// WithTraceID adds the trace ID to the context.
func WithTraceID(ctx context.Context, traceID string) context.Context {
	return context.WithValue(ctx, TraceIDKey, traceID)
}

// WithService adds the service name to the context.
func WithService(ctx context.Context, service string) context.Context {
	return context.WithValue(ctx, ServiceKey, service)
}

// WithMethod adds the method name to the context.
func WithMethod(ctx context.Context, method string) context.Context {
	return context.WithValue(ctx, MethodKey, method)
}

// ChainUnaryInterceptors combines several unary interceptors.
func ChainUnaryInterceptors(interceptors ...grpc.UnaryServerInterceptor) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req interface{}, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (interface{}, error) {
		// Build the chain of interceptors
		chained := handler
		for i := len(interceptors) - 1; i >= 0; i-- {
			interceptor := interceptors[i]
			next := chained
			chained = func(currentCtx context.Context, currentReq interface{}) (interface{}, error) {
				return interceptor(currentCtx, currentReq, info, next)
			}
		}

		return chained(ctx, req)
	}
}

// ChainStreamInterceptors combines several streaming interceptors.
func ChainStreamInterceptors(interceptors ...grpc.StreamServerInterceptor) grpc.StreamServerInterceptor {
	return func(srv interface{}, stream grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		// Build the chain of interceptors
		chained := handler
		for i := len(interceptors) - 1; i >= 0; i-- {
			interceptor := interceptors[i]
			next := chained
			chained = func(currentSrv interface{}, currentStream grpc.ServerStream) error {
				return interceptor(currentSrv, currentStream, info, next)
			}
		}

		return chained(srv, stream)
	}
}
