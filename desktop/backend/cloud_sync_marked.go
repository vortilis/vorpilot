// cloud_sync_marked.go — the entries the add-from-cloud wizard wrote, as a
// sync sees them: one entity per cluster and identity (the key of its
// vorpilot.io/discovery marker), whatever the entries are named now, with a
// copy in each file that holds some of them.
//
// A copy is the file's marked contexts, clusters and users of the entity
// (cloud_marked.go) and the address and certificate authority its marked
// cluster names: what a sync compares with the cloud, and what its write
// checks again on the files as they are then — a copy changed in between is
// someone else's change, which the write leaves alone.
package backend

import "sort"

// cloudSyncEntity is one cluster the wizard wrote for one identity.
type cloudSyncEntity struct {
	key string // cloudClusterKey(marker.Provider, marker.Identity, marker.Cluster)
	// marker is the entity's marker, its marked cluster's when it has one.
	marker          cloudMarker
	markerOfCluster bool
	copies          []cloudSyncCopy
}

// cloudSyncCopy is the entity's entries in one file.
type cloudSyncCopy struct {
	file  string
	names cloudMarkedNames
	// server and ca are its marked cluster's (the first by name); "" and nil
	// when it has no marked cluster.
	server string
	ca     []byte
}

// contexts are the entity's marked contexts in every copy.
func (e *cloudSyncEntity) contexts() []string {
	var out []string
	for _, c := range e.copies {
		out = append(out, c.names.contexts...)
	}
	return out
}

// files are the files of the entity's copies, in their order.
func (e *cloudSyncEntity) files() []string {
	out := make([]string, len(e.copies))
	for i, c := range e.copies {
		out[i] = c.file
	}
	return out
}

// syncEntities reads the entities of the files of set, by key; keys lists
// them in the order the files first hold them.
func (set *kubeconfigEditSet) syncEntities() (map[string]*cloudSyncEntity, []string) {
	byKey := map[string]*cloudSyncEntity{}
	var keys []string
	for _, source := range set.sources {
		if source.config == nil {
			continue
		}
		markers := markersByKey(source)
		marked := set.markedIn(source)
		for _, key := range sortedKeys(marked) {
			names := marked[key]
			found := markers[key]
			entity := byKey[key]
			if entity == nil {
				entity = &cloudSyncEntity{key: key}
				byKey[key] = entity
				keys = append(keys, key)
			}
			if entity.marker.Cluster == "" || (found.fromCluster && !entity.markerOfCluster) {
				entity.marker, entity.markerOfCluster = found.marker, found.fromCluster
			}
			entity.copies = append(entity.copies, cloudSyncCopy{file: source.view.Path, names: names, server: found.server, ca: found.ca})
		}
	}
	return byKey, keys
}

// foundMarker is what a file says of one entity: its marker and its marked
// cluster's address and CA.
type foundMarker struct {
	marker      cloudMarker
	fromCluster bool
	server      string
	ca          []byte
}

// markersByKey reads source's markers by entity key: the first marked
// cluster's by name, else a context's or a user's.
func markersByKey(source *kubeconfigSource) map[string]foundMarker {
	out := map[string]foundMarker{}
	config := source.config
	for _, name := range sortedKeys(config.Clusters) {
		cluster := config.Clusters[name]
		if marker, ok := readCloudMarker(cluster.Extensions); ok {
			key := cloudClusterKey(marker.Provider, marker.Identity, marker.Cluster)
			if _, seen := out[key]; !seen {
				out[key] = foundMarker{marker: marker, fromCluster: true, server: cluster.Server, ca: cluster.CertificateAuthorityData}
			}
		}
	}
	others := map[string]cloudMarker{}
	for _, name := range sortedKeys(config.Contexts) {
		if marker, ok := readCloudMarker(config.Contexts[name].Extensions); ok {
			others[cloudClusterKey(marker.Provider, marker.Identity, marker.Cluster)] = marker
		}
	}
	for _, name := range sortedKeys(config.AuthInfos) {
		if marker, ok := readCloudMarker(config.AuthInfos[name].Extensions); ok {
			if key := cloudClusterKey(marker.Provider, marker.Identity, marker.Cluster); others[key].Cluster == "" {
				others[key] = marker
			}
		}
	}
	keys := make([]string, 0, len(others))
	for key := range others {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if _, seen := out[key]; !seen {
			out[key] = foundMarker{marker: others[key]}
		}
	}
	return out
}
