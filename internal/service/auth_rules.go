// Package service - auth_rules.go
//
// The rules of a SelfSubjectRulesReview as the permissions report shows them:
// one entry per resource of an API group, with every verb that holds for it.
//
//   - A wildcard rule (*/*, group/*, */resource) adds its verbs to the entries
//     it matches; it also stays an entry of its own.
//   - A rule limited to objects by name (resourceNames) is an entry beside the
//     one for every object of the resource: merged into it, a right to one
//     Secret would read as a right to all. It gets the verbs of the unlimited
//     rules it falls under, gives them nothing, and is dropped where they
//     already grant all it has. Rules with different sets of names stay apart,
//     even where the sets overlap. "*" among the names is a name like any other,
//     as it is for the RBAC authorizer.
package service

import (
	"cmp"
	"maps"
	"slices"
	"strings"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

// permissionKey is one entry: a resource of an API group and, when limited, the
// names it is limited to, sorted and joined. limited is told apart from the
// names: a rule may name the empty string, which is no object and not all.
type permissionKey struct {
	group, resource string
	limited         bool
	names           string
}

const nameSeparator = "\x00" // in no object name

// resolveWildcardVerbs replaces perms' rules with the resolved entries, in a
// stable order.
func resolveWildcardVerbs(perms *pbv1.PermissionSet) {
	if perms == nil || len(perms.ResourceRules) == 0 {
		return
	}
	entries := splitRules(perms.ResourceRules)

	var limited []permissionKey
	for key, rule := range entries {
		switch {
		case key.limited:
			limited = append(limited, key)
		case key.group != "*" && key.resource != "*":
			rule.Verbs = mergeVerbs(rule.Verbs, entries.wildcardVerbs(key.group, key.resource))
		}
	}
	for _, key := range limited {
		entries.resolveLimited(key)
	}

	keys := slices.SortedFunc(maps.Keys(entries), comparePermissionKeys)
	rules := make([]*pbv1.ResourceRule, 0, len(keys))
	for _, key := range keys {
		rules = append(rules, entries[key])
	}
	perms.ResourceRules = rules
}

type ruleEntries map[permissionKey]*pbv1.ResourceRule

// wildcardVerbs are the verbs of the unlimited wildcard rules that match group
// and resource. Resolving never changes those entries.
func (entries ruleEntries) wildcardVerbs(group, resource string) []string {
	var verbs []string
	for _, key := range []permissionKey{
		{group: "*", resource: "*"}, {group: group, resource: "*"}, {group: "*", resource: resource},
	} {
		if rule := entries[key]; rule != nil {
			verbs = mergeVerbs(verbs, rule.Verbs)
		}
	}
	return verbs
}

// resolveLimited gives the entry limited to names the verbs of the unlimited
// rules it falls under, or drops it where they already grant all it has.
func (entries ruleEntries) resolveLimited(key permissionKey) {
	rule := entries[key]
	general := entries.wildcardVerbs(key.group, key.resource)
	if exact := entries[permissionKey{group: key.group, resource: key.resource}]; exact != nil {
		general = mergeVerbs(general, exact.Verbs)
	}
	if grantsAll(general, rule.Verbs) {
		delete(entries, key)
		return
	}
	rule.Verbs = mergeVerbs(rule.Verbs, general)
}

// comparePermissionKeys orders by group, then resource; every object of a
// resource comes before some of them.
func comparePermissionKeys(a, b permissionKey) int {
	if order := cmp.Or(strings.Compare(a.group, b.group), strings.Compare(a.resource, b.resource)); order != 0 {
		return order
	}
	if a.limited != b.limited {
		if b.limited {
			return -1
		}
		return 1
	}
	return strings.Compare(a.names, b.names)
}

// splitRules makes one entry per API group, resource and set of names, merging
// the verbs of the rules that share all three.
func splitRules(rules []*pbv1.ResourceRule) ruleEntries {
	entries := make(ruleEntries)
	for _, rule := range rules {
		names := slices.Compact(slices.Sorted(slices.Values(rule.ResourceNames)))
		joined := strings.Join(names, nameSeparator)
		for _, group := range rule.ApiGroups {
			for _, resource := range rule.Resources {
				key := permissionKey{group: group, resource: resource, limited: len(names) > 0, names: joined}
				if existing, ok := entries[key]; ok {
					existing.Verbs = mergeVerbs(existing.Verbs, rule.Verbs)
					continue
				}
				entries[key] = &pbv1.ResourceRule{
					Verbs: rule.Verbs, ApiGroups: []string{group}, Resources: []string{resource}, ResourceNames: names,
				}
			}
		}
	}
	return entries
}

// grantsAll reports whether general has every verb of verbs.
func grantsAll(general, verbs []string) bool {
	if slices.Contains(general, "*") {
		return true
	}
	return !slices.ContainsFunc(verbs, func(verb string) bool { return !slices.Contains(general, verb) })
}

// mergeVerbs combines two verb lists without duplicates; "*" stands for all.
func mergeVerbs(a, b []string) []string {
	if slices.Contains(a, "*") || slices.Contains(b, "*") {
		return []string{"*"}
	}
	merged := make([]string, 0, len(a)+len(b))
	for _, verbs := range [][]string{a, b} {
		for _, verb := range verbs {
			if !slices.Contains(merged, verb) {
				merged = append(merged, verb)
			}
		}
	}
	return merged
}
