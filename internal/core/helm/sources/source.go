// Package sources knows where Helm charts come from: the chart repositories
// (HTTP indexes) and OCI registries a deployment may read, how to reach them
// safely, and which versions of a chart they hold.
//
// source.go is the model and the server's origin of it: the list the
// administrator sets (SCOUT_HELM_SOURCES, JSON), to which an extension may add
// at run time; with neither, no outbound request at all. Desktop reads the
// user's own Helm repositories (helmconfig.go) and the app's own list
// (appsources.go).
package sources

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
)

// Kind is how a source serves charts.
type Kind string

const (
	// KindHTTP is a chart repository with an index.yaml.
	KindHTTP Kind = "http"
	// KindOCI is an OCI registry repository (oci://host/path).
	KindOCI Kind = "oci"
)

// Source is one place charts come from.
type Source struct {
	Name string `json:"name"`
	Kind Kind   `json:"kind"`
	// URL: https://host/path for KindHTTP, oci://host/path for KindOCI.
	URL string `json:"url"`
	// AllowInternal lets the source resolve to private, loopback or
	// link-local addresses (an in-cluster repository); off by default so a
	// name cannot be pointed at the cluster's own services or cloud metadata.
	AllowInternal bool `json:"allowInternal,omitempty"`
	// CredentialsSecret names the Secret (in the server's namespace) holding
	// username and password, or a token; "" for an anonymous source.
	CredentialsSecret string `json:"credentialsSecret,omitempty"`
	// Username and Password: from the user's Helm files or the keychain on
	// Desktop, from the credentials Secret or an extension's list on a server;
	// never serialized back to a client.
	Username string `json:"-"`
	Password string `json:"-"`
	// Keychain: a source of Desktop's own list whose password is kept in the
	// system keychain; the keychain is asked for no other source.
	Keychain bool `json:"-"`
	// Origin says where the entry was configured ("helm" for the user's Helm
	// files, "app" for Desktop's own list, "server" for the administrator's
	// list, or an extension's own word).
	Origin string `json:"-"`
}

// Host is the source's host[:port], what the safe client allows.
func (s Source) Host() string {
	u, err := url.Parse(s.URL)
	if err != nil {
		return ""
	}
	return u.Host
}

// Redacted is the URL without the credentials it may carry, user name
// included (a token often sits there), for answers and logs.
func (s Source) Redacted() string {
	u, err := url.Parse(s.URL)
	if err != nil {
		return "(unparsable URL)"
	}
	u.User = nil
	return u.String()
}

// Validate refuses an entry the safe client could not use.
func (s Source) Validate() error {
	u, err := url.Parse(s.URL)
	if err != nil || u.Host == "" {
		return fmt.Errorf("source %q: bad URL", s.Name)
	}
	switch s.Kind {
	case KindHTTP:
		if u.Scheme != "https" && u.Scheme != "http" {
			return fmt.Errorf("source %q: a chart repository URL is http(s)://", s.Name)
		}
	case KindOCI:
		if u.Scheme != "oci" {
			return fmt.Errorf("source %q: a registry URL is oci://", s.Name)
		}
	default:
		return fmt.Errorf("source %q: kind must be http or oci", s.Name)
	}
	if strings.TrimSpace(s.Name) == "" {
		return fmt.Errorf("source %s: a name is required", s.Redacted())
	}
	// Names address sources in `helm repo add <name>` and <name>/<chart>.
	if strings.ContainsAny(s.Name, "/\\ \t\n") {
		return fmt.Errorf("source %q: a name has no slashes or spaces", s.Name)
	}
	return nil
}

// KeepsPasswordFor reports whether a password stored for s may go on to
// next: the same scheme and host, so a source moved elsewhere — or from https
// to http, where it would travel in clear — needs its password again.
func (s Source) KeepsPasswordFor(next Source) bool {
	a, errA := url.Parse(s.URL)
	b, errB := url.Parse(next.URL)
	return errA == nil && errB == nil && strings.EqualFold(a.Scheme, b.Scheme) && strings.EqualFold(a.Host, b.Host)
}

// RefuseURLCredentials refuses a source whose URL carries credentials: the
// sources' addresses are shown to every user and in the equivalent helm
// commands, and a list file is not a place for a password.
func (s Source) RefuseURLCredentials() error {
	if u, err := url.Parse(s.URL); err == nil && u.User != nil {
		return fmt.Errorf("source %q: credentials do not belong in its URL; use the password field or a credentials Secret", s.Name)
	}
	return nil
}

// ParseServerSources reads the administrator's list (a JSON array); "" is
// no sources. An unknown field (a misspelled allowInternal) is refused rather
// than ignored, and so are credentials in a URL: every signed-in user sees the
// sources' addresses, and the equivalent helm commands carry them.
func ParseServerSources(text string) ([]Source, error) {
	if strings.TrimSpace(text) == "" {
		return nil, nil
	}
	var list []Source
	decoder := json.NewDecoder(strings.NewReader(text))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&list); err != nil {
		return nil, fmt.Errorf("helm sources: %w", err)
	}
	seen := map[string]bool{}
	for i := range list {
		list[i].Origin = "server"
		if err := list[i].Validate(); err != nil {
			return nil, err
		}
		if err := list[i].RefuseURLCredentials(); err != nil {
			return nil, err
		}
		if seen[list[i].Name] {
			return nil, fmt.Errorf("helm sources: %q is listed twice", list[i].Name)
		}
		seen[list[i].Name] = true
	}
	return list, nil
}
