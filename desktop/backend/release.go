// release.go — production-build stdio mute.
//
// In release builds (`make desktop`, ldflags.sh BUILD_MODE=release), main() calls
// NukeStdio() before any output to redirect stdout/stderr to /dev/null at
// both Go-level (os.Stdout/os.Stderr) and OS-level (fd via dup2/dup3 on
// unix, SetStdHandle on Windows). This prevents leakage of kubeconfig
// content, tokens, cluster IPs, and namespace names to the terminal,
// macOS Console.app, or journald.
//
// Symmetry with logging.go's debugBuild flow:
//   debugBuild=true  → file logging in LogDir (diagnostics)
//   releaseBuild=true → stdio nuked (production)
//   neither          → live stdout/stderr (developer dev builds)
//
// Both flags are stamped via ldflags.sh based on BUILD_MODE.

package backend

import "os"

// releaseMode is set from main() before NewScoutBackend() to switch Scout's
// embedded logger to /dev/null + ERROR level. Read by NewScoutBackend.
var releaseMode bool

// SetReleaseMode is invoked by main() when releaseBuild ldflag is "true".
// Must be called before NewScoutBackend so Scout config picks up the mode.
func SetReleaseMode(v bool) { releaseMode = v }

// IsReleaseMode reports whether the binary was built with releaseBuild=true.
// Used by scout.go to silence the embedded logger.
func IsReleaseMode() bool { return releaseMode }

// NukeStdio redirects stdout and stderr to /dev/null at both Go-level and
// OS-level (fd or Windows std handle). After this call:
//   - fmt.Print*, log.Print*, println(), panic output go to /dev/null
//   - cgo and runtime writes via fd 1/2 also go to /dev/null
//   - Go runtime panic output (which writes to fd 2 directly) is silenced
//
// Returns the first error encountered. On error, partial state is possible
// (Go-level redirected but fd-level not), which is acceptable — caller
// cannot meaningfully report the error anyway since stdio is already
// being torn down.
func NukeStdio() error {
	devnull, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	os.Stdout = devnull
	os.Stderr = devnull
	if err := nukeStdioFD(1); err != nil {
		return err
	}
	if err := nukeStdioFD(2); err != nil {
		return err
	}
	return nil
}
