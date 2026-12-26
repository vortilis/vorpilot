// Package logs - log_lines.go
//
// Lines of one container's log and the place where reading stopped.
//
//   - lineReader: splits the body into lines. It starts small, and a line
//     longer than maxLineSize is cut with a mark; reading goes on after it.
//   - parseLogLine: separates the time the kubelet puts before each line
//   - logPosition: the last lines handed on. A reopened log starts a little
//     before them (sinceTime has a precision of one second), and the position
//     tells the lines already handed on from the new ones.
package logs

import (
	"bufio"
	"errors"
	"hash/maphash"
	"io"
	"strings"
	"time"
)

const (
	readBufferSize = 64 * 1024
	// maxLineSize bounds one line in memory and in one message to the client.
	maxLineSize = 1024 * 1024
	lineCutMark = " ··· the line is longer than 1 MB, the rest is cut ···"

	// positionLines is how many lines a logPosition remembers. A runtime stamps
	// stdout and stderr separately, so neighbouring lines can be out of order by
	// microseconds; the time of the last line alone would repeat or lose them.
	positionLines = 128
	// positionOverlap is how far before the last line a reopened log starts, for
	// the same reason: such a line may lie just before the second's edge.
	positionOverlap = time.Second
)

type lineReader struct {
	source *bufio.Reader
}

func newLineReader(source io.Reader) *lineReader {
	return &lineReader{source: bufio.NewReaderSize(source, readBufferSize)}
}

// next returns the next line without its line break. With an error it returns
// what was read of an unfinished line: the caller knows whether the log ended
// there or the connection broke inside a line.
func (r *lineReader) next() (string, error) {
	var long []byte
	cut := false
	for {
		part, err := r.source.ReadSlice('\n')
		if err == nil && long == nil {
			return lineText(part, false), nil
		}
		room := maxLineSize - len(long)
		if len(part) > room {
			cut = cut || len(strings.TrimRight(string(part[room:]), "\r\n")) > 0
			part = part[:room]
		}
		long = append(long, part...)
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		return lineText(long, cut), err
	}
}

// lineText drops the line break. Bytes that are not UTF-8 are replaced: a
// protobuf string cannot carry them, and one such line would end the stream.
func lineText(line []byte, cut bool) string {
	text := string(line)
	if !cut {
		text = strings.TrimSuffix(strings.TrimSuffix(text, "\n"), "\r")
	}
	text = strings.ToValidUTF8(text, "\uFFFD")
	if cut {
		text += lineCutMark
	}
	return text
}

// parseLogLine splits "2024-01-15T10:30:45.123456789Z message text" into the
// time and the message. ok is false for a line without a time: the kubelet's
// own message, or the rest of a long line whose beginning was filtered out.
func parseLogLine(line string) (at time.Time, message string, ok bool) {
	stamp, message, found := strings.Cut(line, " ")
	if !found {
		return time.Time{}, line, false
	}
	at, err := time.Parse(time.RFC3339Nano, stamp)
	if err != nil {
		return time.Time{}, line, false
	}
	return at, message, true
}

type positionLine struct {
	at   int64 // UnixNano
	hash uint64
}

var positionSeed = maphash.MakeSeed()

// logPosition is where a container's log was read to. Not safe for concurrent
// use: it belongs to the goroutine that reads the container.
type logPosition struct {
	last   time.Time // the newest time handed on
	atLast int       // how many lines of that time were handed on
	lines  []positionLine
	next   int // the oldest of lines once it is full

	// While a reopened log catches up with the position: the remembered lines it
	// has to repeat, in their order (expected, with its Knuth-Morris-Pratt
	// failure table), and how many of them have come in a row.
	catchingUp bool
	met        bool // a line handed on earlier came again
	expected   []positionLine
	fallback   []int
	inRow      int
	found      bool // all of expected came
	sameTime   int  // lines with the time of last that came
}

// known reports whether any line with a time was handed on.
func (p *logPosition) known() bool { return !p.last.IsZero() }

// since is the time a reopened log has to start at.
func (p *logPosition) since() time.Time { return p.last.Add(-positionOverlap) }

func (p *logPosition) advance(at time.Time, message string) {
	switch {
	case at.After(p.last):
		p.last, p.atLast = at, 1
	case at.Equal(p.last):
		p.atLast++
	}
	line := positionLine{at: at.UnixNano(), hash: maphash.String(positionSeed, message)}
	if len(p.lines) < positionLines {
		p.lines = append(p.lines, line)
		return
	}
	p.lines[p.next] = line
	p.next = (p.next + 1) % positionLines
}

// reopen prepares for a log that starts again at since().
func (p *logPosition) reopen() {
	p.catchingUp, p.met, p.found = p.known(), false, false
	p.inRow, p.sameTime = 0, 0
	p.expected = nil
	from := p.since().Truncate(time.Second).UnixNano()
	for i := range p.lines {
		if line := p.lines[(p.next+i)%len(p.lines)]; line.at >= from {
			p.expected = append(p.expected, line)
		}
	}
	p.fallback = make([]int, len(p.expected))
	for i, k := 1, 0; i < len(p.expected); i++ {
		for k > 0 && p.expected[i] != p.expected[k] {
			k = p.fallback[k-1]
		}
		if p.expected[i] == p.expected[k] {
			k++
		}
		p.fallback[i] = k
	}
}

// isRepeated reports whether a line of the reopened log was handed on before.
//
// The lines handed on are the beginning of the reopened log, and the remembered
// ones are its last part, so a line is new once all of those have come in their
// order. A single line proves nothing: a runtime can give a whole burst one
// time, and a blank line of the burst is like any other. For the same reason as
// many lines with the time of the last one must have come as were handed on. A
// newer line is new in any case: the log may have been rotated.
func (p *logPosition) isRepeated(at time.Time, message string) bool {
	if !p.catchingUp {
		return false
	}
	if at.After(p.last) || p.found && p.sameTime >= p.atLast {
		p.catchingUp = false
		p.expected, p.fallback = nil, nil
		return false
	}
	if at.Equal(p.last) {
		p.sameTime++
	}
	if len(p.expected) > 0 {
		p.match(positionLine{at: at.UnixNano(), hash: maphash.String(positionSeed, message)})
	}
	return true
}

// match takes the next line of the search for expected.
func (p *logPosition) match(line positionLine) {
	if p.inRow == len(p.expected) {
		p.inRow = p.fallback[p.inRow-1]
	}
	for p.inRow > 0 && p.expected[p.inRow] != line {
		p.inRow = p.fallback[p.inRow-1]
	}
	if p.expected[p.inRow] == line {
		p.inRow++
		p.met = true
	}
	p.found = p.found || p.inRow == len(p.expected)
}
