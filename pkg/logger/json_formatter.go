// json_formatter.go — the JSON format of the Scout log: logrus's JSONFormatter,
// with time.Duration fields written the way people read them ("5m0s") instead
// of the integer nanoseconds encoding/json gives a Duration ("300000000000").
package logger

import (
	"time"

	"github.com/sirupsen/logrus"
)

// jsonFormatter renders an entry as one JSON object per line.
type jsonFormatter struct {
	logrus.JSONFormatter
}

// Format renders the entry, durations as strings. The entry's own fields stay
// untouched (a copy is made only when a duration is there to convert), so an
// entry reused by its caller is never changed under it.
func (f *jsonFormatter) Format(entry *logrus.Entry) ([]byte, error) {
	hasDuration := false
	for _, value := range entry.Data {
		if _, ok := value.(time.Duration); ok {
			hasDuration = true
			break
		}
	}
	if !hasDuration {
		return f.JSONFormatter.Format(entry)
	}
	data := make(logrus.Fields, len(entry.Data))
	for key, value := range entry.Data {
		if duration, ok := value.(time.Duration); ok {
			value = duration.String()
		}
		data[key] = value
	}
	converted := *entry
	converted.Data = data
	return f.JSONFormatter.Format(&converted)
}
