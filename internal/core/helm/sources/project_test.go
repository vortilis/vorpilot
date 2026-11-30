// project_test.go pins the project match: an address in common confirms
// (scheme, credentials, port, "www.", trailing slash and ".git" aside; a
// GitHub address by its repository), none in common for the installed version
// marks the source foreign, and a side without addresses — or a source that no
// longer lists the installed version — cannot tell.
package sources

import "testing"

func TestMatchProject(t *testing.T) {
	versions := []Version{
		{Version: "2.0.0", Home: "https://other.example.org"},
		{Version: "1.0.0", Home: "https://nginx.org", Sources: []string{"https://github.com/acme/charts.git"}},
		{Version: "0.8.0", Home: "https://elsewhere.example.org"},
	}
	mine := Project{Home: "http://www.nginx.org:80/"}
	if got := MatchProject(mine, versions, "1.0.0"); got != MatchConfirmed {
		t.Fatalf("installed version's entry: %v", got)
	}
	if got := MatchProject(mine, versions, "0.8.0"); got != MatchForeign {
		t.Fatalf("same version, other addresses: %v", got)
	}
	// The index dropped the installed version: addresses of other versions
	// may have moved, so it cannot tell.
	if got := MatchProject(mine, versions, "0.9.0"); got != MatchUnknown {
		t.Fatalf("installed version absent: %v", got)
	}
	if got := MatchProject(Project{Sources: []string{"github.com/acme/charts/tree/main/charts/web"}}, versions, "1.0.0"); got != MatchConfirmed {
		t.Fatalf("a path inside the repository: %v", got)
	}
	if got := MatchProject(Project{}, versions, "1.0.0"); got != MatchUnknown {
		t.Fatalf("no metadata here: %v", got)
	}
	if got := MatchProject(mine, []Version{{Version: "1.0.0"}}, "1.0.0"); got != MatchUnknown {
		t.Fatalf("no metadata there (OCI): %v", got)
	}
}

func TestNormaliseAddress(t *testing.T) {
	for raw, want := range map[string]string{
		"https://user:token@GitHub.com/Acme/Charts/tree/master/x": "github.com/acme/charts",
		"git+https://gitlab.com/group/project.git":                "gitlab.com/group/project",
		"https://www.example.com:8443/docs/":                      "example.com/docs",
		"example.com":                                             "example.com",
		"  ":                                                      "",
	} {
		if got := normaliseAddress(raw); got != want {
			t.Errorf("%q: got %q, want %q", raw, got, want)
		}
	}
}
