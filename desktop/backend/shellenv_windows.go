// shellenv_windows.go — Windows has no login shell to read: GUI apps get the
// user's variables already, and ReadShellEnv reports not-applicable without
// calling these.
package backend

import "errors"

var errNoLoginShell = errors.New("no login shell on Windows")

func startShell(string, []string, string) (<-chan shellResult, func(), error) {
	return nil, nil, errNoLoginShell
}

func knownShellDirs(string) []string { return nil }

func killShells() {}
