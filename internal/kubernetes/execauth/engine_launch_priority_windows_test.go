//go:build windows

// engine_launch_priority_windows_test.go — the Windows half of the lowered
// launch priority: BELOW_NORMAL_PRIORITY_CLASS and the CREATE_NO_WINDOW that
// engineConfigureSubprocess sets both end up in the creation flags, whichever of
// the two calls runs first.
package execauth

import (
	"os/exec"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestLowerPriorityAtCreation_KeepsNoWindowInEitherOrder(t *testing.T) {
	orders := map[string][]func(*exec.Cmd){
		"configure first": {
			func(c *exec.Cmd) { engineConfigureSubprocess(c, time.Second) },
			lowerPriorityAtCreation,
		},
		"priority first": {
			lowerPriorityAtCreation,
			func(c *exec.Cmd) { engineConfigureSubprocess(c, time.Second) },
		},
	}
	for name, steps := range orders {
		t.Run(name, func(t *testing.T) {
			c := exec.Command("cmd.exe", "/c", "exit")
			for _, step := range steps {
				step(c)
			}
			flags := c.SysProcAttr.CreationFlags
			if flags&windows.CREATE_NO_WINDOW == 0 {
				t.Errorf("CREATE_NO_WINDOW lost: flags=%#x", flags)
			}
			if flags&windows.BELOW_NORMAL_PRIORITY_CLASS == 0 {
				t.Errorf("BELOW_NORMAL_PRIORITY_CLASS missing: flags=%#x", flags)
			}
		})
	}
}
