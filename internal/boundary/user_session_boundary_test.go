// user_session_boundary_test.go pins that the open core has no user sessions:
// who signed in, their groups, whether they administer the deployment and the
// seats they hold are an extension's (its own service, its session store). The
// core's frontend reads one neutral seam (useIdentity, extensions/types.ts
// IdentityFacts) whose default is one anonymous administrator. The test fails
// if a moved file is re-created or if core production code — Go, proto and
// the frontend, comments included — names the session's API or fields again.
package boundary

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

// removedUserSessionFiles moved to an extension with the caller's session.
var removedUserSessionFiles = []string{
	"frontend/src/stores/sessionStore.ts",
	"frontend/src/services/adapters/grpcWeb-session.ts",
	"frontend/src/services/adapters/types-session.ts",
}

// userSessionNames are the session's API and fields in any case style: the
// RPC and its messages, its authority and observer, the hash of the groups,
// the seats, and the frontend store's members.
var userSessionNames = regexp.MustCompile(
	`\b(GetSessionRequest|GetSessionResponse|MetaService/GetSession|HubSessionService|SessionAdmin|SetSessionAdmin|` +
		`SetSessionObserver|groups_hash|groupsHash|GroupsHash|current_seats|currentSeats|max_seats|maxSeats|active_users|` +
		`activeUsers|useSessionStore|serverSessionKnown|setDesktopAdmin|setAnonymousAdmin|startPeriodicSession|fetchSession)\b`)

func TestCore_HasNoUserSessions(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range removedUserSessionFiles {
		_, err := os.Stat(filepath.Join(root, path))
		switch {
		case err == nil:
			t.Errorf("%s exists in the core — the user's session is an extension's", path)
		case !errors.Is(err, fs.ErrNotExist):
			t.Errorf("%s: %v", path, err)
		}
	}
	var naming []string
	walkCoreSources(t, func(rel, content string) {
		for _, name := range userSessionNames.FindAllString(content, -1) {
			naming = append(naming, rel+": "+name)
		}
	})
	if len(naming) > 0 {
		t.Errorf("core code naming the user's session again: %v — it is an extension's; the core reads useIdentity", naming)
	}
}

// TestUserSessionNames_Detects pins the detector: what it must catch and what
// it must leave alone (the core's own exec and shell sessions, the informer
// pool's group-set key).
func TestUserSessionNames_Detects(t *testing.T) {
	for _, text := range []string{
		"message GetSessionResponse {", "w.Meta.SetSessionAdmin(admin)", "session.groupsHash",
		"string groups_hash = 4;", "maxSeats: 0", "useSessionStore()", "'/scout.v1.MetaService/GetSession'",
		"scout.v1.HubSessionService/GetSession", "store.fetchSession(adapter)", "session.setAnonymousAdmin()",
	} {
		if !userSessionNames.MatchString(text) {
			t.Errorf("%q: not caught", text)
		}
	}
	for _, text := range []string{
		"execStore.getSession(props.tabId)", "useExecSessionStore()", "useShellSessionStore()",
		"GetSessionMetrics()", "InformerGroupsetUser", "the user's groups changed",
	} {
		if userSessionNames.MatchString(text) {
			t.Errorf("%q: caught", text)
		}
	}
}
