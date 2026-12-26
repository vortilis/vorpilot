package logs

import (
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestLineReader(t *testing.T) {
	long := strings.Repeat("y", readBufferSize*3)
	reader := newLineReader(strings.NewReader("one\n\ntwo\r\n" + long + "\nbad \xff byte\nno break"))
	for _, want := range []string{"one", "", "two", long, "bad \uFFFD byte"} {
		got, err := reader.next()
		if err != nil || got != want {
			t.Fatalf("got a line of %d bytes (%v), want %d bytes", len(got), err, len(want))
		}
	}
	if got, err := reader.next(); got != "no break" || !errors.Is(err, io.EOF) {
		t.Errorf("got %q, %v; want the unfinished line with EOF", got, err)
	}
}

// A line of exactly the limit is whole; a cut one stays valid UTF-8, and the
// next line is read from its beginning.
func TestLineReaderCutsAtTheLimit(t *testing.T) {
	whole := strings.Repeat("a", maxLineSize)
	reader := newLineReader(strings.NewReader(whole + "\n" + "b" + strings.Repeat("\u00e9", maxLineSize) + "\nnext\n"))
	if got, err := reader.next(); err != nil || got != whole {
		t.Errorf("a line of the limit was changed: %d bytes, %v", len(got), err)
	}
	got, err := reader.next()
	if err != nil || !strings.HasSuffix(got, lineCutMark) || !utf8.ValidString(got) {
		t.Errorf("a longer line: %d bytes, valid %v, %v", len(got), utf8.ValidString(got), err)
	}
	if got, err := reader.next(); err != nil || got != "next" {
		t.Errorf("after a cut line got %q, %v", got, err)
	}
}

func TestParseLogLine(t *testing.T) {
	tests := []struct {
		line, message string
		at            time.Time
		ok            bool
	}{
		{"2026-12-25T10:00:01.000000002Z hello  world", "hello  world", at(1, 2), true},
		{"2026-12-25T10:00:01.000000002Z ", "", at(1, 2), true},
		{"2026-12-25T12:00:01.000000002+02:00 zone", "zone", at(1, 2), true},
		{"unable to retrieve container logs", "unable to retrieve container logs", time.Time{}, false},
		{"word", "word", time.Time{}, false},
	}
	for _, test := range tests {
		got, message, ok := parseLogLine(test.line)
		if !got.Equal(test.at) || message != test.message || ok != test.ok {
			t.Errorf("%q: got %s, %q, %v", test.line, got, message, ok)
		}
	}
}

// Random logs as runtimes with one time for a whole burst write them, blank
// lines included, read up to some line and opened again: no new line may be
// lost, and next to none repeated.
func TestLogPositionOnRandomBursts(t *testing.T) {
	type record struct {
		at   time.Time
		text string
	}
	const rounds = 1000
	for _, burst := range []int{1, 5, 40, 300} {
		random := rand.New(rand.NewPCG(1, uint64(burst)))
		repeating := 0
		for range rounds {
			var log []record
			when := at(5, 0)
			for len(log) < 400 {
				when = when.Add(time.Duration(1+random.IntN(50)) * time.Millisecond)
				for range 1 + random.IntN(2*burst) {
					text := ""
					if random.IntN(8) != 0 {
						text = fmt.Sprintf("line %d", random.Int())
					}
					log = append(log, record{when, text})
				}
			}
			handedOn := 1 + random.IntN(len(log))
			var position logPosition
			for _, line := range log[random.IntN(handedOn):handedOn] { // from somewhere: a tail
				position.advance(line.at, line.text)
			}
			position.reopen()
			from, again := position.since().Truncate(time.Second), false
			for i, line := range log {
				if line.at.Before(from) {
					continue
				}
				switch repeated := position.isRepeated(line.at, line.text); {
				case repeated && i >= handedOn:
					t.Fatalf("bursts of %d: line %d of %d is lost, %d were handed on", burst, i, len(log), handedOn)
				case !repeated && i < handedOn:
					again = true
				}
			}
			if again {
				repeating++
			}
		}
		if repeating > rounds/100 {
			t.Errorf("bursts of %d: %d of %d reopens repeat lines", burst, repeating, rounds)
		}
	}
}

func TestLogPosition(t *testing.T) {
	var position logPosition
	if position.known() {
		t.Error("an empty position is known")
	}
	position.reopen()
	if position.isRepeated(at(0, 0), "first") {
		t.Error("nothing was handed on, nothing can be repeated")
	}
	// More lines than it remembers.
	for i := range positionLines + 10 {
		position.advance(at(i, 0), "x")
	}
	position.reopen()
	repeated := 0
	for i := range positionLines + 10 {
		if position.isRepeated(at(i, 0), "x") {
			repeated++
		}
	}
	if repeated != positionLines+10 {
		t.Errorf("%d of %d lines were recognised", repeated, positionLines+10)
	}
	if position.isRepeated(at(positionLines+10, 0), "x") {
		t.Error("a new line was taken for a repeated one")
	}
	if position.isRepeated(at(3, 0), "x") {
		t.Error("after the first new line every line is new")
	}
}
