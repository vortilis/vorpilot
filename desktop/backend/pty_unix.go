// pty_unix.go - Unix PTY implementation for macOS and Linux
//
// Uses github.com/creack/pty for pseudo-terminal management.
// unixPTY adapts the creack *os.File to the neutral ptyConn interface
// — the embedded *os.File supplies
// Read/Write/Close, and resize wraps the IDENTICAL creack pty.Setsize call.
// Build constraint excludes Windows.

//go:build !windows

package backend

import (
	"os"
	"os/exec"

	"github.com/creack/pty"
)

// unixPTY adapts a creack *os.File to ptyConn. The embedded *os.File already
// provides Read/Write/Close; only resize is added, wrapping the IDENTICAL creack
// call (Unix behaviour byte-for-byte unchanged).
type unixPTY struct {
	*os.File
}

func (p unixPTY) resize(rows, cols uint16) error {
	return pty.Setsize(p.File, &pty.Winsize{Rows: rows, Cols: cols})
}

// startPTY starts command in a new PTY with given size, returning a ptyConn.
func startPTY(cmd *exec.Cmd, rows, cols uint16) (ptyConn, error) {
	f, err := pty.StartWithSize(cmd, &pty.Winsize{Rows: rows, Cols: cols})
	if err != nil {
		return nil, err
	}
	return unixPTY{f}, nil
}
