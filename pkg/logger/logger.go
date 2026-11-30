// Package logger provides structured JSON logging for Scout.
// It includes context logging with a trace ID, gRPC middleware and level configuration.
package logger

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/sirupsen/logrus"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

// LogLevel is the logging level.
type LogLevel string

const (
	// LevelDebug - debug messages
	LevelDebug LogLevel = "DEBUG"
	// LevelInfo - informational messages
	LevelInfo LogLevel = "INFO"
	// LevelWarn - warnings
	LevelWarn LogLevel = "WARN"
	// LevelError - errors
	LevelError LogLevel = "ERROR"
)

// ContextKey is the type of the context keys.
type ContextKey string

const (
	// TraceIDKey - the key for the trace ID in the context
	TraceIDKey ContextKey = "trace_id"
	// ServiceKey - the key for the service name in the context
	ServiceKey ContextKey = "service"
	// MethodKey - the key for the method name in the context
	MethodKey ContextKey = "method"
)

// Logger is the interface for structured logging.
type Logger struct {
	logger    *logrus.Logger
	component string
}

// Config is the logger configuration.
type Config struct {
	Level            LogLevel `json:"level" mapstructure:"level"`
	Format           string   `json:"format" mapstructure:"format"`                         // json, text, or colored
	Output           string   `json:"output" mapstructure:"output"`                         // stdout, stderr, or a file path
	Component        string   `json:"component" mapstructure:"component"`                   // component name
	UseColoredOutput bool     `json:"use_colored_output" mapstructure:"use_colored_output"` // use colored output
	ForceLogTypes    bool     `json:"force_log_types" mapstructure:"force_log_types"`       // require log types
}

// DefaultConfig returns the default configuration.
func DefaultConfig() *Config {
	return &Config{
		Level:            LevelInfo,
		Format:           "json",
		Output:           "stdout",
		Component:        "scout",
		UseColoredOutput: false,
		ForceLogTypes:    false,
	}
}

// New creates a new logger with the given configuration.
func New(config *Config) (*Logger, error) {
	if config == nil {
		config = DefaultConfig()
	}

	logger := logrus.New()

	// Set the log level
	level, err := parseLogLevel(config.Level)
	if err != nil {
		return nil, fmt.Errorf("invalid log level %q: %w", config.Level, err)
	}
	logger.SetLevel(level)

	// Set the format
	switch config.Format {
	case "json":
		logger.SetFormatter(&jsonFormatter{logrus.JSONFormatter{
			TimestampFormat: time.RFC3339Nano,
			FieldMap: logrus.FieldMap{
				logrus.FieldKeyTime:  "timestamp",
				logrus.FieldKeyLevel: "level",
				logrus.FieldKeyMsg:   "message",
			},
		}})
	case "text":
		logger.SetFormatter(&logrus.TextFormatter{
			TimestampFormat: TimestampLayout,
			FullTimestamp:   true,
		})
	case "colored":
		logger.SetFormatter(&ColoredConsoleFormatter{
			TimestampFormat: TimestampLayout,
			DisableColors:   !config.UseColoredOutput,
		})
	default:
		return nil, fmt.Errorf("unsupported format: %s", config.Format)
	}

	// Set the output
	output, err := parseOutput(config.Output)
	if err != nil {
		return nil, fmt.Errorf("failed to configure output: %w", err)
	}
	logger.SetOutput(output)

	return &Logger{
		logger:    logger,
		component: config.Component,
	}, nil
}

// parseLogLevel converts a string to logrus.Level.
func parseLogLevel(level LogLevel) (logrus.Level, error) {
	switch level {
	case LevelDebug:
		return logrus.DebugLevel, nil
	case LevelInfo:
		return logrus.InfoLevel, nil
	case LevelWarn:
		return logrus.WarnLevel, nil
	case LevelError:
		return logrus.ErrorLevel, nil
	default:
		return logrus.InfoLevel, fmt.Errorf("unknown log level: %s", level)
	}
}

