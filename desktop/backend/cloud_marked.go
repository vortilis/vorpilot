// cloud_marked.go — the entries the add-from-cloud wizard wrote into a file
// before (its vorpilot.io/discovery marker), as a write of the same cluster
// for the same identity into that file replaces them.
//
// A replace deletes the cluster's marked contexts, and its marked clusters
// and users unless something else still needs them: a cluster or user that a
// context other than the marked ones uses, in any file, stays — unless the
// new entry takes its name, in which case the new one stands in its place and
// that context keeps working. So a replace never leaves a context pointing at
// a cluster or user that is gone.
package backend

import (
	"slices"
	"sort"

	k8sruntime "k8s.io/apimachinery/pkg/runtime"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
)

// cloudMarkedNames are the names of one cluster's marked entries in a file.
// Usually one of each; a hand edit can leave more.
type cloudMarkedNames struct {
	clusters, users, contexts []string
	// shared are its clusters and users a context other than its own uses.
	shared map[string]bool
}

// first is the name the entries go by: the first context's, else the first cluster's.
func (m cloudMarkedNames) first() string {
	for _, names := range [][]string{m.contexts, m.clusters, m.users} {
		if len(names) > 0 {
			return names[0]
		}
	}
	return ""
}

// all are every name of them, contexts first.
func (m cloudMarkedNames) all() []string {
	return slices.Concat(m.contexts, m.clusters, m.users)
}

// replacedBy are the entries a new entry named name deletes, by kind: every
// context, and each cluster and user no other context uses or whose name the
// new entry takes.
func (m cloudMarkedNames) replacedBy(name string) map[string][]string {
	kept := func(names []string) []string {
		var out []string
		for _, n := range names {
			if !m.shared[n] || n == name {
				out = append(out, n)
			}
		}
		return out
	}
	return map[string][]string{kindContext: m.contexts, kindCluster: kept(m.clusters), kindUser: kept(m.users)}
}

// markedIn reads source's marked entries by cluster key, with the clusters
// and users of each that contexts other than its own use (in any file).
func (set *kubeconfigEditSet) markedIn(source *kubeconfigSource) map[string]cloudMarkedNames {
	marked := markedEntries(source.config)
	for key, m := range marked {
		m.shared = map[string]bool{}
		for _, c := range set.view.Contexts {
			if c.File == source.view.Path && slices.Contains(m.contexts, c.Name) {
				continue
			}
			if slices.Contains(m.clusters, c.Cluster) {
				m.shared[c.Cluster] = true
			}
			if slices.Contains(m.users, c.User) {
				m.shared[c.User] = true
			}
		}
		marked[key] = m
	}
	return marked
}

// markedEntries reads the wizard's marked entries of config by cluster key,
// names in order.
func markedEntries(config *clientcmdapi.Config) map[string]cloudMarkedNames {
	out := map[string]cloudMarkedNames{}
	if config == nil {
		return out
	}
	add := func(extensions map[string]k8sruntime.Object, name string, pick func(*cloudMarkedNames) *[]string) {
		if marker, ok := readCloudMarker(extensions); ok {
			key := cloudClusterKey(marker.Provider, marker.Identity, marker.Cluster)
			names := out[key]
			*pick(&names) = append(*pick(&names), name)
			out[key] = names
		}
	}
	for name, c := range config.Clusters {
		add(c.Extensions, name, func(m *cloudMarkedNames) *[]string { return &m.clusters })
	}
	for name, u := range config.AuthInfos {
		add(u.Extensions, name, func(m *cloudMarkedNames) *[]string { return &m.users })
	}
	for name, c := range config.Contexts {
		add(c.Extensions, name, func(m *cloudMarkedNames) *[]string { return &m.contexts })
	}
	for key, names := range out {
		sort.Strings(names.clusters)
		sort.Strings(names.users)
		sort.Strings(names.contexts)
		out[key] = names
	}
	return out
}
