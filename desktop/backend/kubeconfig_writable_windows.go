// kubeconfig_writable_windows.go — whether the user may write a path on
// Windows: the read-only attribute is what stops a write there (ACLs are
// left to the write itself, which reports a refusal as an error).

//go:build windows

package backend

import "os"

// pathWritable reports whether path does not carry the read-only attribute.
// A directory's read-only attribute does not stop creating files in it on
// Windows, so a directory counts as writable.
func pathWritable(path string) bool {
	info, err := os.Stat(path)
	if err != nil {
		return false
	}
	return info.IsDir() || info.Mode().Perm()&0o200 != 0
}
