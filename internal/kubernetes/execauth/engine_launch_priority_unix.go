//go:build !windows

// engine_launch_priority_unix.go — Unix half of the lowered launch priority
// (engine_launch_priority.go): no creation flag exists, so the plugin's process
// group is reniced right after start.
package execauth

import (
	"os/exec"

	"golang.org/x/sys/unix"
)

// lowersPriorityAfterStart: Unix lowers a plugin through the post-start hook.
const lowersPriorityAfterStart = true

// launchNiceness is the nice value a lowered launch runs at: below the default
// 0, above "idle" (19) so a lowered plugin still finishes on a busy machine
// instead of starving.
const launchNiceness = 10

// lowerPriorityAtCreation is a no-op on Unix — nothing can be set before start.
func lowerPriorityAtCreation(*exec.Cmd) {}

// lowerStartedPriority renices the whole process group the plugin leads
// (configureSubprocess sets Setpgid, so pgid == pid). The group, not the pid: a
// wrapper such as gcloud's shell script may already have forked the interpreter,
// and that child is in the group; later children inherit the new value.
func lowerStartedPriority(pid int) error {
	return unix.Setpriority(unix.PRIO_PGRP, pid, launchNiceness)
}
