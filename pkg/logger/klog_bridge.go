// Package logger — klog-to-logrus bridge for client-go integration.
//
// client-go uses klog internally for logging. Without a bridge, klog writes
// errors directly to stderr without any Scout context (cluster_id, URL).
// This bridge redirects klog output through Scout's structured logger only:
// a second raw copy on stderr would reach a log collector as a duplicate
// without a level.
//
// Usage:
//
//	log, _ := logger.New(cfg)
//	logger.InitKlogBridge(log)
//	// All klog output now routes through Scout logger
package logger

import (
	"fmt"
	"strings"
	"sync"

	"github.com/go-logr/logr"
	"k8s.io/klog/v2"
)

// klogBridgeOnce guards the one-shot install of the klog → Scout bridge.
// klog.SetLogger writes to package-level globals that concurrent klog.V()
// reads. Re-installing the bridge from a second app lifecycle (for
// example the integration test suite creating successive in-process
// Scout instances) races against goroutines from the previous instance
// still draining klog output. sync.Once makes the install idempotent
// so at most one write to klog globals ever happens per process; every
// subsequent InitKlogBridge call is a no-op.
var klogBridgeOnce sync.Once

// InitKlogBridge redirects all klog output through the Scout logger on
// FIRST call. Subsequent calls in the same process are no-ops — the
// bridge already routes klog output somewhere; re-pointing it per
// app lifecycle is unsafe (see klogBridgeOnce).
// klog Info messages route at Debug level (klog is verbose).
// klog Error messages route at Error level.
func InitKlogBridge(logger *Logger) {
	klogBridgeOnce.Do(func() {
		sink := &klogBridgeSink{logger: logger}
		klog.SetLogger(logr.New(sink))
	})
}

// klogBridgeSink implements logr.LogSink to bridge klog → Scout logger.
type klogBridgeSink struct {
	logger *Logger
	names  []string
}

// Init receives runtime info from the logr library. No-op for this bridge.
func (s *klogBridgeSink) Init(_ logr.RuntimeInfo) {}

// Enabled returns true for all levels — filtering is handled by Scout logger.
func (s *klogBridgeSink) Enabled(_ int) bool {
	return true
}

// Info routes klog info messages to Scout logger at Debug level.
// klog is verbose, so Info→Debug avoids flooding production logs.
func (s *klogBridgeSink) Info(_ int, msg string, keysAndValues ...any) {
	fields := kvToFields(keysAndValues)
	entry := s.logger.TypedWithFields(LogTypeKubernetes, fields)
	entry.Debug(formatKlogMessage(s.names, msg))
}

// Error routes klog error messages to Scout logger at Error level.
func (s *klogBridgeSink) Error(err error, msg string, keysAndValues ...any) {
	fields := kvToFields(keysAndValues)
	if err != nil {
		fields["error"] = err.Error()
	}

	entry := s.logger.TypedWithFields(LogTypeKubernetes, fields)
	entry.Error(formatKlogMessage(s.names, msg))
}

// WithValues returns a new LogSink with additional key/value pairs.
// klog uses this for structured context propagation.
func (s *klogBridgeSink) WithValues(_ ...any) logr.LogSink {
	// Return self — Scout logger handles fields per-call via TypedWithFields.
	return s
}

// WithName returns a new LogSink with the specified name appended.
// klog uses this for hierarchical logger naming (e.g., "client-go/transport").
func (s *klogBridgeSink) WithName(name string) logr.LogSink {
	newNames := make([]string, len(s.names), len(s.names)+1)
	copy(newNames, s.names)
	newNames = append(newNames, name)
	return &klogBridgeSink{
		logger: s.logger,
		names:  newNames,
	}
}

// kvToFields converts logr key/value pairs to logrus.Fields.
func kvToFields(keysAndValues []any) map[string]any {
	fields := make(map[string]any, len(keysAndValues)/2)
	for i := 0; i+1 < len(keysAndValues); i += 2 {
		key, ok := keysAndValues[i].(string)
		if !ok {
			key = fmt.Sprintf("%v", keysAndValues[i])
		}
		fields[key] = keysAndValues[i+1]
	}
	return fields
}

// formatKlogMessage prepends logger name hierarchy to the message.
func formatKlogMessage(names []string, msg string) string {
	if len(names) == 0 {
		return msg
	}
	return strings.Join(names, "/") + ": " + msg
}
