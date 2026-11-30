// json_formatter_test.go — the JSON format writes durations as "5m0s", leaves
// other fields alone and never changes the caller's entry.
package logger

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/sirupsen/logrus"
)

func formatJSON(t *testing.T, data logrus.Fields) map[string]interface{} {
	t.Helper()
	entry := &logrus.Entry{Logger: logrus.New(), Data: data, Time: time.Now(), Level: logrus.InfoLevel, Message: "m"}
	out, err := (&jsonFormatter{}).Format(entry)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]interface{}
	if err := json.Unmarshal(out, &decoded); err != nil {
		t.Fatalf("not JSON: %q: %v", out, err)
	}
	return decoded
}

func TestJSONFormatterWritesDurationsAsStrings(t *testing.T) {
	data := logrus.Fields{"ttl": 5 * time.Minute, "count": 3, "name": "scout"}
	decoded := formatJSON(t, data)

	if decoded["ttl"] != "5m0s" {
		t.Errorf("ttl: got %v, want \"5m0s\"", decoded["ttl"])
	}
	if decoded["count"] != float64(3) || decoded["name"] != "scout" {
		t.Errorf("other fields changed: %v", decoded)
	}
	if data["ttl"] != 5*time.Minute {
		t.Errorf("the caller's entry was changed: ttl is %v", data["ttl"])
	}
}

func TestJSONFormatterWithoutDurations(t *testing.T) {
	decoded := formatJSON(t, logrus.Fields{"cluster": "hub"})
	if decoded["cluster"] != "hub" || decoded["msg"] != "m" {
		t.Errorf("got %v", decoded)
	}
}

func TestNewJSONLoggerUsesTheDurationFormat(t *testing.T) {
	logger, err := New(&Config{Level: LevelInfo, Format: "json", Output: "stdout"})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := logger.GetRawLogger().Formatter.(*jsonFormatter); !ok {
		t.Errorf("format json uses %T, want *jsonFormatter", logger.GetRawLogger().Formatter)
	}
}
