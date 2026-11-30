// check.go tries a source before it is saved: does its address answer, is it
// what its kind says, and do its credentials pass. An HTTP repository must
// serve a Helm index (its charts are counted); an OCI registry must accept the
// credentials, or let anonymous callers in, at its /v2/ endpoint — a registry
// is a prefix, so which charts it holds is not known until one is asked for.
//
// It is a function, not an RPC: whoever may call it makes Scout send a
// request to an address of their choosing, so only callers that may add
// sources do (Desktop's settings, or an extension for whoever may change its
// list). The guard is the
// caller's: one allowing the source alone on a server — its internal
// permission as given, metadata addresses refused — and the open one on
// Desktop. Nothing is cached: a check reads the source anew.
package sources

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"oras.land/oras-go/v2/registry/remote"
	"oras.land/oras-go/v2/registry/remote/auth"
	"sigs.k8s.io/yaml"
)

// ErrNotIndex: an HTTP source's address answers, but not with a Helm index.
var ErrNotIndex = errors.New("not a chart repository index")

// CheckResult is what a check learned of a source that answered.
type CheckResult struct {
	// Charts is the number of charts an HTTP repository's index lists; -1
	// for a registry (it does not say).
	Charts int
}

// Check reads source (with the credentials it carries) through guard within
// limits. Describe gives the reason of a failure in a few words.
func Check(ctx context.Context, source Source, guard *Guard, limits Limits) (CheckResult, error) {
	if err := source.Validate(); err != nil {
		return CheckResult{}, err
	}
	switch source.Kind {
	case KindHTTP:
		client := NewHTTPClient(guard, limits)
		defer client.CloseIdleConnections()
		return checkIndex(ctx, client, source, limits)
	case KindOCI:
		// Token requests go to a host of the registry's choosing (an auth
		// service), which the archive guard allows when it is public.
		client := NewHTTPClient(guard.ForArchives(), limits)
		defer client.CloseIdleConnections()
		return CheckResult{Charts: -1}, checkRegistry(ctx, client, source)
	}
	return CheckResult{}, fmt.Errorf("source %q: unknown kind %q", source.Name, source.Kind)
}

// checkIndex fetches and parses the repository's index.yaml.
func checkIndex(ctx context.Context, client *http.Client, source Source, limits Limits) (CheckResult, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSuffix(source.URL, "/")+"/index.yaml", nil)
	if err != nil {
		return CheckResult{}, err
	}
	if source.Username != "" || source.Password != "" {
		req.SetBasicAuth(source.Username, source.Password)
	}
	resp, err := client.Do(req)
	if err != nil {
		return CheckResult{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return CheckResult{}, &StatusError{Code: resp.StatusCode}
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limits.MaxIndexBytes+1))
	if err != nil {
		return CheckResult{}, err
	}
	if int64(len(data)) > limits.MaxIndexBytes {
		return CheckResult{}, fmt.Errorf("index larger than %d bytes", limits.MaxIndexBytes)
	}
	// Charts are counted, not read: raw entries keep a big index cheap.
	var head struct {
		APIVersion string                     `json:"apiVersion"`
		Entries    map[string]json.RawMessage `json:"entries"`
	}
	if err := yaml.Unmarshal(data, &head); err != nil || (head.APIVersion == "" && head.Entries == nil) {
		return CheckResult{}, ErrNotIndex
	}
	return CheckResult{Charts: len(head.Entries)}, nil
}

// checkRegistry pings the registry's /v2/ endpoint with the source's
// credentials (anonymously without them): a wrong password is refused there,
// at the token service, whatever repository it names.
func checkRegistry(ctx context.Context, client *http.Client, source Source) error {
	u, err := url.Parse(source.URL)
	if err != nil {
		return err
	}
	registry, err := remote.NewRegistry(u.Host)
	if err != nil {
		return err
	}
	authClient := &auth.Client{Client: client, Cache: auth.NewCache()}
	if source.Username != "" || source.Password != "" {
		authClient.Credential = auth.StaticCredential(u.Host, auth.Credential{Username: source.Username, Password: source.Password})
	}
	registry.Client = authClient
	return registry.Ping(ctx)
}
