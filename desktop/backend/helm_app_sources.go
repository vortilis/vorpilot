/**
 * helm_app_sources.go - Desktop's own chart sources, edited in the app's
 * settings: the list lives in helm-sources.json beside config.json (names,
 * kinds, URLs, user names, and whether a password is kept), the passwords in
 * the operating system's keychain (core/helm/sources keychain.go). The keychain
 * is touched only for a source that has a password, so anonymous sources work
 * on a desktop without one and never trigger an unlock prompt. The embedded
 * Scout reads the same file, named to it at start-up (ApplyHelmAppSources), at
 * every call — a change shows up without a restart. A source is tried before
 * it is saved (core/helm/sources check.go) unless the user saves it anyway.
 * Passwords only go in: the settings learn whether one is stored, never its
 * value.
 */
package backend

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"vortilis.com/vorpilot/internal/config"
	"vortilis.com/vorpilot/internal/core/helm/sources"
	"vortilis.com/vorpilot/internal/service"
)

// helmAppSourcesFile is the file of the app's own chart sources.
const helmAppSourcesFile = "helm-sources.json"

// HelmAppSource - one source of the app's own list, as the settings show it
type HelmAppSource struct {
	Name        string `json:"name"`
	Kind        string `json:"kind"` // "http" | "oci"
	URL         string `json:"url"`
	Username    string `json:"username"`
	HasPassword bool   `json:"hasPassword"`
	// Shadowed: one of the user's Helm repositories has the same name, and
	// that one is used.
	Shadowed bool `json:"shadowed"`
}

// HelmAppSources - the app's own list and what was left out of the file
type HelmAppSources struct {
	Sources []HelmAppSource `json:"sources"`
	// Problem: entries of the file left out as not valid ("" when none).
	Problem string `json:"problem"`
}

// HelmAppSourceInput - a source to add or change
type HelmAppSourceInput struct {
	// PreviousName: the source being changed ("" adds one).
	PreviousName string `json:"previousName"`
	Name         string `json:"name"`
	Kind         string `json:"kind"`
	URL          string `json:"url"`
	Username     string `json:"username"`
	// Password replaces the stored one when SetPassword; "" with SetPassword
	// removes it. Without SetPassword the stored one stays.
	Password    string `json:"password"`
	SetPassword bool   `json:"setPassword"`
	// SkipCheck saves without trying the source first ("Save anyway").
	SkipCheck bool `json:"skipCheck"`
}

// HelmAppSourceCheck - what trying a source found
type HelmAppSourceCheck struct {
	// Error: why the source could not be read, in a few words ("" when it
	// answered). A save that ends with one saved nothing.
	Error string `json:"error"`
	// Charts: the charts an HTTP repository's index lists; -1 for a registry.
	Charts int `json:"charts"`
}

// helmAppSourcesPath is the list's file beside config.json.
func helmAppSourcesPath() string {
	config := appConfigPath()
	if config == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(config), helmAppSourcesFile)
}

// ApplyHelmAppSources names the list's file to the embedded Scout (its
// SCOUT_HELM_APP_SOURCES_FILE). Must run before NewScoutBackend().
func ApplyHelmAppSources() {
	if path := helmAppSourcesPath(); path != "" {
		if err := os.Setenv("SCOUT_HELM_APP_SOURCES_FILE", path); err != nil {
			fmt.Printf("[Config] SCOUT_HELM_APP_SOURCES_FILE not applied: %v\n", err)
		}
	}
}

// loadAppSources reads the list; entries left out as not valid come back as
// the problem, not as a failure.
func loadAppSources(path string) ([]sources.Source, string, error) {
	list, err := sources.LoadAppSources(path)
	var skipped *sources.SkippedSourcesError
	if errors.As(err, &skipped) {
		return list, skipped.Error(), nil
	}
	return list, "", err
}

// helmRepositoryNames are the names of the user's Helm repositories (none
// when Helm's file cannot be read: the app's list is still editable).
func helmRepositoryNames() map[string]bool {
	names := map[string]bool{}
	if helm, err := sources.LoadHelmRepositories(sources.HelmRepositoriesPath()); err == nil {
		for _, s := range helm {
			names[s.Name] = true
		}
	}
	return names
}

