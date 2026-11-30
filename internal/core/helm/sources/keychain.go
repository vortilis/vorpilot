// keychain.go keeps the passwords of Desktop's own chart sources in the
// operating system's keychain — Keychain on macOS, Credential Manager on
// Windows, the Secret Service on Linux — under one service name, one entry
// per source name. Nothing else stores them: not the sources file, not
// memory beyond a short cache (credentials.go). A desktop without a keychain
// (a Linux session with no Secret Service running) refuses to store: the
// platform's error comes back (ErrNoKeychain where the library names the
// case), and the user keeps such a source anonymous; an anonymous source never
// reaches the keychain at all (appsources.go marks the others).
//
// Known limitation: on macOS the library writes through /usr/bin/security, so
// the item carries no app-specific access list — another process of the same
// user can read it without a prompt, as it could the user's Helm files.
package sources

import (
	"errors"

	"github.com/zalando/go-keyring"
)

// KeychainService names the keychain entries of the app's chart sources.
const KeychainService = "VorPilot chart sources"

// ErrNoKeychain: the system offers no keychain to keep a password in.
var ErrNoKeychain = errors.New("no system keychain is available to keep the password")

// StorePassword keeps password for source name ("" removes it).
func StorePassword(name, password string) error {
	if password == "" {
		return DeletePassword(name)
	}
	if err := keyring.Set(KeychainService, name, password); err != nil {
		return keychainError(err)
	}
	return nil
}

// DeletePassword removes source name's password; none stored is fine.
func DeletePassword(name string) error {
	if err := keyring.Delete(KeychainService, name); err != nil && !errors.Is(err, keyring.ErrNotFound) {
		return keychainError(err)
	}
	return nil
}

// LoadPassword is source name's password, "" when none is stored.
func LoadPassword(name string) (string, error) {
	password, err := keyring.Get(KeychainService, name)
	if errors.Is(err, keyring.ErrNotFound) {
		return "", nil
	}
	if err != nil {
		return "", keychainError(err)
	}
	return password, nil
}

// keychainError names a missing keychain as such (the library reports the
// platform's own error otherwise).
func keychainError(err error) error {
	if errors.Is(err, keyring.ErrUnsupportedPlatform) {
		return ErrNoKeychain
	}
	return err
}
