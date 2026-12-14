// addondata_test.go: add-on versions parse and order by x.y.z then build; a
// version without its build is every build of it; compatibility is read from
// the lists, holes included; the version to move to runs on both minors; the
// embedded data loads and names exactly the add-ons the rules recognise.
package upgrade

import (
	"sort"
	"testing"

	"github.com/stretchr/testify/require"
)

func addonV(t *testing.T, text string) addonVersion {
	t.Helper()
	v, ok := parseAddonVersion(text)
	require.True(t, ok, text)
	return v
}

func TestParseAddonVersion(t *testing.T) {
	v := addonV(t, "v1.14.7-eksbuild.44")
	require.Equal(t, [3]int{1, 14, 7}, v.core)
	require.Equal(t, 44, v.build)
	require.Equal(t, 1, addonV(t, "v1.29.0-minimal-eksbuild.1").build)
	require.Zero(t, addonV(t, "v1.62.0").build)
	require.Zero(t, addonV(t, "v1.4.0-eksbuild.preview").build)
	require.Equal(t, [3]int{0, 1, 10}, addonV(t, "0.1.10").core)
	for _, bad := range []string{"", "latest", "v1.2", "sha256:abc"} {
		_, ok := parseAddonVersion(bad)
		require.False(t, ok, bad)
	}

	require.Negative(t, addonV(t, "v1.9.3-eksbuild.2").compare(addonV(t, "v1.11.1-eksbuild.1")), "numbers, not text")
	require.Negative(t, addonV(t, "v1.11.1-eksbuild.2").compare(addonV(t, "v1.11.1-eksbuild.10")))
	require.Zero(t, addonV(t, "v1.62.0").compare(addonV(t, "v1.62.0-eksbuild.1")), "a version without its build is every build")
	require.True(t, addonV(t, "v1.62.0-eksbuild.3").isBuildOf(addonV(t, "v1.62.0")))
	require.False(t, addonV(t, "v1.62.0-eksbuild.3").isBuildOf(addonV(t, "v1.62.0-eksbuild.1")))
}