// GetHelmAppSources lists the app's own chart sources.
func (b *ScoutBackend) GetHelmAppSources() (HelmAppSources, error) {
	list, problem, err := loadAppSources(helmAppSourcesPath())
	if err != nil {
		return HelmAppSources{}, err
	}
	helm := helmRepositoryNames()
	out := HelmAppSources{Sources: make([]HelmAppSource, 0, len(list)), Problem: problem}
	for _, s := range list {
		out.Sources = append(out.Sources, HelmAppSource{
			Name: s.Name, Kind: string(s.Kind), URL: s.URL, Username: s.Username,
			HasPassword: s.Keychain, Shadowed: helm[s.Name],
		})
	}
	return out, nil
}

// TestHelmAppSource tries a source as the form holds it — the stored
// password when no new one is given — without saving anything.
func (b *ScoutBackend) TestHelmAppSource(in HelmAppSourceInput) (HelmAppSourceCheck, error) {
	list, _, err := loadAppSources(helmAppSourcesPath())
	if err != nil {
		return HelmAppSourceCheck{}, err
	}
	entry, previous, _, err := planAppSource(in, list)
	if err != nil {
		return HelmAppSourceCheck{}, err
	}
	return checkAppSource(in, previous, entry)
}

// SaveHelmAppSource adds a source or changes one (renaming moves its
// password), after trying it unless SkipCheck: a source that cannot be read
// is not saved, and the check says why. A name the user's Helm repositories
// already have is refused: names address sources. A source that moves to
// another host does not take its password along unless the user enters it
// again.
func (b *ScoutBackend) SaveHelmAppSource(in HelmAppSourceInput) (HelmAppSourceCheck, error) {
	path := helmAppSourcesPath()
	if path == "" {
		return HelmAppSourceCheck{}, errors.New("the app's config directory is unknown")
	}
	list, _, err := loadAppSources(path)
	if err != nil {
		return HelmAppSourceCheck{}, err
	}
	entry, previous, next, err := planAppSource(in, list)
	if err != nil {
		return HelmAppSourceCheck{}, err
	}
	var check HelmAppSourceCheck
	if !in.SkipCheck {
		if check, err = checkAppSource(in, previous, entry); err != nil || check.Error != "" {
			return check, err
		}
	}
	return check, saveAppSource(path, in, list, previous, next, entry)
}

// planAppSource validates in against list: the entry to write, the source it
// replaces (nil when adding) and the list without that one.
func planAppSource(in HelmAppSourceInput, list []sources.Source) (sources.Source, *sources.Source, []sources.Source, error) {
	name := strings.TrimSpace(in.Name)
	if helmRepositoryNames()[name] {
		return sources.Source{}, nil, nil, fmt.Errorf("your Helm repositories already have a source named %q", name)
	}
	entry := sources.Source{Name: name, Kind: sources.Kind(in.Kind), URL: strings.TrimSpace(in.URL), Username: strings.TrimSpace(in.Username)}
	if err := entry.Validate(); err != nil {
		return sources.Source{}, nil, nil, err
	}
	if err := entry.RefuseURLCredentials(); err != nil {
		return sources.Source{}, nil, nil, err
	}
	var previous *sources.Source
	next := make([]sources.Source, 0, len(list)+1)
	for i, s := range list {
		switch {
		case in.PreviousName != "" && s.Name == in.PreviousName:
			previous = &list[i]
			continue
		case s.Name == name:
			return sources.Source{}, nil, nil, fmt.Errorf("a source named %q exists already", name)
		}
		next = append(next, s)
	}
	if in.PreviousName != "" && previous == nil {
		return sources.Source{}, nil, nil, fmt.Errorf("no source named %q", in.PreviousName)
	}
	return entry, previous, next, nil
}

// errPasswordStays refuses to carry a stored password to another address.
func errPasswordStays(name string) error {
	return fmt.Errorf("source %q moves to another address: enter its password again, or forget it", name)
}

