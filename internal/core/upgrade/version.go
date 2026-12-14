// Package upgrade checks what a Kubernetes upgrade of a cluster would break:
// removed APIs still in use, version skew of the nodes, drain blockers, chart
// version constraints and support dates, for every one-minor step from the
// cluster's version up to the newest one the embedded data knows.
//
// The package splits I/O from judgement: the collectors (collect_*.go) read the
// cluster with the caller's credentials into Facts, and Evaluate turns Facts into
// a Report with no I/O at all, so every rule is tested on plain values. Nothing
// is fetched from the network at run time; the support dates and the API
// lifecycle table are built into the binary.
//
// version.go: Kubernetes versions — a cluster's GitVersion and minor versions —
// and the path of one-minor steps between two of them.
package upgrade

import (
	"fmt"
	"regexp"
	"strconv"
)

// Minor is a Kubernetes minor version, 1.N.
type Minor struct {
	Major int
	Minor int
}

// String is "1.N".
func (m Minor) String() string { return fmt.Sprintf("%d.%d", m.Major, m.Minor) }

// IsZero: no version.
func (m Minor) IsZero() bool { return m.Major == 0 && m.Minor == 0 }

// Less orders minors.
func (m Minor) Less(other Minor) bool {
	if m.Major != other.Major {
		return m.Major < other.Major
	}
	return m.Minor < other.Minor
}

// Add returns the minor n steps later (n may be negative; never below 1.0).
func (m Minor) Add(n int) Minor {
	next := Minor{Major: m.Major, Minor: m.Minor + n}
	if next.Minor < 0 {
		next.Minor = 0
	}
	return next
}

// Sub is how many minors m is ahead of other (same major; negative when behind).
func (m Minor) Sub(other Minor) int { return m.Minor - other.Minor }

var minorPattern = regexp.MustCompile(`^v?(\d+)\.(\d+)$`)

// ParseMinor parses "1.32" (a leading "v" is accepted).
func ParseMinor(text string) (Minor, bool) {
	match := minorPattern.FindStringSubmatch(text)
	if match == nil {
		return Minor{}, false
	}
	major, _ := strconv.Atoi(match[1])
	minor, _ := strconv.Atoi(match[2])
	return Minor{Major: major, Minor: minor}, true
}

// ServerVersion is a GitVersion as the API server reports it, e.g.
// "v1.31.4-eks-a737599", "v1.30.5-gke.1014001", "v1.31.4+k3s1".
type ServerVersion struct {
	Git   string
	Minor Minor
	Patch int
	// Suffix is everything after major.minor.patch ("-eks-a737599", "+k3s1", "").
	Suffix string
}

var gitVersionPattern = regexp.MustCompile(`^v?(\d+)\.(\d+)\.(\d+)(.*)$`)

// ParseServerVersion parses a GitVersion.
func ParseServerVersion(git string) (ServerVersion, error) {
	match := gitVersionPattern.FindStringSubmatch(git)
	if match == nil {
		return ServerVersion{}, fmt.Errorf("not a Kubernetes version: %q", git)
	}
	major, _ := strconv.Atoi(match[1])
	minor, _ := strconv.Atoi(match[2])
	patch, _ := strconv.Atoi(match[3])
	return ServerVersion{Git: git, Minor: Minor{Major: major, Minor: minor}, Patch: patch, Suffix: match[4]}, nil
}

// Shaped is the GitVersion this cluster would report at minor and patch: the
// same suffix, so a check against it (a chart's kubeVersion) sees what Helm
// will see — managed platforms report prerelease-shaped versions
// ("-eks-…", "-gke.…") that a constraint without "-0" refuses.
func (v ServerVersion) Shaped(minor Minor, patch int) string {
	return fmt.Sprintf("v%d.%d.%d%s", minor.Major, minor.Minor, patch, v.Suffix)
}

// Step is one minor upgrade of the control plane, From → To (To = From+1).
type Step struct {
	From Minor
	To   Minor
}

// Path is the steps from → to, one minor each; empty when to is not newer.
func Path(from, to Minor) []Step {
	var steps []Step
	for current := from; current.Less(to); current = current.Add(1) {
		steps = append(steps, Step{From: current, To: current.Add(1)})
	}
	return steps
}

var tagVersionPattern = regexp.MustCompile(`^v?(\d+)\.(\d+)(?:\.\d+)?`)

// MinorOfTag reads the minor of an image tag or a kubelet version
// ("v1.31.2", "v1.31.2-eksbuild.3", "v1.30.5-gke.1014001", "1.29").
func MinorOfTag(tag string) (Minor, bool) {
	match := tagVersionPattern.FindStringSubmatch(tag)
	if match == nil {
		return Minor{}, false
	}
	major, _ := strconv.Atoi(match[1])
	minor, _ := strconv.Atoi(match[2])
	if major != 1 {
		return Minor{}, false
	}
	return Minor{Major: major, Minor: minor}, true
}
