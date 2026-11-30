// utf8splitter_test.go - Unit tests for UTF8Splitter
//
// Tests boundary splitting scenarios: single-byte ASCII, multi-byte UTF-8
// split across reads, emoji (4-byte), empty input, and flush behaviour.

package backend

import (
	"testing"
)

// TestUTF8Splitter_SplitThreeByteCharAcrossReads verifies that a 3-byte
// UTF-8 character (e.g. '€', U+20AC = 0xE2 0x82 0xAC) split across two
// Write() calls is emitted whole on the second call.
func TestUTF8Splitter_SplitThreeByteCharAcrossReads(t *testing.T) {
	s := &UTF8Splitter{}

	// First read: lead byte 0xE2 + one continuation 0x82
	// Splitter should hold both bytes (incomplete sequence)
	first := s.Write([]byte{0xE2, 0x82})
	if len(first) != 0 {
		t.Errorf("expected 0 bytes from first Write, got %d: %v", len(first), first)
	}

	// Second read: final continuation 0xAC followed by ASCII 'x'
	// Splitter should emit all 4 bytes (3-byte char + ASCII)
	second := s.Write([]byte{0xAC, 0x78})
	want := []byte{0xE2, 0x82, 0xAC, 0x78}
	if len(second) != len(want) {
		t.Fatalf("expected %d bytes from second Write, got %d: %v", len(want), len(second), second)
	}
	for i, b := range want {
		if second[i] != b {
			t.Errorf("byte[%d]: want 0x%02X, got 0x%02X", i, b, second[i])
		}
	}
}

// TestUTF8Splitter_ASCIIBuffer verifies that a pure ASCII buffer is passed
// through unchanged with no bytes held.
func TestUTF8Splitter_ASCIIBuffer(t *testing.T) {
	s := &UTF8Splitter{}

	input := []byte("hello world\n")
	result := s.Write(input)

	if len(result) != len(input) {
		t.Errorf("expected %d bytes, got %d", len(input), len(result))
	}
	for i, b := range input {
		if result[i] != b {
			t.Errorf("byte[%d]: want 0x%02X, got 0x%02X", i, b, result[i])
		}
	}

	// Nothing should be held in the buffer
	flushed := s.Flush()
	if len(flushed) != 0 {
		t.Errorf("expected no bytes in splitter after ASCII write, got %d", len(flushed))
	}
}

// TestUTF8Splitter_EmptyInput verifies Write with empty slice returns empty
// slice and leaves no state.
func TestUTF8Splitter_EmptyInput(t *testing.T) {
	s := &UTF8Splitter{}

	result := s.Write([]byte{})
	if len(result) != 0 {
		t.Errorf("expected 0 bytes for empty input, got %d", len(result))
	}

	flushed := s.Flush()
	if len(flushed) != 0 {
		t.Errorf("expected no bytes after empty Write, got %d", len(flushed))
	}
}

// TestUTF8Splitter_FlushReturnsHeldBytes verifies that Flush() returns bytes
// held from an incomplete sequence and resets internal state.
func TestUTF8Splitter_FlushReturnsHeldBytes(t *testing.T) {
	s := &UTF8Splitter{}

	// Write only the lead byte of a 2-byte sequence (é = 0xC3 0xA9)
	result := s.Write([]byte{0xC3})
	if len(result) != 0 {
		t.Errorf("expected 0 bytes from incomplete sequence, got %d", len(result))
	}

	// Flush should return the held lead byte
	flushed := s.Flush()
	if len(flushed) != 1 || flushed[0] != 0xC3 {
		t.Errorf("expected [0xC3] from Flush, got %v", flushed)
	}

	// Second Flush should return nothing (state reset)
	flushed2 := s.Flush()
	if len(flushed2) != 0 {
		t.Errorf("expected empty second Flush, got %v", flushed2)
	}
}

// TestUTF8Splitter_FourByteEmojiSplitAcrossBoundary verifies a 4-byte emoji
// (U+1F600 = 0xF0 0x9F 0x98 0x80) split 1+3 across two reads.
func TestUTF8Splitter_FourByteEmojiSplitAcrossBoundary(t *testing.T) {
	s := &UTF8Splitter{}

	// First read: just the lead byte 0xF0
	first := s.Write([]byte{0xF0})
	if len(first) != 0 {
		t.Errorf("expected 0 bytes from emoji lead byte, got %d: %v", len(first), first)
	}

	// Second read: remaining 3 continuation bytes + trailing ASCII '!'
	second := s.Write([]byte{0x9F, 0x98, 0x80, 0x21})
	want := []byte{0xF0, 0x9F, 0x98, 0x80, 0x21}
	if len(second) != len(want) {
		t.Fatalf("expected %d bytes after emoji completion, got %d: %v", len(want), len(second), second)
	}
	for i, b := range want {
		if second[i] != b {
			t.Errorf("byte[%d]: want 0x%02X, got 0x%02X", i, b, second[i])
		}
	}

	// Nothing held after complete sequence
	flushed := s.Flush()
	if len(flushed) != 0 {
		t.Errorf("expected no bytes held after complete emoji, got %d", len(flushed))
	}
}
