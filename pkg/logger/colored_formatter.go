package logger

import (
	"fmt"
	"sort"

	"github.com/sirupsen/logrus"
)

// TimestampLayout is the layout every human-readable formatter (colored, text)
// stamps log lines with. RFC3339 plus FIXED-WIDTH milliseconds.
//
// Whole-second RFC3339 was the previous layout, and it made the desktop log
// unusable for measurement: the Desktop builds the logger with Format:"colored", so a
// five-second startup interval could not be measured better than ±1s, and
// vorpilot.log could not be correlated with vorpilot-frontend.log, which does carry
// milliseconds.
//
// Deliberately NOT time.RFC3339Nano: that layout trims trailing zeros, so the
// timestamp column changes width line to line — harder to read by eye and
// noisier in diffs. Milliseconds are enough; the intervals of interest are
// seconds. The JSON formatter keeps RFC3339Nano — machines read that one.
const TimestampLayout = "2006-01-02T15:04:05.000Z07:00"

// ANSI color codes
const (
	ColorReset  = "\033[0m"
	ColorRed    = "\033[91m"
	ColorYellow = "\033[93m"
	ColorBlue   = "\033[94m"
	ColorGreen  = "\033[92m"
	ColorCyan   = "\033[96m"
	ColorPurple = "\033[95m"
	ColorGray   = "\033[90m"
	ColorWhite  = "\033[97m"
)

// ColoredConsoleFormatter formats logs with color tags for the console.
type ColoredConsoleFormatter struct {
	TimestampFormat string
	DisableColors   bool
}

// Format formats a log entry with color tags.
func (f *ColoredConsoleFormatter) Format(entry *logrus.Entry) ([]byte, error) {
	if f.TimestampFormat == "" {
		f.TimestampFormat = TimestampLayout
	}

	timestamp := entry.Time.Format(f.TimestampFormat)
	levelTag := f.getLevelTag(entry.Level)
	typeTag := f.getTypeTag(entry.Data)
	component := f.getComponent(entry.Data)
	details := f.getDetails(entry.Data)

	// Format: TIMESTAMP [LEVEL] [TYPE] COMPONENT: MESSAGE [DETAILS]
	var output string
	if typeTag != "" && component != "" {
		output = fmt.Sprintf("%s %s %s %s: %s%s\n",
			timestamp,
			levelTag,
			typeTag,
			component,
			entry.Message,
			details,
		)
	} else if component != "" {
		output = fmt.Sprintf("%s %s %s: %s%s\n",
			timestamp,
			levelTag,
			component,
			entry.Message,
			details,
		)
	} else {
		output = fmt.Sprintf("%s %s %s%s\n",
			timestamp,
			levelTag,
			entry.Message,
			details,
		)
	}

	return []byte(output), nil
}

// getLevelTag returns the colored tag for the log level.
func (f *ColoredConsoleFormatter) getLevelTag(level logrus.Level) string {
	if f.DisableColors {
		return f.getPlainLevelTag(level)
	}

	switch level {
	case logrus.DebugLevel:
		return ColorGray + "[DEBUG]" + ColorReset
	case logrus.InfoLevel:
		return ColorBlue + "[INFO]" + ColorReset
	case logrus.WarnLevel:
		return ColorYellow + "[WARN]" + ColorReset
	case logrus.ErrorLevel:
		return ColorRed + "[ERROR]" + ColorReset
	default:
		return ColorWhite + "[UNKNOWN]" + ColorReset
	}
}

// getPlainLevelTag returns the plain level tag without colors.
func (f *ColoredConsoleFormatter) getPlainLevelTag(level logrus.Level) string {
	switch level {
	case logrus.DebugLevel:
		return "[DEBUG]"
	case logrus.InfoLevel:
		return "[INFO]"
	case logrus.WarnLevel:
		return "[WARN]"
	case logrus.ErrorLevel:
		return "[ERROR]"
	default:
		return "[UNKNOWN]"
	}
}

// getTypeTag returns the colored tag for the log type.
func (f *ColoredConsoleFormatter) getTypeTag(fields logrus.Fields) string {
	logType, exists := fields["log_type"]
	if !exists {
		return ""
	}

	typeStr, ok := logType.(string)
	if !ok {
		return ""
	}

	if f.DisableColors {
		return "[" + typeStr + "]"
	}

	switch typeStr {
	case LogTypeGRPC:
		return ColorGreen + "[GRPC]" + ColorReset
	case LogTypeKubernetes:
		return ColorPurple + "[K8S]" + ColorReset
	case LogTypeHTTP:
		return ColorCyan + "[HTTP]" + ColorReset
	case LogTypeSystem:
		return ColorWhite + "[SYS]" + ColorReset
	case LogTypeMetrics:
		return ColorBlue + "[METRICS]" + ColorReset
	case LogTypeDebug:
		return ColorGray + "[DEBUG]" + ColorReset
	case LogTypeAuth:
		return ColorYellow + "[AUTH]" + ColorReset
	case LogTypeDatabase:
		return ColorPurple + "[DB]" + ColorReset
	default:
		return ColorWhite + "[" + typeStr + "]" + ColorReset
	}
}

