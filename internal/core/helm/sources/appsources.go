// appsources.go is Desktop's own list of chart sources, beside the user's
// Helm repositories: what Helm's files cannot hold (OCI repositories) or the
// user prefers to keep apart. A JSON file in the app's config directory holds
// each source's name, kind, URL, user name and whether a password is kept for
// it — never the password, which lives in the operating system's keychain
// (keychain.go); the keychain is asked only for the sources marked so. Scout
// reads the file at every call, as it does Helm's, so a change shows up at
// once; the Desktop settings write it. An entry that is not valid is left out
// and reported, so one bad line does not take every source down with it.
package sources

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// OriginApp marks a source of the app's own list.
const OriginApp = "app"

// appSource is one entry of the file.
type appSource struct {
	Name     string `json:"name"`
	Kind     Kind   `json:"kind"`
	URL      string `json:"url"`
	Username string `json:"username,omitempty"`
	// Keychain: a password is kept for the source in the keychain.
	Keychain bool `json:"keychain,omitempty"`
}

// SkippedSourcesError reports entries of the app's list left out as not
// valid; the sources returned with it are the valid ones.
type SkippedSourcesError struct {
	Path     string
	Problems []string
}

func (e *SkippedSourcesError) Error() string {
	return fmt.Sprintf("%s: entries left out (%s); the next change in the settings drops them", e.Path, strings.Join(e.Problems, "; "))
}

// LoadAppSources reads the app's own list; a missing file (or no path) is an
// empty list. Entries that are not valid are left out: the valid ones come
// back with a *SkippedSourcesError naming the others.
func LoadAppSources(path string) ([]Source, error) {
	if path == "" {
		return nil, nil
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("app chart sources %s: %w", path, err)
	}
	var entries []appSource
	if err := json.Unmarshal(data, &entries); err != nil {
		return nil, fmt.Errorf("app chart sources %s: %w", path, err)
	}
	out := make([]Source, 0, len(entries))
	var skipped []string
	for _, e := range entries {
		source := Source{Name: e.Name, Kind: e.Kind, URL: e.URL, Username: e.Username, Keychain: e.Keychain, Origin: OriginApp}
		err := source.Validate()
		if err == nil {
			err = source.RefuseURLCredentials()
		}
		if err != nil {
			skipped = append(skipped, err.Error())
			continue
		}
		out = append(out, source)
	}
	if len(skipped) > 0 {
		return out, &SkippedSourcesError{Path: path, Problems: skipped}
	}
	return out, nil
}

// SaveAppSources writes the app's own list (names, kinds, URLs, user names
// and whether a password is kept), readable by the user alone.
func SaveAppSources(path string, list []Source) error {
	entries := make([]appSource, 0, len(list))
	seen := map[string]bool{}
	for _, s := range list {
		s.Name = strings.TrimSpace(s.Name)
		if err := s.Validate(); err != nil {
			return err
		}
		if err := s.RefuseURLCredentials(); err != nil {
			return err
		}
		if seen[s.Name] {
			return fmt.Errorf("source %q is listed twice", s.Name)
		}
		seen[s.Name] = true
		entries = append(entries, appSource{Name: s.Name, Kind: s.Kind, URL: strings.TrimSpace(s.URL), Username: s.Username, Keychain: s.Keychain})
	}
	data, err := json.MarshalIndent(entries, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o600)
}
