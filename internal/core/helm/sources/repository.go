// repository.go finds the source a chart dependency's repository names, so a
// subchart is fetched with that source's guard and credentials, and resolves a
// dependency's version range against what the source holds.
//
// The repository comes from the release Secret, which anyone allowed to write
// Secrets in the namespace could forge: on a server it must be one of the
// administrator's sources, by address or by name (`@name`, `alias:name`).
// Desktop also fetches from an address the user's Helm does not list, as
// `helm dependency build` would, anonymously.
package sources

import (
	"context"
	"fmt"
	"net/url"
	"strings"

	"github.com/Masterminds/semver/v3"
)

// RepositorySource is the source repository names among list; open (Desktop)
// also accepts an http(s):// or oci:// address no source lists.
func RepositorySource(list []Source, repository string, open bool) (Source, bool) {
	if name, ok := repositoryName(repository); ok {
		for _, source := range list {
			if source.Name == name {
				return source, true
			}
		}
		return Source{}, false
	}
	want, ok := normalizeURL(repository)
	if !ok {
		return Source{}, false
	}
	for _, source := range list {
		if holdsRepository(source, want) {
			if source.Kind == KindOCI {
				// A dependency's OCI repository may sit below the source's path;
				// the chart reference is the dependency's own repository.
				source.URL = repository
			}
			return source, true
		}
	}
	if !open {
		return Source{}, false
	}
	kind := KindHTTP
	if strings.HasPrefix(want, "oci://") {
		kind = KindOCI
	}
	return Source{Name: repository, Kind: kind, URL: repository}, true
}

// holdsRepository reports whether source serves the repository at want (a
// normalised address): an HTTP source at that very address, an OCI source at
// it or above it.
func holdsRepository(source Source, want string) bool {
	have, ok := normalizeURL(source.URL)
	switch {
	case !ok:
		return false
	case source.Kind == KindHTTP:
		return strings.HasPrefix(want, "http") && have == want
	case source.Kind == KindOCI:
		return strings.HasPrefix(want, "oci://") && (have == want || strings.HasPrefix(want, have+"/"))
	}
	return false
}

// repositoryName is the repository name of `@name` or `alias:name`.
func repositoryName(repository string) (string, bool) {
	if name, ok := strings.CutPrefix(repository, "@"); ok {
		return name, name != ""
	}
	if name, ok := strings.CutPrefix(repository, "alias:"); ok {
		return name, name != ""
	}
	return "", false
}

// normalizeURL lower-cases the scheme and host and drops a trailing slash.
func normalizeURL(raw string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return "", false
	}
	switch u.Scheme = strings.ToLower(u.Scheme); u.Scheme {
	case "http", "https", "oci":
	default:
		return "", false
	}
	u.Host = strings.ToLower(u.Host)
	return strings.TrimSuffix(u.String(), "/"), true
}

// Resolve is the newest version of chart in source within constraint (a
// Chart.yaml range); pre-releases only when the range admits them.
func (f *Fetcher) Resolve(ctx context.Context, source Source, chart, constraint string) (string, error) {
	c, err := semver.NewConstraint(constraint)
	if err != nil {
		return "", fmt.Errorf("%s: version range %q: %w", chart, constraint, err)
	}
	versions, err := f.Versions(ctx, source, chart)
	if err != nil {
		return "", err
	}
	for _, v := range versions { // newest first
		if parsed, err := semver.NewVersion(v.Version); err == nil && c.Check(parsed) {
			return v.Version, nil
		}
	}
	return "", fmt.Errorf("source %q holds no %s in %q", source.Name, chart, constraint)
}

// InRange reports whether version satisfies constraint.
func InRange(version, constraint string) bool {
	c, err := semver.NewConstraint(constraint)
	if err != nil {
		return false
	}
	v, err := semver.NewVersion(version)
	return err == nil && c.Check(v)
}
