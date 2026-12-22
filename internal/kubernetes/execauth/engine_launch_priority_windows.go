//go:build windows

// engine_launch_priority_windows.go — Windows half of the lowered launch
// priority (engine_launch_priority.go): a creation flag, set before start, so
// the process never runs a moment at normal priority and its children inherit it.
package execauth

import (
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

// lowersPriorityAfterStart: Windows needs no post-start hook.
const lowersPriorityAfterStart = false

// lowerPriorityAtCreation adds BELOW_NORMAL_PRIORITY_CLASS to the creation
// flags. Both it and engineConfigureSubprocess (CREATE_NO_WINDOW) OR into the
// same SysProcAttr, so neither order loses a flag.
func lowerPriorityAtCreation(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= windows.BELOW_NORMAL_PRIORITY_CLASS
}

// lowerStartedPriority is unused on Windows (the flag did the work at creation).
func lowerStartedPriority(int) error { return nil }
