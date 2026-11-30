package logger

import (
	"strings"
	"testing"
	"time"

	"github.com/sirupsen/logrus"
)

func TestColoredConsoleFormatter_Format(t *testing.T) {
	formatter := &ColoredConsoleFormatter{
		TimestampFormat: time.RFC3339,
		DisableColors:   false,
	}

	tests := []struct {
		name     string
		entry    *logrus.Entry
		contains []string
	}{
		{
			name: "Info level with type",
			entry: &logrus.Entry{
				Logger:  logrus.New(),
				Level:   logrus.InfoLevel,
				Time:    time.Date(2025, 9, 23, 10, 15, 30, 0, time.UTC),
				Message: "Test message",
				Data: logrus.Fields{
					"component": "scout",
					"log_type":  LogTypeGRPC,
				},
			},
			contains: []string{"[INFO]", "[GRPC]", "scout:", "Test message"},
		},
		{
			name: "Error level with type",
			entry: &logrus.Entry{
				Logger:  logrus.New(),
				Level:   logrus.ErrorLevel,
				Time:    time.Date(2025, 9, 23, 10, 15, 30, 0, time.UTC),
				Message: "Error occurred",
				Data: logrus.Fields{
					"component": "scout",
					"log_type":  LogTypeKubernetes,
				},
			},
			contains: []string{"[ERROR]", "[K8S]", "scout:", "Error occurred"},
		},
		{
			name: "Debug level without type",
			entry: &logrus.Entry{
				Logger:  logrus.New(),
				Level:   logrus.DebugLevel,
				Time:    time.Date(2025, 9, 23, 10, 15, 30, 0, time.UTC),
				Message: "Debug info",
				Data: logrus.Fields{
					"component": "scout",
				},
			},
			contains: []string{"[DEBUG]", "scout:", "Debug info"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			output, err := formatter.Format(tt.entry)
			if err != nil {
				t.Errorf("ColoredConsoleFormatter.Format() error = %v", err)
				return
			}

			outputStr := string(output)
			for _, expected := range tt.contains {
				if !strings.Contains(outputStr, expected) {
					t.Errorf("ColoredConsoleFormatter.Format() output should contain %q, got: %s", expected, outputStr)
				}
			}
		})
	}
}

func TestColoredConsoleFormatter_DisableColors(t *testing.T) {
	formatter := &ColoredConsoleFormatter{
		TimestampFormat: time.RFC3339,
		DisableColors:   true,
	}

	entry := &logrus.Entry{
		Logger:  logrus.New(),
		Level:   logrus.InfoLevel,
		Time:    time.Date(2025, 9, 23, 10, 15, 30, 0, time.UTC),
		Message: "Test message",
		Data: logrus.Fields{
			"component": "scout",
			"log_type":  LogTypeGRPC,
		},
	}

	output, err := formatter.Format(entry)
	if err != nil {
		t.Errorf("ColoredConsoleFormatter.Format() error = %v", err)
		return
	}

	outputStr := string(output)

	// Check that there are no ANSI escape codes
	if strings.Contains(outputStr, "\033[") {
		t.Errorf("ColoredConsoleFormatter.Format() should not contain ANSI escape codes when colors disabled, got: %s", outputStr)
	}

	// Check that it contains the expected elements
	expected := []string{"[INFO]", "[GRPC]", "scout:", "Test message"}
	for _, exp := range expected {
		if !strings.Contains(outputStr, exp) {
			t.Errorf("ColoredConsoleFormatter.Format() should contain %q, got: %s", exp, outputStr)
		}
	}
}

func TestColoredConsoleFormatter_GetTypeTag(t *testing.T) {
	formatter := &ColoredConsoleFormatter{DisableColors: true}

	tests := []struct {
		name     string
		fields   logrus.Fields
		expected string
	}{
		{
			name:     "GRPC type",
			fields:   logrus.Fields{"log_type": LogTypeGRPC},
			expected: "[GRPC]",
		},
		{
			name:     "K8S type",
			fields:   logrus.Fields{"log_type": LogTypeKubernetes},
			expected: "[K8S]",
		},
		{
			name:     "No type",
			fields:   logrus.Fields{},
			expected: "",
		},
		{
			name:     "Custom type",
			fields:   logrus.Fields{"log_type": "CUSTOM"},
			expected: "[CUSTOM]",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := formatter.getTypeTag(tt.fields)
			if result != tt.expected {
				t.Errorf("getTypeTag() = %v, want %v", result, tt.expected)
			}
		})
	}
}

