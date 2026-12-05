// kubeconfig_writable_unix.go — whether the user may write a path (macOS,
// Linux): access(2) with W_OK answers for this process's user, as kubectl's
// own write would be judged. Build constraint excludes Windows.

//go:build !windows

package backend

import "golang.org/x/sys/unix"

// pathWritable reports whether this process may write path (a file, or a
// directory's entries).
func pathWritable(path string) bool {
	return unix.Access(path, unix.W_OK) == nil
}
