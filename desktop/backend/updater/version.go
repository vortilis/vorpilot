// version.go — semver-lite comparison.
//
// Supports the subset of semver we actually use: MAJOR.MINOR.PATCH with an
// optional "-suffix" (e.g. "0.1.1-rc1", "0.2.0-beta"). Suffixed versions
// are treated as pre-release and sort lower than the same unsuffixed
// version (0.2.0-beta < 0.2.0). Suffix ordering among each other is
// lexical (good enough: rc2 > rc1, beta < rc).
//
// Not a general-purpose semver lib — we don't need build metadata ("+abc"),
// multi-part pre-release tags ("-rc.1.2"), or range matching. Stdlib-only.
package updater

import (
	"fmt"
	"strconv"
	"strings"
)

type parsedVersion struct {
	major, minor, patch int
	suffix              string // empty = stable release
}

// parseVersion accepts "vX.Y.Z" or "X.Y.Z" with optional "-suffix".
// Returns error on malformed input.
func parseVersion(s string) (parsedVersion, error) {
	s = strings.TrimPrefix(s, "v")
	core, suffix := s, ""
	if i := strings.IndexByte(s, '-'); i >= 0 {
		core, suffix = s[:i], s[i+1:]
	}
	parts := strings.Split(core, ".")
	if len(parts) != 3 {
		return parsedVersion{}, fmt.Errorf("invalid version %q: need MAJOR.MINOR.PATCH", s)
	}
	nums := [3]int{}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return parsedVersion{}, fmt.Errorf("invalid version %q: part %d not a non-negative int", s, i)
		}
		nums[i] = n
	}
	return parsedVersion{nums[0], nums[1], nums[2], suffix}, nil
}

// compare returns -1, 0, 1 for a<b, a==b, a>b.
func (a parsedVersion) compare(b parsedVersion) int {
	for _, d := range []int{a.major - b.major, a.minor - b.minor, a.patch - b.patch} {
		if d != 0 {
			if d < 0 {
				return -1
			}
			return 1
		}
	}
	// core is equal — suffix breaks the tie (empty > any non-empty)
	switch {
	case a.suffix == "" && b.suffix == "":
		return 0
	case a.suffix == "":
		return 1
	case b.suffix == "":
		return -1
	case a.suffix < b.suffix:
		return -1
	case a.suffix > b.suffix:
		return 1
	}
	return 0
}

// IsNewer returns true if `candidate` is strictly newer than `current`.
// Both arguments may be prefixed with "v". Returns false on parse error —
// an unparseable tag is treated as not-newer (conservative: don't suggest
// upgrading to something we can't reason about).
func IsNewer(candidate, current string) bool {
	c, err1 := parseVersion(candidate)
	cur, err2 := parseVersion(current)
	if err1 != nil || err2 != nil {
		return false
	}
	return c.compare(cur) > 0
}