// TestColoredConsoleFormatter_DefaultLayoutHasMilliseconds pins the DEFAULT
// timestamp layout. The two tests above pass TimestampFormat
// explicitly, so neither covers what an empty field falls back to — which is
// exactly the value production uses via logger.New (Format:"colored" installs
// TimestampLayout) and the value that made the desktop log unmeasurable while it
// was whole-second RFC3339.
//
// Two properties matter, and RFC3339Nano satisfies only the first:
//   - sub-second precision is present at all;
//   - the column is FIXED WIDTH, i.e. a whole-millisecond instant still prints
//     ".000" instead of trimming the fraction away.
func TestColoredConsoleFormatter_DefaultLayoutHasMilliseconds(t *testing.T) {
	tests := []struct {
		name string
		when time.Time
		frac string
	}{
		{"fractional millis", time.Date(2026, 8, 23, 12, 34, 56, 789000000, time.UTC), "12:34:56.789"},
		{"whole second keeps a fixed-width fraction", time.Date(2026, 8, 23, 12, 34, 56, 0, time.UTC), "12:34:56.000"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Empty TimestampFormat on purpose — this is the fallback under test.
			formatter := &ColoredConsoleFormatter{DisableColors: true}

			out, err := formatter.Format(&logrus.Entry{
				Time:    tt.when,
				Level:   logrus.InfoLevel,
				Message: "probe",
				Data:    logrus.Fields{},
			})
			if err != nil {
				t.Fatalf("Format() error = %v", err)
			}
			if !strings.Contains(string(out), tt.frac) {
				t.Errorf("default layout must print %q, got %q", tt.frac, string(out))
			}
		})
	}
}

// TestColoredConsoleFormatter_RendersUnlistedFields pins the fallback that stops
// getDetails from swallowing structured fields.
//
// getDetails is an allow-list of ~23 hard-coded keys, and for a long time every
// other key passed to TypedWithFields was silently dropped: the message rendered,
// the numbers did not. A desktop run is what exposed it — "Cluster
// validation batch started" printed with none of its bucket sizes, and the
// enriched hard-timeout line printed none of its counts.
//
// Three properties: an unlisted key appears, an explicitly-handled key is NOT
// duplicated by the fallback (cluster_id renders once, as cluster=), and the
// structural keys the tag/component extractors consume never leak into details.
func TestColoredConsoleFormatter_RendersUnlistedFields(t *testing.T) {
	formatter := &ColoredConsoleFormatter{DisableColors: true}

	out, err := formatter.Format(&logrus.Entry{
		Time:    time.Date(2026, 8, 23, 0, 0, 0, 0, time.UTC),
		Level:   logrus.WarnLevel,
		Message: "validateAllClusters hard-timeout fired",
		Data: logrus.Fields{
			"log_type":    LogTypeKubernetes,
			"component":   "scout",
			"cluster_id":  "gke-prod",
			"stuck_count": 7,
			"duration_ms": int64(30001),
			"workers":     100,
		},
	})
	if err != nil {
		t.Fatalf("Format() error = %v", err)
	}
	got := string(out)

	for _, want := range []string{"stuck_count=7", "duration_ms=30001", "workers=100"} {
		if !strings.Contains(got, want) {
			t.Errorf("unlisted field must be rendered: want %q in %q", want, got)
		}
	}
	if !strings.Contains(got, "cluster=gke-prod") {
		t.Errorf("explicitly handled cluster_id must keep its renamed form, got %q", got)
	}
	if strings.Contains(got, "cluster_id=") {
		t.Errorf("a handled key must not be rendered twice, got %q", got)
	}
	if strings.Contains(got, "log_type=") || strings.Contains(got, "component=") {
		t.Errorf("structural keys must stay out of the detail column, got %q", got)
	}
}
