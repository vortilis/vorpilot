// access_log.go writes Scout's access log: one JSON line at INFO per public
// RPC (a stream: one when it opens, one when it closes), log_type ACCESS, with
// the method, status code, duration, the cluster it was about (target_cluster)
// and, when an extension can hash who called, user_hash. No user name, no
// namespace, no object. Frequent service calls an extension names are left
// out (AccessLog.Skip); the core's own polls are written at DEBUG. Enough to
// tell, from Loki or VictoriaLogs, how many people use a hub, how much, on
// which clusters, with which methods.
package server

import (
	"context"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/identity"
	"vortilis.com/vorpilot/internal/observability/ops"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// AccessLog is an extension's part of the access log; both fields optional.
type AccessLog struct {
	// Hash returns the user_hash of a user (a keyed hash, stable within the
	// installation); without it the field is left out.
	Hash func(user string) string
	// Skip leaves out a method of the extension's own that is called too often
	// to log (a session check every minute, for instance).
	Skip func(fullMethod string) bool
}

// clusterFields are the request fields naming a cluster, looked up on the
// request and on its first nested message (a resource reference, a selector).
var clusterFields = []protoreflect.Name{"cluster_id", "cluster_name", "cluster"}

type accessLogger struct {
	log *logpkg.Logger
	ext AccessLog
}

func newAccessLogger(log *logpkg.Logger, ext AccessLog) *accessLogger {
	return &accessLogger{log: log, ext: ext}
}

// skipped: the calls the extension leaves out of the log, its own.
func (a *accessLogger) skipped(method string) bool {
	return a.ext.Skip != nil && a.ext.Skip(method)
}

// polledMethods are the core's calls its clients repeat on a timer: every
// open tab lists its port-forwards every 10 seconds. Their lines go to DEBUG,
// where they still help to follow one client, instead of drowning the
// INFO lines of what people do.
var polledMethods = map[string]bool{
	pbv1.SessionService_ListPortForwardSessions_FullMethodName: true,
}

// unary logs one line per call.
func (a *accessLogger) unary() grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		if a.skipped(info.FullMethod) {
			return handler(ctx, req)
		}
		start := time.Now()
		resp, err := handler(ctx, req)
		a.write(ctx, info.FullMethod, "call", clusterOf(req), err, time.Since(start))
		return resp, err
	}
}

// stream logs the open and, with the cluster of the first request message,
// the close.
func (a *accessLogger) stream() grpc.StreamServerInterceptor {
	return func(srv any, stream grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		if a.skipped(info.FullMethod) {
			return handler(srv, stream)
		}
		ctx := stream.Context()
		a.write(ctx, info.FullMethod, "open", "", nil, 0)
		recorder := &firstMessageRecorder{ServerStream: stream}
		start := time.Now()
		err := handler(srv, recorder)
		a.write(ctx, info.FullMethod, "close", recorder.cluster, err, time.Since(start))
		return err
	}
}

func (a *accessLogger) write(ctx context.Context, method, event, clusterID string, err error, elapsed time.Duration) {
	fields := map[string]any{
		"method": method,
		"event":  event,
	}
	if event != "open" {
		fields["code"] = status.Code(err).String()
		fields["duration_ms"] = elapsed.Milliseconds()
	}
	if clusterID != "" {
		fields[ops.TargetClusterLabel] = ops.ClusterName(clusterID)
	}
	if a.ext.Hash != nil {
		if user := identity.UserFromContext(ctx); user != "" {
			fields["user_hash"] = a.ext.Hash(user)
		}
	}
	entry := a.log.TypedWithFields(logpkg.LogTypeAccess, fields)
	if polledMethods[method] {
		entry.Debug("access")
		return
	}
	entry.Info("access")
}

// firstMessageRecorder remembers the cluster of the first message the client
// sent on a stream.
type firstMessageRecorder struct {
	grpc.ServerStream
	seen    bool
	cluster string
}

func (r *firstMessageRecorder) RecvMsg(m any) error {
	err := r.ServerStream.RecvMsg(m)
	if err == nil && !r.seen {
		r.seen = true
		r.cluster = clusterOf(m)
	}
	return err
}

// clusterOf returns the cluster a request names: a cluster field of the
// message or of a message field directly in it; "" when none.
func clusterOf(req any) string {
	message, ok := req.(proto.Message)
	if !ok || message == nil {
		return ""
	}
	reflected := message.ProtoReflect()
	if id := clusterField(reflected); id != "" {
		return id
	}
	var nested string
	reflected.Range(func(field protoreflect.FieldDescriptor, value protoreflect.Value) bool {
		if field.Kind() == protoreflect.MessageKind && !field.IsList() && !field.IsMap() {
			nested = clusterField(value.Message())
		}
		return nested == ""
	})
	return nested
}

func clusterField(message protoreflect.Message) string {
	fields := message.Descriptor().Fields()
	for _, name := range clusterFields {
		if field := fields.ByName(name); field != nil && field.Kind() == protoreflect.StringKind && !field.IsList() {
			if value := message.Get(field).String(); value != "" {
				return value
			}
		}
	}
	return ""
}
