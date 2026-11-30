// grpc.go counts gRPC calls: requests by method and code, unary latency,
// open streams and their lifetime. The interceptors are building blocks: the
// core puts them first in its public chain (so a call the policy or the guard
// refuses counts with its code), an extension adds them to chains of its own.
// The method label is bounded: a call to a method the server does not register
// reaches a stream interceptor only through grpc.UnknownServiceHandler, which
// gRPC runs with a nil service; such a call counts as unknownMethod, never
// under the name the client chose.
package ops

import (
	"context"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"google.golang.org/grpc"
	"google.golang.org/grpc/status"
)

var (
	grpcRequests = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "scout_grpc_requests_total",
		Help: "Finished gRPC calls, unary and streaming, by full method and status code.",
	}, []string{"method", "code"})

	grpcRequestDuration = prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "scout_grpc_request_duration_seconds",
		Help:    "Duration of unary gRPC calls, by full method.",
		Buckets: prometheus.ExponentialBuckets(0.005, 2, 12),
	}, []string{"method"})

	grpcStreamsOpen = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "scout_grpc_streams_open",
		Help: "Server streams open now, by full method.",
	}, []string{"method"})

	grpcStreamDuration = prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name: "scout_grpc_stream_duration_seconds",
		Help: "Lifetime of finished server streams, by full method.",
		// 1s to about 18h: a watch lives as long as the page that opened it.
		Buckets: prometheus.ExponentialBuckets(1, 4, 9),
	}, []string{"method"})
)

// UnaryMetricsInterceptor counts a unary call and times it.
func UnaryMetricsInterceptor() grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		start := time.Now()
		resp, err := handler(ctx, req)
		grpcRequestDuration.WithLabelValues(info.FullMethod).Observe(time.Since(start).Seconds())
		grpcRequests.WithLabelValues(info.FullMethod, status.Code(err).String()).Inc()
		return resp, err
	}
}

// unknownMethod is the method label of a call to no registered method.
const unknownMethod = "unknown"

// StreamMetricsInterceptor counts a stream while it is open and when it ends.
func StreamMetricsInterceptor() grpc.StreamServerInterceptor {
	return func(srv any, stream grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		method := info.FullMethod
		if srv == nil {
			// The unknown-service handler: the name is the client's.
			method = unknownMethod
		}
		open := grpcStreamsOpen.WithLabelValues(method)
		open.Inc()
		start := time.Now()
		err := handler(srv, stream)
		open.Dec()
		grpcStreamDuration.WithLabelValues(method).Observe(time.Since(start).Seconds())
		grpcRequests.WithLabelValues(method, status.Code(err).String()).Inc()
		return err
	}
}