// checkAppSource tries entry with the password the save would keep: the new
// one, else the stored one when the source keeps its address. A move the save
// would refuse is refused here, before any request.
func checkAppSource(in HelmAppSourceInput, previous *sources.Source, entry sources.Source) (HelmAppSourceCheck, error) {
	switch {
	case in.SetPassword:
		entry.Password = in.Password
	case previous != nil && previous.Keychain && !previous.KeepsPasswordFor(entry):
		return HelmAppSourceCheck{}, errPasswordStays(entry.Name)
	case previous != nil && previous.Keychain:
		password, err := sources.LoadPassword(previous.Name)
		if err != nil {
			return HelmAppSourceCheck{}, fmt.Errorf("the password could not be read from the system keychain: %w", err)
		}
		entry.Password = password
	}
	cfg := config.LoadLifecycleConfigFromEnv().Helm
	ctx, cancel := context.WithTimeout(context.Background(), cfg.SourceTimeout)
	defer cancel()
	result, err := sources.Check(ctx, entry, sources.OpenGuard(), service.HelmSourceLimits(cfg))
	if err != nil {
		return HelmAppSourceCheck{Error: sources.Describe(entry, err)}, nil
	}
	return HelmAppSourceCheck{Charts: result.Charts}, nil
}

// saveAppSource writes the planned change, keeping the password first.
func saveAppSource(path string, in HelmAppSourceInput, list []sources.Source, previous *sources.Source, next []sources.Source, entry sources.Source) error {
	if err := keepPassword(in, previous, &entry); err != nil {
		return err
	}
	if previous != nil {
		// In place: the list keeps its order.
		next = insertAt(next, list, previous, entry)
	} else {
		next = append(next, entry)
	}
	if err := sources.SaveAppSources(path, next); err != nil {
		return err
	}
	// The old entry's password goes once the list no longer names it.
	if previous != nil && previous.Keychain && (previous.Name != entry.Name || !entry.Keychain) {
		if err := sources.DeletePassword(previous.Name); err != nil {
			return fmt.Errorf("saved, but the old password could not be removed from the system keychain: %w", err)
		}
	}
	return nil
}

// keepPassword stores the new password, or carries the stored one over to
// entry, before the list names it: a list naming a password the keychain does
// not have would send the source out anonymously.
func keepPassword(in HelmAppSourceInput, previous, entry *sources.Source) error {
	switch {
	case in.SetPassword && in.Password != "":
		if err := sources.StorePassword(entry.Name, in.Password); err != nil {
			return fmt.Errorf("the password could not be kept in the system keychain: %w", err)
		}
		entry.Keychain = true
	case in.SetPassword, previous == nil, !previous.Keychain:
		entry.Keychain = false
	case !previous.KeepsPasswordFor(*entry):
		return errPasswordStays(entry.Name)
	case previous.Name != entry.Name:
		old, err := sources.LoadPassword(previous.Name)
		if err != nil {
			return fmt.Errorf("the password could not be read from the system keychain: %w", err)
		}
		if err := sources.StorePassword(entry.Name, old); err != nil {
			return fmt.Errorf("the password could not be kept in the system keychain: %w", err)
		}
		entry.Keychain = old != ""
	default:
		entry.Keychain = true
	}
	return nil
}

// insertAt is next with entry where previous stood in list.
func insertAt(next, list []sources.Source, previous *sources.Source, entry sources.Source) []sources.Source {
	at := 0
	for _, s := range list {
		if s.Name == previous.Name {
			break
		}
		at++
	}
	out := append([]sources.Source{}, next[:at]...)
	out = append(out, entry)
	return append(out, next[at:]...)
}

// RemoveHelmAppSource removes a source and its password.
func (b *ScoutBackend) RemoveHelmAppSource(name string) error {
	path := helmAppSourcesPath()
	if path == "" {
		return errors.New("the app's config directory is unknown")
	}
	list, _, err := loadAppSources(path)
	if err != nil {
		return err
	}
	next := make([]sources.Source, 0, len(list))
	keychain := false
	for _, s := range list {
		if s.Name == name {
			keychain = s.Keychain
			continue
		}
		next = append(next, s)
	}
	if err := sources.SaveAppSources(path, next); err != nil {
		return err
	}
	if keychain {
		if err := sources.DeletePassword(name); err != nil {
			return fmt.Errorf("removed, but its password could not be removed from the system keychain: %w", err)
		}
	}
	return nil
}
