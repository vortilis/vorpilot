// admin_area_boundary_test.go pins that the open core names none of an
// extension's admin pages (its Admins area: names, routes, the page
// component): a hint shown to an administrator names the Scout
// variable (the core's own setting) and links to where the deployment's
// settings are only through the extension (extensions/types.ts
// hubSettingsLink). The test fails if core code or its tests, comments
// included, name the pages or their route again.
package boundary

import (
	"regexp"
	"testing"
)

// adminAreaNames are the extension's admin area and its pages: their names
// (the tab title "Global variables" case-sensitively, so prose about global
// variables passes), their routes as quoted or templated paths and as quoted
// route names ('admin-agents' …), the page component.
var adminAreaNames = regexp.MustCompile(
	`((?i:\bAdmins? area\b)|\bGlobal variables\b|['"` + "`" + `]/admin(/[\w-]*)?['"` + "`" + `]|/admin/variables\b|` +
		"/admin/\\$\\{|" + `['"]admin-[a-z][\w-]*['"]|\bAdminAreaPage\b)`)

func TestCore_NamesNoAdminArea(t *testing.T) {
	var naming []string
	walkCoreSourcesAndTests(t, func(rel, content string) {
		for _, name := range adminAreaNames.FindAllString(content, -1) {
			naming = append(naming, rel+": "+name)
		}
	})
	if len(naming) > 0 {
		t.Errorf("core code naming an extension's admin page again: %v — the extension gives it (hubSettingsLink)", naming)
	}
}

// TestAdminAreaNames_Detects pins the detector: what it must catch and what
// it must leave alone (the core's own words for administrators and settings).
func TestAdminAreaNames_Detects(t *testing.T) {
	for _, text := range []string{
		`to="/admin/variables"`, "Admins area → Global variables", "// an admins area entry", "the Global variables tab",
		"path: '/admin'", "router.push(`/admin/visibility`)", `{ name: 'admin-variables' }`, "Admin area",
		"import AdminAreaPage from", "to: \"/admin/kubectl\"", "router.push(`/admin/${tab}`)", "{ name: 'admin-agents' }",
	} {
		if !adminAreaNames.MatchString(text) {
			t.Errorf("%q: not caught", text)
		}
	}
	for _, text := range []string{
		"useHubAdmin()", "ask your VorPilot admin", "hubSettingsLink", "/settings", "an administrator of the deployment",
		"SCOUT_ACCESS_SCOPE_MAX_CANDIDATES", "// avoid global variables here", "/c/admin-cluster/pods",
		"'/administration-guide'",
	} {
		if adminAreaNames.MatchString(text) {
			t.Errorf("%q: caught", text)
		}
	}
}
