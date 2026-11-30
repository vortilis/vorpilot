// pty_windows.go - Windows ConPTY implementation for the local shell
//
// Drives a real Windows pseudoconsole (ConPTY) via github.com/charmbracelet/x/conpty.
// winPTY adapts *conpty.ConPty to the ptyConn interface: Read/Write/Close come from
// ConPty's io.ReadWriteCloser; resize maps to ConPty.Resize. The adapter OWNS the
// process handle returned by conpty.Spawn and kills it in Close — on Windows the
// shell is started by conpty.Spawn (exec.Cmd is never Start()ed), so
// ShellSession.Cmd.Process is nil and the shared Close cannot kill it.
// UTF-8 is established via codepage 65001 on the console before Spawn — inherited by
// the ConPTY child — not TERM/LANG (those are gated out for Windows in
// CreateShell). A child-console codepage hook, if the conpty API exposed one, would
// be the preferred primary leg; conpty v0.2.0 exposes no such hook, so the
// parent-console codepage pair (set pre-Spawn) is the mechanism.

//go:build windows

package backend

import (
	"os/exec"
	"syscall"

	"github.com/charmbracelet/x/conpty"
	"golang.org/x/sys/windows"
)

// windowsCodepageUTF8 is the Windows code page id for UTF-8. Set on the console
// before Spawn so the ConPTY child inherits it and non-ASCII I/O round-trips
// Named, not a scattered literal.
const windowsCodepageUTF8 = 65001

// winPTY adapts a ConPty pseudoconsole + its spawned process handle to ptyConn.
type winPTY struct {
	cpty *conpty.ConPty
	proc windows.Handle
}

func (p *winPTY) Read(b []byte) (int, error)  { return p.cpty.Read(b) }
func (p *winPTY) Write(b []byte) (int, error) { return p.cpty.Write(b) }

func (p *winPTY) resize(rows, cols uint16) error {
	return p.cpty.Resize(int(cols), int(rows))
}

// Close kills the spawned process (Cmd.Process is nil on Windows) and then
// releases the pseudoconsole. Both handles are owned here.
func (p *winPTY) Close() error {
	if p.proc != 0 {
		_ = windows.TerminateProcess(p.proc, 0)
		_ = windows.CloseHandle(p.proc)
		p.proc = 0
	}
	return p.cpty.Close()
}

// startPTY builds a ConPTY, spawns the shell in it, and returns a ptyConn.
func startPTY(cmd *exec.Cmd, rows, cols uint16) (ptyConn, error) {
	cpty, err := conpty.New(int(cols), int(rows), 0)
	if err != nil {
		return nil, err
	}

	// Establish UTF-8: set codepage 65001 on the parent/GUI console BEFORE Spawn so
	// the ConPTY child inherits it. conpty v0.2.0 exposes no child-console codepage
	// hook (validated against the pinned source), so this parent-console pair is the
	// mechanism. Efficacy is real-Windows-only — the non-ASCII I/O check on real Windows is
	// the arbiter; a green cross-compile is not enough.
	_ = windows.SetConsoleOutputCP(windowsCodepageUTF8)
	_ = windows.SetConsoleCP(windowsCodepageUTF8)

	_, procHandle, err := cpty.Spawn(cmd.Path, cmd.Args, &syscall.ProcAttr{
		Dir: cmd.Dir,
		Env: cmd.Env,
	})
	if err != nil {
		_ = cpty.Close()
		return nil, err
	}

	return &winPTY{cpty: cpty, proc: windows.Handle(procHandle)}, nil
}
