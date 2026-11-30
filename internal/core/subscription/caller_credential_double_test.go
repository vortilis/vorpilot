// caller_credential_double_test.go — a kubernetes.CallerCredential for this
// package's tests: it acts as every caller of the context with its groups, the
// shape an extension's caller credential takes. The open core carries no such
// credential outside tests.
package subscription

import (
	"context"
	"sort"
	"strings"

	"k8s.io/client-go/rest"

	"vortilis.com/vorpilot/internal/identity"
)

type testCallerCredential struct{}

func (c testCallerCredential) ForCaller(ctx context.Context, cfg *rest.Config) string {
	groups := append([]string(nil), identity.GroupsFromContext(ctx)...)
	cfg.Impersonate = rest.ImpersonationConfig{UserName: identity.UserFromContext(ctx), Groups: groups}
	return c.CallerKey(ctx)
}

func (testCallerCredential) CallerKey(ctx context.Context) string {
	return testCallerKey(identity.GroupsFromContext(ctx))
}

// testCallerKey keys a groups set as an extension's caller credential does:
// independent of order, and never empty — not even without groups, since ""
// means the credential does not act.
func testCallerKey(groups []string) string {
	sorted := append([]string(nil), groups...)
	sort.Strings(sorted)
	return "groups:" + strings.Join(sorted, "\x00")
}
