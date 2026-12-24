// auth_rules_test.go — how the rules of a review become the entries of the
// permissions report: wildcard rules add their verbs to what they match, rules
// limited to objects by name stay beside the unlimited ones.
package service

import (
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

// rule: "group/resource[name,name] verb,verb"; the core group is empty.
func rule(t *testing.T, text string) *pbv1.ResourceRule {
	t.Helper()
	target, verbs, ok := strings.Cut(text, " ")
	group, resource, okTarget := strings.Cut(target, "/")
	if !ok || !okTarget {
		t.Fatalf("bad rule %q", text)
	}
	out := &pbv1.ResourceRule{ApiGroups: strings.Split(group, ","), Verbs: strings.Split(verbs, ",")}
	resource, names, limited := strings.Cut(strings.TrimSuffix(resource, "]"), "[")
	out.Resources = strings.Split(resource, ",")
	if limited {
		out.ResourceNames = strings.Split(names, ",")
	}
	return out
}

// ruleText is the reverse of rule, with sorted verbs.
func ruleText(rule *pbv1.ResourceRule) string {
	names := ""
	if len(rule.ResourceNames) > 0 {
		names = "[" + strings.Join(rule.ResourceNames, ",") + "]"
	}
	return strings.Join(rule.ApiGroups, ",") + "/" + strings.Join(rule.Resources, ",") + names + " " +
		strings.Join(slices.Sorted(slices.Values(rule.Verbs)), ",")
}

func TestResolveWildcardVerbs(t *testing.T) {
	for name, tc := range map[string]struct{ rules, want []string }{
		"no wildcards: nothing is mixed": {
			[]string{"/pods get", "apps/deployments list"},
			[]string{"/pods get", "apps/deployments list"},
		},
		"one resource from several rules": {
			[]string{"/pods get,list", "/pods get,watch"},
			[]string{"/pods get,list,watch"},
		},
		"a rule over groups and resources is taken apart": {
			[]string{"*/* get", "apps,batch/deployments,jobs patch"},
			[]string{"*/* get", "apps/deployments get,patch", "apps/jobs get,patch", "batch/deployments get,patch", "batch/jobs get,patch"},
		},
		"every wildcard level adds its verbs": {
			[]string{"*/* get", "apps/* list", "*/deployments watch", "apps/deployments delete", "/pods delete"},
			[]string{"/pods delete,get", "*/* get", "*/deployments watch", "apps/* list", "apps/deployments delete,get,list,watch"},
		},
		"all verbs over everything": {
			[]string{"*/* *", "apps/deployments patch"},
			[]string{"*/* *", "apps/deployments *"},
		},

		"a right to one object is not a right to all": {
			[]string{"/secrets[db] get,update"},
			[]string{"/secrets[db] get,update"},
		},
		"named and unlimited side by side: the named one has both": {
			[]string{"/secrets get", "/secrets[db] update"},
			[]string{"/secrets get", "/secrets[db] get,update"},
		},
		"named ones give the unlimited nothing, a named wildcard neither": {
			[]string{"/pods get", "*/*[x] delete", "/pods[x] patch"},
			[]string{"/pods get", "/pods[x] get,patch", "*/*[x] delete"},
		},
		"nothing beyond the same resource unlimited: dropped": {
			[]string{"/secrets get,list,update", "/secrets[db] update"},
			[]string{"/secrets get,list,update"},
		},
		"nothing beyond a wildcard: dropped, there is no unlimited entry to compare with": {
			[]string{"*/* *", "/configmaps[x] get"},
			[]string{"*/* *"},
		},
		"nothing beyond several rules together: dropped": {
			[]string{"/* get", "*/secrets list", "/secrets watch", "/secrets[db] get,list,watch"},
			[]string{"/* get", "/secrets get,list,watch", "*/secrets list"},
		},
		"the same names in any order are one entry, other names another": {
			[]string{"/secrets[b,a] get", "/secrets[a,b,a] update", "/secrets[a] delete"},
			[]string{"/secrets[a] delete", "/secrets[a,b] get,update"},
		},
		"a star among the names is a name": {
			[]string{"/secrets[*] get"},
			[]string{"/secrets[*] get"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			perms := &pbv1.PermissionSet{}
			for _, text := range tc.rules {
				perms.ResourceRules = append(perms.ResourceRules, rule(t, text))
			}
			resolveWildcardVerbs(perms)
			var got []string
			for _, resolved := range perms.ResourceRules {
				got = append(got, ruleText(resolved))
			}
			assert.Equal(t, tc.want, got, "the order is stable too")
		})
	}
}

// An empty name is no object, and not every object either.
func TestResolveWildcardVerbs_AnEmptyNameIsNotAll(t *testing.T) {
	named := &pbv1.ResourceRule{ApiGroups: []string{""}, Resources: []string{"secrets"}, Verbs: []string{"get"}, ResourceNames: []string{""}}
	for _, rules := range [][]*pbv1.ResourceRule{{named, rule(t, "/secrets list")}, {rule(t, "/secrets list"), named}} {
		perms := &pbv1.PermissionSet{ResourceRules: rules}
		resolveWildcardVerbs(perms)
		if assert.Len(t, perms.ResourceRules, 2) {
			assert.Equal(t, "/secrets list", ruleText(perms.ResourceRules[0]))
			assert.Equal(t, []string{""}, perms.ResourceRules[1].ResourceNames)
		}
	}
}

func TestResolveWildcardVerbs_NilAndEmpty(t *testing.T) {
	resolveWildcardVerbs(nil)
	perms := &pbv1.PermissionSet{}
	resolveWildcardVerbs(perms)
	assert.Empty(t, perms.ResourceRules)
}

func TestMergeVerbs(t *testing.T) {
	for name, tc := range map[string]struct{ a, b, want []string }{
		"without duplicates": {[]string{"get", "list"}, []string{"get", "watch"}, []string{"get", "list", "watch"}},
		"star in the first":  {[]string{"*"}, []string{"get", "list"}, []string{"*"}},
		"star in the second": {[]string{"get", "list"}, []string{"*"}, []string{"*"}},
		"both empty":         {nil, []string{}, []string{}},
		"one empty":          {[]string{"get"}, nil, []string{"get"}},
	} {
		assert.Equal(t, tc.want, mergeVerbs(tc.a, tc.b), name)
	}
}
