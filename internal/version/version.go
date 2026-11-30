// Package version provides build version information for Scout.
package version

import "runtime"

// Version is set at build time via ldflags.
// Default value "dev" is used for development builds.
var Version = "dev"

// GoVersion is the Go version the binary was built with, set at build time via
// ldflags by a build whose toolchain hides runtime.Version (an obfuscating
// build reports "unknown" there). Empty: runtime.Version is right.
var GoVersion = ""

// Go is the Go version the binary was built with: GoVersion when the build set
// it, runtime.Version otherwise.
func Go() string {
	if GoVersion != "" {
		return GoVersion
	}
	return runtime.Version()
}