// parseOutput sets up the log output.
func parseOutput(output string) (io.Writer, error) {
	switch output {
	case "stdout":
		return os.Stdout, nil
	case "stderr":
		return os.Stderr, nil
	case "none", "discard", "/dev/null", "NUL":
		// Portable silent sentinel. builder.go documents "/dev/null" as the
		// desktop/embedded default meaning "silent", but the default branch
		// below opens its argument as a real file path — which fails on
		// Windows, where the null device is "NUL", not "/dev/null". Routing the
		// sentinels to io.Discard makes silence cross-platform (and avoids a
		// device handle). Without this, an embedded release build crashes at
		// logger init on Windows (os.OpenFile("/dev/null") → error → fatal).
		// "NUL" is accepted so os.DevNull round-trips on Windows callers.
		return io.Discard, nil
	default:
		// Assume it is a file path
		file, err := os.OpenFile(output, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0666)
		if err != nil {
			return nil, fmt.Errorf("failed to open log file %q: %w", output, err)
		}
		return file, nil
	}
}

// WithContext creates a logger with the context.
func (l *Logger) WithContext(ctx context.Context) *logrus.Entry {
	entry := l.logger.WithField("component", l.component)

	// Add the trace ID if the context has one
	if traceID := ctx.Value(TraceIDKey); traceID != nil {
		entry = entry.WithField("trace_id", traceID)
	}

	// Add the service name if the context has one
	if service := ctx.Value(ServiceKey); service != nil {
		entry = entry.WithField("service", service)
	}

	// Add the method name if the context has one
	if method := ctx.Value(MethodKey); method != nil {
		entry = entry.WithField("method", method)
	}

	return entry
}

// WithFields creates a logger with extra fields.
func (l *Logger) WithFields(fields logrus.Fields) *logrus.Entry {
	fields["component"] = l.component
	return l.logger.WithFields(fields)
}

// WithField creates a logger with one extra field.
func (l *Logger) WithField(key string, value interface{}) *logrus.Entry {
	return l.logger.WithField("component", l.component).WithField(key, value)
}

// Debug logs a DEBUG-level message.
func (l *Logger) Debug(msg string) {
	l.TypedWithFields(LogTypeSystem, map[string]any{"component": l.component}).Debug(msg)
}

// Debugf logs a formatted DEBUG-level message.
func (l *Logger) Debugf(format string, args ...interface{}) {
	l.TypedWithFields(LogTypeSystem, map[string]any{"component": l.component}).Debugf(format, args...)
}

// Info logs an INFO-level message.
func (l *Logger) Info(msg string) {
	l.TypedWithFields(LogTypeSystem, map[string]any{"component": l.component}).Info(msg)
}

// Infof logs a formatted INFO-level message.
func (l *Logger) Infof(format string, args ...interface{}) {
	l.TypedWithFields(LogTypeSystem, map[string]any{"component": l.component}).Infof(format, args...)
}

// Warn logs a WARN-level message.
func (l *Logger) Warn(msg string) {
	l.TypedWithFields(LogTypeSystem, map[string]any{"component": l.component}).Warn(msg)
}

// Warnf logs a formatted WARN-level message.
func (l *Logger) Warnf(format string, args ...interface{}) {
	l.TypedWithFields(LogTypeSystem, map[string]any{"component": l.component}).Warnf(format, args...)
}

// Error logs an ERROR-level message.
func (l *Logger) Error(msg string) {
	l.TypedWithFields(LogTypeSystem, map[string]any{"component": l.component}).Error(msg)
}

// Errorf logs a formatted ERROR-level message.
func (l *Logger) Errorf(format string, args ...interface{}) {
	l.TypedWithFields(LogTypeSystem, map[string]any{"component": l.component}).Errorf(format, args...)
}

// SetLevel changes the log level.
func (l *Logger) SetLevel(level LogLevel) error {
	logrusLevel, err := parseLogLevel(level)
	if err != nil {
		return err
	}
	l.logger.SetLevel(logrusLevel)
	return nil
}

// GetLevel returns the current log level.
func (l *Logger) GetLevel() LogLevel {
	switch l.logger.GetLevel() {
	case logrus.DebugLevel:
		return LevelDebug
	case logrus.InfoLevel:
		return LevelInfo
	case logrus.WarnLevel:
		return LevelWarn
	case logrus.ErrorLevel:
		return LevelError
	default:
		return LevelInfo
	}
}

