// reveal_windows.go - Windows implementation for file reveal
//
// Uses 'explorer /select,' to reveal file in Explorer with selection.

//go:build windows

package backend

import "os/exec"

// revealInFinder opens Explorer with file selected (Windows)
func revealInFinder(path string) error {
	return exec.Command("explorer", "/select,"+path).Run()
}
