// reveal_darwin.go - macOS implementation for file reveal
//
// Uses 'open -R' to reveal file in Finder with selection.

//go:build darwin

package backend

import "os/exec"

// revealInFinder opens Finder with file selected (macOS)
func revealInFinder(path string) error {
	return exec.Command("open", "-R", path).Run()
}