// LogGRPCRequest logs a received unary request at DEBUG: a line per call is
// traffic, not an event (internal polls alone make thousands a day). Below
// DEBUG it returns before building the entry: logrus would drop it unwritten,
// but only after the context and field copies, allocated on every call. The
// request's type and size go in, never its body: bodies carry licence keys,
// Secret manifests and file contents.
func (l *Logger) LogGRPCRequest(ctx context.Context, method string, request interface{}) {
	if !l.logger.IsLevelEnabled(logrus.DebugLevel) {
		return
	}
	l.TypedWithContext(ctx, LogTypeGRPC).WithFields(logrus.Fields{
		"grpc.method":  method,
		"grpc.type":    "request",
		"request_type": fmt.Sprintf("%T", request),
		"request_size": messageSize(request),
	}).Debug("gRPC request received")
}

// LogGRPCResponse logs a successful unary response at DEBUG, for the same
// reason as LogGRPCRequest; below DEBUG the response is never measured.
// Failures go through LogGRPCError, at every level.
func (l *Logger) LogGRPCResponse(ctx context.Context, method string, response interface{}, duration time.Duration) {
	if !l.logger.IsLevelEnabled(logrus.DebugLevel) {
		return
	}
	l.TypedWithContext(ctx, LogTypeGRPC).WithFields(logrus.Fields{
		"grpc.method":   method,
		"grpc.type":     "response",
		"grpc.duration": duration.String(),
		"response_size": messageSize(response),
	}).Debug("gRPC response sent")
}

// messageSize is a request's or response's size in bytes: its wire size for a
// protobuf message (no rendering), the length of its printed form for anything
// else.
func messageSize(message interface{}) int {
	if protoMessage, ok := message.(proto.Message); ok {
		return proto.Size(protoMessage)
	}
	return len(fmt.Sprintf("%v", message))
}

// LogGRPCError logs a gRPC error.
func (l *Logger) LogGRPCError(ctx context.Context, method string, err error, duration time.Duration) {
	grpcStatus := status.Convert(err)

	l.TypedWithContext(ctx, LogTypeGRPC).WithFields(logrus.Fields{
		"grpc.method":   method,
		"grpc.type":     "error",
		"grpc.code":     grpcStatus.Code().String(),
		"grpc.duration": duration.String(),
		"error":         err.Error(),
	}).Error("gRPC request failed")
}

// LogGRPCStreamEnd logs the end of a gRPC stream with correct classification.
func (l *Logger) LogGRPCStreamEnd(ctx context.Context, method string, err error, duration time.Duration) {
	// Check for context errors first (status.Convert may return codes.Unknown for these)
	var isCanceled, isTimeout bool
	if err != nil {
		isCanceled = errors.Is(err, context.Canceled)
		isTimeout = errors.Is(err, context.DeadlineExceeded)
	}

	grpcStatus := status.Convert(err)
	code := grpcStatus.Code()

	fields := logrus.Fields{
		"grpc.method":   method,
		"grpc.type":     "stream_end",
		"grpc.duration": duration.String(),
	}

	// Determine actual code (context errors take precedence)
	if isCanceled {
		fields["grpc.code"] = "Canceled"
	} else if isTimeout {
		fields["grpc.code"] = "DeadlineExceeded"
	} else {
		fields["grpc.code"] = code.String()
	}

	// Add error message if present
	if err != nil {
		fields["error"] = err.Error()
	}

	// Add status details if available
	if grpcStatus.Message() != "" {
		fields["grpc.message"] = grpcStatus.Message()
	}

	entry := l.TypedWithContext(ctx, LogTypeGRPC).WithFields(fields)

	switch {
	case isCanceled || code == codes.Canceled:
		entry.Info("gRPC stream cancelled by client")
	case isTimeout || code == codes.DeadlineExceeded:
		entry.Warn("gRPC stream timeout")
	case code == codes.OK:
		entry.Info("gRPC stream completed successfully")
	default:
		entry.Error("gRPC stream failed")
	}
}

