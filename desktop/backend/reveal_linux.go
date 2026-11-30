// reveal_linux.go - Linux implementation for file reveal
//
// Uses 'xdg-open' to open containing folder.
// Note: Linux file managers don't have standard API for file selection.

//go:build linux

package backend

import (
	"os/exec"
	"path/filepath"
)

// revealInFinder opens file manager at folder (Linux - can't select file)
func revealInFinder(path string) error {
	dir := filepath.Dir(path)
	return exec.Command("xdg-open", dir).Run()
}
