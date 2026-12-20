// cloud_settings.go — what the add-from-cloud wizard keeps between runs, in
// the app's config.json (config.go): the clusters the person ignores, and
// the connections a sync lists clusters through.
//
// An ignored cluster is still listed, with a mark, and can still be chosen by
// a click of its own; "choose all" leaves it out, and a sync never offers it
// as new. It is known by its cloud and its id, whatever identity lists it.
// Its name and region are kept only to show it in the list of ignored
// clusters. Changing the set marks the clusters the wizard holds at once
// (cloudService.setIgnored), so the page need not list again.
//
// A connection is an identity of a cloud and the scopes a sync lists for it,
// or all of them as the sync finds them; it is the only source of clusters a
// sync offers as new. The wizard keeps one when the person asks, once the
// identity's sign-in check passed; the person changes or removes it on the
// wizard's first step.
package backend

import (
	"errors"
	"slices"
)

// CloudSettings is the wizard's part of config.json.
type CloudSettings struct {
	Ignored     []CloudIgnoredCluster `json:"ignored,omitempty"`
	Connections []CloudConnection     `json:"connections,omitempty"`
}

// empty: nothing is kept, so config.json leaves the part out.
func (c *CloudSettings) empty() bool {
	return c == nil || (len(c.Ignored) == 0 && len(c.Connections) == 0)
}

// CloudIgnoredCluster is a cluster the person ignores: Provider and ID are
// its key (CloudCluster's), Name and Region are only shown.
type CloudIgnoredCluster struct {
	Provider string `json:"provider"`
	ID       string `json:"id"`
	Name     string `json:"name"`
	Region   string `json:"region"`
}

// CloudConnection is an identity a sync lists clusters through: Provider and
// Identity are its key; Scopes are listed, and with AllScopes every scope the
// identity sees when the sync runs as well.
type CloudConnection struct {
	Provider  string   `json:"provider"`
	Identity  string   `json:"identity"`
	AllScopes bool     `json:"allScopes"`
	Scopes    []string `json:"scopes"`
}

// valid: named, with a scope to list or all of them, none empty or twice.
func (c CloudConnection) valid() bool {
	if c.Identity == "" || (len(c.Scopes) == 0 && !c.AllScopes) {
		return false
	}
	seen := map[string]bool{}
	for _, scope := range c.Scopes {
		if scope == "" || seen[scope] {
			return false
		}
		seen[scope] = true
	}
	return true
}

// cloudIgnored is a set of ignored clusters, by cloud and id.
type cloudIgnored map[cloudIgnoredKey]bool

type cloudIgnoredKey struct{ provider, id string }

func newCloudIgnored(list []CloudIgnoredCluster) cloudIgnored {
	set := cloudIgnored{}
	for _, c := range list {
		set.set(c.Provider, c.ID, true)
	}
	return set
}

func (s cloudIgnored) has(provider, id string) bool {
	return s[cloudIgnoredKey{provider, id}]
}

func (s cloudIgnored) set(provider, id string, on bool) {
	if on {
		s[cloudIgnoredKey{provider, id}] = true
	} else {
		delete(s, cloudIgnoredKey{provider, id})
	}
}

// readCloudSettings is the wizard's part of config.json; never nil.
func readCloudSettings() *CloudSettings {
	cfg := LoadAppConfigFrom(appConfigPath())
	if cfg.Cloud == nil {
		return &CloudSettings{}
	}
	return cfg.Cloud
}

// readCloudIgnored is the ignored clusters config.json holds, in the order
// they were ignored; never nil.
func readCloudIgnored() []CloudIgnoredCluster {
	return append([]CloudIgnoredCluster{}, readCloudSettings().Ignored...)
}

// readCloudConnections is the connections config.json holds, in the order
// they were made; never nil.
func readCloudConnections() []CloudConnection {
	return append([]CloudConnection{}, readCloudSettings().Connections...)
}

// updateCloudSettings lets mutate change the wizard's part of config.json
// and saves it when mutate reports a change; an empty part is left out.
func updateCloudSettings(mutate func(*CloudSettings) bool) error {
	return updateAppConfig(func(cfg *AppConfig) bool {
		settings := cfg.Cloud
		if settings == nil {
			settings = &CloudSettings{}
		}
		if !mutate(settings) {
			return false
		}
		cfg.Cloud = settings
		if settings.empty() {
			cfg.Cloud = nil
		}
		return true
	})
}