// LogKubernetesAPI logs a Kubernetes API call.
func (l *Logger) LogKubernetesAPI(ctx context.Context, operation, resource, namespace, name string, duration time.Duration, err error) {
	entry := l.TypedWithContext(ctx, LogTypeKubernetes).WithFields(logrus.Fields{
		"k8s.operation": operation,
		"k8s.resource":  resource,
		"k8s.namespace": namespace,
		"k8s.name":      name,
		"k8s.duration":  duration.String(),
	})

	if err != nil {
		entry.WithError(err).Error("Kubernetes API request failed")
	} else {
		entry.Info("Kubernetes API request successful")
	}
}

// GetRawLogger returns the underlying logrus logger for special cases.
func (l *Logger) GetRawLogger() *logrus.Logger {
	return l.logger
}

// Close closes the logger and releases its resources.
func (l *Logger) Close() error {
	// A file output can be closed
	// BUT stdout/stderr are NOT closed - they are global and used by other components
	if closer, ok := l.logger.Out.(io.Closer); ok {
		// Check that it is not stdout/stderr
		if l.logger.Out != os.Stdout && l.logger.Out != os.Stderr {
			return closer.Close()
		}
	}
	return nil
}

// =============================================================================
// TYPED LOGGING METHODS
// =============================================================================

// TypedDebug logs a DEBUG-level message with a required type.
func (l *Logger) TypedDebug(logType string, msg string) {
	l.logger.WithFields(logrus.Fields{
		"component": l.component,
		"log_type":  logType,
	}).Debug(msg)
}

// TypedDebugf logs a formatted DEBUG-level message with a required type.
func (l *Logger) TypedDebugf(logType string, format string, args ...interface{}) {
	l.logger.WithFields(logrus.Fields{
		"component": l.component,
		"log_type":  logType,
	}).Debugf(format, args...)
}

// TypedInfo logs an INFO-level message with a required type.
func (l *Logger) TypedInfo(logType string, msg string) {
	l.logger.WithFields(logrus.Fields{
		"component": l.component,
		"log_type":  logType,
	}).Info(msg)
}

// TypedInfof logs a formatted INFO-level message with a required type.
func (l *Logger) TypedInfof(logType string, format string, args ...interface{}) {
	l.logger.WithFields(logrus.Fields{
		"component": l.component,
		"log_type":  logType,
	}).Infof(format, args...)
}

// TypedWarn logs a WARN-level message with a required type.
func (l *Logger) TypedWarn(logType string, msg string) {
	l.logger.WithFields(logrus.Fields{
		"component": l.component,
		"log_type":  logType,
	}).Warn(msg)
}

// TypedWarnf logs a formatted WARN-level message with a required type.
func (l *Logger) TypedWarnf(logType string, format string, args ...interface{}) {
	l.logger.WithFields(logrus.Fields{
		"component": l.component,
		"log_type":  logType,
	}).Warnf(format, args...)
}

// TypedError logs an ERROR-level message with a required type.
func (l *Logger) TypedError(logType string, msg string) {
	l.logger.WithFields(logrus.Fields{
		"component": l.component,
		"log_type":  logType,
	}).Error(msg)
}

// TypedErrorf logs a formatted ERROR-level message with a required type.
func (l *Logger) TypedErrorf(logType string, format string, args ...interface{}) {
	l.logger.WithFields(logrus.Fields{
		"component": l.component,
		"log_type":  logType,
	}).Errorf(format, args...)
}

// =============================================================================
// TYPED CONTEXT METHODS
// =============================================================================

// TypedWithContext creates a typed logger with the context.
func (l *Logger) TypedWithContext(ctx context.Context, logType string) *logrus.Entry {
	entry := l.WithContext(ctx)
	return entry.WithField("log_type", logType)
}

// TypedWithFields creates a typed logger with extra fields.
func (l *Logger) TypedWithFields(logType string, fields logrus.Fields) *logrus.Entry {
	fields["component"] = l.component
	fields["log_type"] = logType
	return l.logger.WithFields(fields)
}
