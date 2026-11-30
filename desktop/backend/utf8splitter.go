// utf8splitter.go - UTF-8 boundary splitter for PTY output
//
// Ensures PTY read chunks are split at valid UTF-8 character boundaries.
// Without this, multi-byte characters that span a read() boundary appear
// as replacement characters in xterm.js.
//
// Ported from Tabby: tabby-core/src/utfSplitter.ts

package backend

// UTF8Splitter holds incomplete UTF-8 tail bytes between reads.
// Zero value is ready to use.
//
// Note: Write() uses append() which allocates on each call. Under high
// throughput (32KB reads) this creates GC pressure. Acceptable for PTY
// volumes; optimize with pre-allocated ring buffer if profiling shows need.
type UTF8Splitter struct {
	buf []byte
}

// Write appends data and returns the largest prefix ending on a valid
// UTF-8 character boundary. Incomplete trailing bytes are held for next call.
func (s *UTF8Splitter) Write(data []byte) []byte {
	s.buf = append(s.buf, data...)

	keep := 0

	// Scan last 1-3 bytes for incomplete multi-byte lead bytes.
	// UTF-8 lead byte patterns:
	//   110xxxxx -> 2-byte seq (1 continuation expected)
	//   1110xxxx -> 3-byte seq (2 continuations expected)
	//   11110xxx -> 4-byte seq (3 continuations expected)
	type partial struct {
		pattern byte
		shift   uint
		maxOff  int
	}
	partials := []partial{
		{0b110, 5, 0},
		{0b1110, 4, 1},
		{0b11110, 3, 2},
	}

	for _, p := range partials {
		for offset := 0; offset <= p.maxOff; offset++ {
			idx := len(s.buf) - offset - 1
			if idx < 0 {
				break
			}
			if s.buf[idx]>>p.shift == p.pattern {
				candidate := offset + 1
				if candidate > keep {
					keep = candidate
				}
			}
		}
	}

	end := len(s.buf) - keep
	result := make([]byte, end)
	copy(result, s.buf[:end])
	s.buf = s.buf[end:]
	return result
}

// Flush returns any held bytes and resets state. Call on session close.
func (s *UTF8Splitter) Flush() []byte {
	result := s.buf
	s.buf = nil
	return result
}
