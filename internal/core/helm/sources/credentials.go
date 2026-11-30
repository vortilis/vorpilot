// credentials.go fills a source's credentials just before a request leaves.
// On a server they come from the Secret the source names (CredentialsSecret,
// in the server's namespace, keys "username" and "password"), read through
// the Kubernetes API rather than mounted, so a rotated Secret takes effect
// without a restart. On Desktop, a source of the app's own list (appsources.go)
// takes its password from the operating system's keychain (keychain.go); the
// user's Helm repositories carry theirs from Helm's own file. The values stay
// inside the fetcher: listings, answers and logs never carry them. A read is
// kept for a short while, so the requests of one page do not each repeat it.
package sources

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
)

// SecretReader returns a Secret's data by name (the server's namespace).
type SecretReader func(ctx context.Context, name string) (map[string][]byte, error)

// CredentialsFunc returns source with its credentials filled in.
type CredentialsFunc func(ctx context.Context, source Source) (Source, error)

type cachedCredentials struct {
	username, password string
	err                error
	until              time.Time
}

// cached fills a source whose key (key returns "" for a source to pass as it
// is) was read through read within ttl from the cache, else reads it — a
// failed read is kept too, so a missing Secret or locked keychain does not
// cost a read per request — but not a read the caller's request cut short:
// one cancelled request must not leave a "canceled" answer for the others.
// Expired entries are dropped whenever a read is stored, so the values of a
// removed source or an old Secret do not stay in memory.
func cached(key func(Source) string, read func(context.Context, Source) cachedCredentials, ttl time.Duration) CredentialsFunc {
	var mu sync.Mutex
	cache := map[string]cachedCredentials{}
	return func(ctx context.Context, source Source) (Source, error) {
		k := key(source)
		if k == "" {
			return source, nil
		}
		mu.Lock()
		entry, ok := cache[k]
		mu.Unlock()
		if !ok || time.Now().After(entry.until) {
			entry = read(ctx, source)
			if entry.err != nil && ctx.Err() != nil {
				return source, fmt.Errorf("source %q: %w", source.Name, entry.err)
			}
			now := time.Now()
			entry.until = now.Add(ttl)
			mu.Lock()
			for other, e := range cache {
				if now.After(e.until) {
					delete(cache, other)
				}
			}
			cache[k] = entry
			mu.Unlock()
		}
		if entry.err != nil {
			return source, fmt.Errorf("source %q: %w", source.Name, entry.err)
		}
		if entry.username != "" {
			source.Username = entry.username
		}
		source.Password = entry.password
		return source, nil
	}
}

// SecretCredentials fills a source naming a credentials Secret from it,
// read through read (nil outside a cluster: such a source fails) and kept
// for ttl. A source naming none passes as it is.
func SecretCredentials(read SecretReader, ttl time.Duration) CredentialsFunc {
	return cached(func(s Source) string { return s.CredentialsSecret }, func(ctx context.Context, s Source) cachedCredentials {
		name := s.CredentialsSecret
		if read == nil {
			return cachedCredentials{err: fmt.Errorf("credentials Secret %q: Scout runs outside a cluster and cannot read it", name)}
		}
		data, err := read(ctx, name)
		if err != nil {
			return cachedCredentials{err: secretReadError(name, err)}
		}
		password := strings.TrimSpace(string(data["password"]))
		if password == "" {
			return cachedCredentials{err: fmt.Errorf("credentials Secret %q has no password key", name)}
		}
		return cachedCredentials{username: strings.TrimSpace(string(data["username"])), password: password}
	}, ttl)
}

// secretReadError says why a credentials Secret could not be read without the
// API server's own text: every user sees a source's error, and that text names
// Scout's ServiceAccount and namespace.
func secretReadError(name string, err error) error {
	switch {
	case apierrors.IsNotFound(err):
		return fmt.Errorf("credentials Secret %q does not exist", name)
	case apierrors.IsForbidden(err):
		return fmt.Errorf("credentials Secret %q: Scout may not read it", name)
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return fmt.Errorf("credentials Secret %q: %w", name, err)
	}
	return fmt.Errorf("credentials Secret %q could not be read", name)
}

// PasswordReader returns the password stored for an app source, "" when none
// is stored.
type PasswordReader func(name string) (string, error)

// KeychainCredentials fills a source of the app's own list that keeps a
// password in the keychain (Source.Keychain) with the password read through
// read, kept for ttl; its user name is the list's. Other sources — an
// anonymous one included — pass as they are: a desktop without a keychain
// still reads them, and a locked keychain asks for nothing they do not need.
// The cache is keyed by name and address, so a source re-added under the same
// name for another host never gets the old one's password.
func KeychainCredentials(read PasswordReader, ttl time.Duration) CredentialsFunc {
	return cached(func(s Source) string {
		if s.Origin != OriginApp || !s.Keychain {
			return ""
		}
		return s.Name + "\x00" + s.URL
	}, func(_ context.Context, s Source) cachedCredentials {
		password, err := read(s.Name)
		if err != nil {
			return cachedCredentials{err: fmt.Errorf("its password could not be read from the keychain: %w", err)}
		}
		return cachedCredentials{password: password}
	}, ttl)
}
