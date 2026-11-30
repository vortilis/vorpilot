// replica_affinity_boundary_test.go pins that the open core does not route
// calls to replicas. It runs one replica (Server CE, Envoy on round robin) or
// none (Desktop); which replica serves a cluster, and the header that pins a
// cluster's calls and exec sessions to one, are an extension's — its
// interceptors (extensions/types.ts transportInterceptors) run after the
// core's auth interceptor. The test fails if a moved file is re-created or if
// core production code, comments included, names the routing again.
package boundary

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

// removedAffinityFiles moved to an extension with the replica routing.
var removedAffinityFiles = []string{
	"frontend/src/services/adapters/grpcWeb-exec-affinity.ts",
	"frontend/src/services/adapters/__tests__/grpcWeb-exec-affinity.test.ts",
	"frontend/src/services/adapters/__tests__/grpcWeb-cluster-affinity.test.ts",
	"frontend/src/services/adapters/__tests__/grpcWeb-cluster-affinity-coverage.test.ts",
	"frontend/src/services/adapters/__tests__/clusterAffinityCoverage.ts",
}

// replicaAffinityNames are the routing header, the interceptor and the
// exec-session routing, in any of the forms they had — identifiers in any
// case style, file names and prose.
var replicaAffinityNames = regexp.MustCompile(
	`(?i)(\bx-cluster-id\b|\w*clusterAffinity\w*|\w*CLUSTER_AFFINITY\w*|\w*execSessionAffinity\b|\bexecAffinity\b|` +
		`\bCLUSTER_ID_PATHS\b|\bclusterIdOf\b|\b(cluster|exec)[-_ ]affinity\b)`)

func TestCore_HasNoReplicaAffinity(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range removedAffinityFiles {
		_, err := os.Stat(filepath.Join(root, path))
		switch {
		case err == nil:
			t.Errorf("%s exists in the core — replica routing is an extension's", path)
		case !errors.Is(err, fs.ErrNotExist):
			t.Errorf("%s: %v", path, err)
		}
	}
	var naming []string
	walkCoreSources(t, func(rel, content string) {
		for _, name := range replicaAffinityNames.FindAllString(content, -1) {
			naming = append(naming, rel+": "+name)
		}
	})
	if len(naming) > 0 {
		t.Errorf("core code naming the replica routing again: %v — it is an extension's interceptor", naming)
	}
}

// TestReplicaAffinityNames_Detects pins the detector: what it must catch and
// what it must leave alone (Kubernetes' own affinities in the resource views).
func TestReplicaAffinityNames_Detects(t *testing.T) {
	for _, text := range []string{
		"export const CLUSTER_AFFINITY_HEADER = 'x-cluster-id'", "createClusterAffinityInterceptor()",
		"new ExecSessionAffinity()", "this.execAffinity.clear()", "for (const path of CLUSTER_ID_PATHS)",
		"clusterAffinityKey(id)", "// the X-Cluster-Id hash picks", "import './grpcWeb-exec-affinity'",
		"// 3. Cluster affinity interceptor", "cluster_affinity_test",
	} {
		if !replicaAffinityNames.MatchString(text) {
			t.Errorf("%q: not caught", text)
		}
	}
	for _, text := range []string{
		"spec.affinity.nodeAffinity", "sessionAffinity: ClientIP", "parseNodeAffinity(spec)",
		"{ label: 'Session Affinity' }", "podAntiAffinity",
	} {
		if replicaAffinityNames.MatchString(text) {
			t.Errorf("%q: caught", text)
		}
	}
}