// getComponent extracts the component from the log fields.
func (f *ColoredConsoleFormatter) getComponent(fields logrus.Fields) string {
	component, exists := fields["component"]
	if !exists {
		return ""
	}

	componentStr, ok := component.(string)
	if !ok {
		return ""
	}

	return componentStr
}

// getDetails extracts the important details from the log fields for output.
func (f *ColoredConsoleFormatter) getDetails(fields logrus.Fields) string {
	var details []string
	details = appendStringDetail(details, fields, "version", "version=%s", false)
	details = appendStringDetail(details, fields, "grpc.method", "method=%s", true)
	details = appendStringDetail(details, fields, "grpc.code", "code=%s", true)
	details = appendStringDetail(details, fields, "grpc.duration", "duration=%s", true)
	details = appendStringDetail(details, fields, "error", "error=%q", false)
	details = appendStringDetail(details, fields, "grpc.message", "message=%q", false)
	details = appendStringDetail(details, fields, "cluster_id", "cluster=%s", false)
	details = appendStringDetail(details, fields, "namespace", "namespace=%s", false)
	details = appendStringDetail(details, fields, "resource_type", "resource=%s", false)
	details = appendStringDetail(details, fields, "callbackID", "callbackID=%s", false)
	details = appendIntDetail(details, fields, "podMetricsCount", "podMetricsCount=%d")
	details = appendIntDetail(details, fields, "nodeMetricsCount", "nodeMetricsCount=%d")
	details = appendStringDetail(details, fields, "pod", "pod=%s", false)
	details = appendStringDetail(details, fields, "file", "file=%s", false)
	details = appendStringDetail(details, fields, "ctx_err", "ctx_err=%s", false)
	details = appendStringDetail(details, fields, "exec_err", "exec_err=%s", false)
	if pipeBytes, ok := fields["pipe_bytes"]; ok {
		details = append(details, fmt.Sprintf("pipe_bytes=%v", pipeBytes))
	}
	details = appendStringDetail(details, fields, "stderr", "stderr=%q", false)
	details = appendIntDetail(details, fields, "typedPods", "typedPods=%d")
	details = appendIntDetail(details, fields, "unstructuredPods", "unstructuredPods=%d")
	details = appendIntDetail(details, fields, "unknownPods", "unknownPods=%d")

	// Everything above is an ALLOW-LIST, and for a long time anything outside it
	// was silently dropped: a caller could pass TypedWithFields(...) and see the
	// message rendered with none of its numbers. That is how the validation-batch
	// lines shipped their bucket sizes, durations and worker counts into a void —
	// a desktop run printed "Cluster validation batch started" with nothing
	// after it.
	//
	// So: render whatever is left over, sorted for a stable column order. The
	// explicit cases above are kept because they RENAME and quote keys
	// (cluster_id → cluster, error → error=%q); this fallback only catches what
	// they do not claim.
	for _, k := range remainingKeys(fields) {
		details = append(details, fmt.Sprintf("%s=%v", k, fields[k]))
	}

	if len(details) == 0 {
		return ""
	}

	// Format with gray color for details
	if f.DisableColors {
		return " [" + joinDetails(details) + "]"
	}
	return " " + ColorGray + "[" + joinDetails(details) + "]" + ColorReset
}

func appendStringDetail(
	details []string,
	fields logrus.Fields,
	key, format string,
	allowEmpty bool,
) []string {
	value, ok := fields[key].(string)
	if !ok || value == "" && !allowEmpty {
		return details
	}
	return append(details, fmt.Sprintf(format, value))
}

func appendIntDetail(details []string, fields logrus.Fields, key, format string) []string {
	value, ok := fields[key].(int)
	if !ok {
		return details
	}
	return append(details, fmt.Sprintf(format, value))
}

// handledFields are the keys getDetails renders explicitly (usually renaming or
// quoting them) plus the two structural keys consumed by getTypeTag/getComponent.
// Anything NOT in here is rendered generically by the fallback loop — keep this
// set in step with the cases above, or a field will print twice.
var handledFields = map[string]struct{}{
	"log_type": {}, "component": {},
	"version":     {},
	"grpc.method": {}, "grpc.code": {}, "grpc.duration": {}, "grpc.message": {},
	"error": {}, "cluster_id": {}, "namespace": {}, "resource_type": {},
	"callbackID": {}, "podMetricsCount": {}, "nodeMetricsCount": {},
	"pod": {}, "file": {}, "ctx_err": {}, "exec_err": {}, "pipe_bytes": {}, "stderr": {},
	"typedPods": {}, "unstructuredPods": {}, "unknownPods": {},
}

// remainingKeys returns the field keys no explicit case claimed, sorted so the
// detail column is stable between lines (and between runs — map order is not).
func remainingKeys(fields logrus.Fields) []string {
	var keys []string
	for k := range fields {
		if _, handled := handledFields[k]; !handled {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	return keys
}

// joinDetails joins the details with a comma.
func joinDetails(details []string) string {
	if len(details) == 0 {
		return ""
	}
	result := details[0]
	for i := 1; i < len(details); i++ {
		result += ", " + details[i]
	}
	return result
}
