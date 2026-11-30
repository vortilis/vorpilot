// project.go tells whether a source's chart of some name is the installed
// chart or another project's that happens to share the name. A release keeps
// no trace of where its chart came from, so sources are matched by name; the
// chart's home and sources (Chart.yaml) narrow that: the installed chart's
// against the source's entry for the same version. One address in common
// confirms; both sides naming addresses and none in common marks the source
// foreign. Anything less certain counts the source: a side naming no address
// (an OCI tag list carries no metadata), or a source that no longer lists the
// installed version — charts move their home and repositories between
// versions, and indexes drop old versions, so comparing against another
// version would hide real updates of long-lived releases.
//
// Addresses are compared by host and path, without scheme, credentials, port,
// "www.", a trailing slash or ".git"; a GitHub or GitLab address counts by its
// repository (host/owner/repo), so /tree/main/charts/x and the repository's
// root match.
package sources

import (
	"net/url"
	"strings"
)

// Match is what the metadata says of a source's chart.
type Match int

const (
	// MatchUnknown: a side names no address, or the source lacks the
	// installed version.
	MatchUnknown Match = iota
	// MatchConfirmed: an address in common.
	MatchConfirmed
	// MatchForeign: addresses on both sides for the same version, none in
	// common.
	MatchForeign
)

// Project is the installed chart's home and sources.
type Project struct {
	Home    string
	Sources []string
}

// MatchProject compares project with the source's entry for installed among
// versions.
func MatchProject(project Project, versions []Version, installed string) Match {
	mine := addresses(project.Home, project.Sources)
	if len(mine) == 0 {
		return MatchUnknown
	}
	for _, v := range versions {
		if v.Version != installed {
			continue
		}
		theirs := addresses(v.Home, v.Sources)
		if len(theirs) == 0 {
			return MatchUnknown
		}
		for address := range theirs {
			if mine[address] {
				return MatchConfirmed
			}
		}
		return MatchForeign
	}
	return MatchUnknown
}

// repositoryHosts count an address by its repository: host/owner/repo.
var repositoryHosts = map[string]bool{"github.com": true, "gitlab.com": true}

// addresses normalises URLs for comparison.
func addresses(home string, sources []string) map[string]bool {
	out := map[string]bool{}
	for _, raw := range append([]string{home}, sources...) {
		if a := normaliseAddress(raw); a != "" {
			out[a] = true
		}
	}
	return out
}

// normaliseAddress is raw as host/path, lower case; "" for nothing usable.
func normaliseAddress(raw string) string {
	raw = strings.ToLower(strings.TrimSpace(raw))
	if raw == "" {
		return ""
	}
	raw = strings.TrimPrefix(raw, "git+")
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" {
		return ""
	}
	host := strings.TrimPrefix(u.Hostname(), "www.")
	parts := strings.FieldsFunc(u.Path, func(r rune) bool { return r == '/' })
	if repositoryHosts[host] && len(parts) > 2 {
		parts = parts[:2]
	}
	path := strings.TrimSuffix(strings.Join(parts, "/"), ".git")
	if path == "" {
		return host
	}
	return host + "/" + path
}
