//go:build darwin || linux

// env_unix.go sets HOME when an app launched from the Finder or a desktop
// launcher starts without it: everything after, the read of the login shell
// (backend/shellenv.go) first, needs it.
package main

import (
	"os"
	"os/user"
)

// init runs before any logging exists, so there is nowhere to report a
// failure: HOME then stays unset, as the app was started.
func init() {
	if os.Getenv("HOME") != "" {
		return
	}
	if u, err := user.Current(); err == nil {
		_ = os.Setenv("HOME", u.HomeDir)
	}
}