// saveCloudIgnored adds c to the ignored clusters of config.json (its name
// and region updated when it is there already), or takes it out (on false).
// Nothing is written when nothing changes.
func saveCloudIgnored(c CloudIgnoredCluster, on bool) error {
	return updateCloudSettings(func(settings *CloudSettings) bool {
		list := settings.Ignored
		at := slices.IndexFunc(list, func(x CloudIgnoredCluster) bool { return x.Provider == c.Provider && x.ID == c.ID })
		switch {
		case on && at >= 0:
			if list[at] == c {
				return false
			}
			list[at] = c
		case on:
			list = append(list, c)
		case at >= 0:
			list = slices.Delete(list, at, at+1)
		default:
			return false
		}
		settings.Ignored = list
		return true
	})
}

// saveCloudConnection keeps c in config.json, in the place of the identity's
// connection when there is one. Nothing is written when nothing changes. No
// scopes are kept as an empty list, never null: the page reads an array.
func saveCloudConnection(c CloudConnection) error {
	c.Scopes = append([]string{}, c.Scopes...)
	return updateCloudSettings(func(settings *CloudSettings) bool {
		at := slices.IndexFunc(settings.Connections, func(x CloudConnection) bool {
			return x.Provider == c.Provider && x.Identity == c.Identity
		})
		switch {
		case at < 0:
			settings.Connections = append(settings.Connections, c)
		case settings.Connections[at].AllScopes == c.AllScopes && slices.Equal(settings.Connections[at].Scopes, c.Scopes):
			return false
		default:
			settings.Connections[at] = c
		}
		return true
	})
}

// deleteCloudConnection removes provider's connection of identity from
// config.json; nothing is written when there is none.
func deleteCloudConnection(provider, identity string) error {
	return updateCloudSettings(func(settings *CloudSettings) bool {
		kept := slices.DeleteFunc(settings.Connections, func(x CloudConnection) bool {
			return x.Provider == provider && x.Identity == identity
		})
		if len(kept) == len(settings.Connections) {
			return false
		}
		settings.Connections = kept
		return true
	})
}

// setIgnored ignores provider's cluster c.ID, or stops ignoring it, in
// config.json and in what the wizard holds: the active job's clusters and the
// kept ones of the discovery a write replaced. A discovery starting meanwhile
// reads config.json under mu (installJob), after the save or before this
// applies the change to it.
func (s *cloudService) setIgnored(c CloudIgnoredCluster, on bool) error {
	if _, err := s.provider(c.Provider); err != nil {
		return err
	}
	if c.ID == "" {
		return errCloudRequest
	}
	s.ignoreMu.Lock()
	defer s.ignoreMu.Unlock()
	if err := saveCloudIgnored(c, on); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.job != nil {
		s.job.setIgnored(c.Provider, c.ID, on)
	}
	if s.discovered != nil {
		// A new slice: discoveredClusters hands the old one out, read without mu.
		clusters := append([]CloudCluster{}, s.discovered.clusters...)
		for i := range clusters {
			if clusters[i].Provider == c.Provider && clusters[i].ID == c.ID {
				clusters[i].Ignored = on
			}
		}
		s.discovered = &cloudDiscovered{jobID: s.discovered.jobID, clusters: clusters, sync: s.discovered.sync}
	}
	return nil
}

// setConnection keeps c, refusing an unknown cloud or a connection that
// names nothing to list.
func (s *cloudService) setConnection(c CloudConnection) error {
	if _, err := s.provider(c.Provider); err != nil {
		return err
	}
	if !c.valid() {
		return errCloudRequest
	}
	return saveCloudConnection(c)
}

// cloudNoticeNotRemembered: the sign-in check passed, but the connection the
// person asked to keep could not be saved.
const cloudNoticeNotRemembered = "not-remembered"

// rememberAfter keeps c once a sign-in check ended with err: nil or a notice
// (signed in). A failed save turns the result into a notice saying so, after
// the check's own.
func rememberAfter(c CloudConnection, err error) error {
	var notice *cloudNotice
	if err != nil && !errors.As(err, &notice) {
		return err
	}
	saveErr := saveCloudConnection(c)
	if saveErr == nil {
		return err
	}
	message := "signed in, but the connection could not be kept for sync: " + saveErr.Error()
	if notice != nil {
		message = notice.Message + "; " + message
	}
	return &cloudNotice{Class: cloudNoticeNotRemembered, Message: message}
}