func TestAddonCompatibility(t *testing.T) {
	data := testSupport(t).EKSAddons
	require.Equal(t, date("2026-11-20"), data.Date)
	coredns, ebs := data.Addon("coredns"), data.Addon("aws-ebs-csi-driver")
	require.Nil(t, data.Addon("nothing"))

	require.Equal(t, compatYes, coredns.compatibility(addonV(t, "v1.12.1-eksbuild.2"), minor("1.35")))
	require.Equal(t, compatOlder, coredns.compatibility(addonV(t, "v1.12.1-eksbuild.2"), minor("1.36")))
	require.Equal(t, compatOlder, coredns.compatibility(addonV(t, "v1.8.7-eksbuild.1"), minor("1.36")), "listed, not for 1.36")
	require.Equal(t, compatOlder, coredns.compatibility(addonV(t, "v1.8.0-eksbuild.1"), minor("1.36")), "not listed, older than the oldest")
	require.Equal(t, compatNewer, coredns.compatibility(addonV(t, "v1.15.0-eksbuild.1"), minor("1.36")))
	require.Equal(t, compatNewer, coredns.compatibility(addonV(t, "v1.13.1-eksbuild.1"), minor("1.32")), "listed only for newer minors")
	require.Equal(t, compatUnknown, coredns.compatibility(addonV(t, "v1.12.1-eksbuild.2"), minor("1.38")), "nothing for 1.38 yet")
	require.Equal(t, compatUnknown, coredns.compatibility(addonV(t, "v1.12.5-eksbuild.1"), minor("1.35")), "an unlisted x.y.z in range")
	require.Equal(t, compatYes, coredns.compatibility(addonV(t, "v1.12.1-eksbuild.9"), minor("1.35")), "an unlisted build: by its x.y.z")
	require.Equal(t, compatOlder, coredns.compatibility(addonV(t, "v1.12.1-eksbuild.9"), minor("1.36")))
	require.True(t, compatUnknown.runs())
	require.True(t, compatNewer.runs())
	require.False(t, compatOlder.runs())
	require.False(t, compatHole.runs())

	require.Equal(t, compatHole, ebs.compatibility(addonV(t, "v1.48.0-eksbuild.1"), minor("1.35")))
	require.Equal(t, compatYes, ebs.compatibility(addonV(t, "v1.48.0-eksbuild.2"), minor("1.35")))
	require.Equal(t, compatYes, ebs.compatibility(addonV(t, "v1.48.0"), minor("1.35")), "some build of it runs there")
	require.Equal(t, compatYes, ebs.compatibility(addonV(t, "v1.48.0-eksbuild.3"), minor("1.35")), "an unlisted build: some build of its x.y.z runs there")
	require.True(t, ebs.lists(addonV(t, "v1.48.0")))
	require.True(t, ebs.lists(addonV(t, "v1.48.0-eksbuild.3")), "by its x.y.z")
	require.False(t, ebs.listsBuild(addonV(t, "v1.48.0-eksbuild.3")))
	require.False(t, ebs.lists(addonV(t, "v1.49.0")))
	require.True(t, data.coversAny(minor("1.37")))
	require.False(t, data.coversAny(minor("1.38")))

	oldest, ok := coredns.oldest(minor("1.36"))
	require.True(t, ok)
	require.Equal(t, "v1.13.1-eksbuild.1", oldest.String())
	def, ok := coredns.defaultFor(minor("1.33"))
	require.True(t, ok)
	require.Equal(t, "v1.12.1-eksbuild.2", def.String())

	old := addonV(t, "v1.8.7-eksbuild.1")
	pick, ok := coredns.pick(minor("1.35"), minor("1.36"), old)
	require.True(t, ok)
	require.Equal(t, "v1.13.1-eksbuild.1", pick.String(), "1.36's default runs on 1.35 too")
	pick, ok = coredns.pick(minor("1.32"), minor("1.33"), old)
	require.True(t, ok)
	require.Equal(t, "v1.12.1-eksbuild.2", pick.String())
	_, ok = coredns.pick(minor("1.25"), minor("1.36"), old)
	require.False(t, ok, "nothing runs on both")
	_, ok = coredns.pick(minor("1.32"), minor("1.33"), addonV(t, "v1.13.1-eksbuild.1"))
	require.False(t, ok, "never older than what runs")
	after, ok := coredns.after(minor("1.36"), old)
	require.True(t, ok)
	require.Equal(t, "v1.13.1-eksbuild.1", after.String())
	_, ok = coredns.after(minor("1.36"), addonV(t, "v1.15.0-eksbuild.1"))
	require.False(t, ok)
}

func TestParseAddonData_Refuses(t *testing.T) {
	for _, bad := range []string{
		`{"date": "soon", "addons": {}}`,
		`{"date": "2026-12-01", "addons": {"x": {"versions": [{"version": "latest", "minors": ["1.30"]}]}}}`,
		`{"date": "2026-12-01", "addons": {"x": {"versions": [{"version": "v1.0.0", "minors": ["2.0"]}]}}}`,
		`{"date": "2026-12-01", "addons": {"x": {"defaults": {"1.30": "latest"}, "versions": []}}}`,
	} {
		_, err := parseAddonData([]byte(bad))
		require.Error(t, err, bad)
	}
}

// The embedded data loads, newest first, and names exactly the add-ons the
// rules recognise (scripts/upgrade-data ADDONS names the same).
func TestEmbeddedAddonDataMatchesTheRules(t *testing.T) {
	support, err := LoadSupport()
	require.NoError(t, err)
	data := support.EKSAddons
	require.NotNil(t, data)
	var rules, listed []string
	for _, rule := range componentRules {
		if !rule.thirdParty() {
			rules = append(rules, rule.addon)
		}
	}
	for name, addon := range data.addons {
		listed = append(listed, name)
		require.NotEmpty(t, addon.versions, name)
		for i := 1; i < len(addon.versions); i++ {
			require.GreaterOrEqual(t, addon.versions[i-1].version.compare(addon.versions[i].version), 0, "%s: newest first", name)
		}
	}
	sort.Strings(rules)
	sort.Strings(listed)
	require.Equal(t, rules, listed)
}
