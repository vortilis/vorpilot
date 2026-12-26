// world_access_test.go — the check of the NetworkPolicies on whole graphs
// (world_test.go): whose the pods are, what is not certain, who is let in.
package matchers

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"vortilis.com/vorpilot/internal/core/netpolicy"
	"vortilis.com/vorpilot/internal/core/topology"
)

// yamlOf is a cluster of these objects, one a line.
func yamlOf(objects ...string) string { return strings.Join(objects, "\n---\n") }

func service(name, selector, ports string) string {
	return fmt.Sprintf(`{apiVersion: v1, kind: Service, metadata: {name: %s, namespace: ns}, spec: {selector: %s, ports: %s}}`, name, selector, ports)
}

func deployment(name, podLabels string) string {
	return fmt.Sprintf(`{apiVersion: apps/v1, kind: Deployment, metadata: {name: %s, namespace: ns}, spec: {selector: {matchLabels: %s}, template: {metadata: {labels: %s}, spec: {containers: []}}}}`, name, podLabels, podLabels)
}

// pod is one of an owner "apiVersion Kind name", or of none.
func pod(name, podLabels, owner string) string {
	owners := ""
	if parts := strings.Fields(owner); len(parts) == 3 {
		owners = fmt.Sprintf(`, ownerReferences: [{apiVersion: %s, kind: %s, name: %s}]`, parts[0], parts[1], parts[2])
	}
	return fmt.Sprintf(`{apiVersion: v1, kind: Pod, metadata: {name: %s, namespace: ns, labels: %s%s}, spec: {containers: []}, status: {phase: Running}}`, name, podLabels, owners)
}

func policy(name, spec string) string {
	return fmt.Sprintf(`{apiVersion: networking.k8s.io/v1, kind: NetworkPolicy, metadata: {name: %s, namespace: ns}, spec: %s}`, name, spec)
}

func claim(name string) string {
	return fmt.Sprintf(`{apiVersion: v1, kind: PersistentVolumeClaim, metadata: {name: %s, namespace: ns}, spec: {}}`, name)
}

const (
	port80   = `[{port: 80, targetPort: 8080}]`
	denyAll  = `{podSelector: {}, policyTypes: [Ingress]}`
	database = `{apiVersion: example.com/v1, kind: Database, metadata: {name: db, namespace: ns}, spec: {}}`
	ownedSet = `{apiVersion: apps/v1, kind: StatefulSet, metadata: {name: db, namespace: ns, ownerReferences: [{apiVersion: example.com/v1, kind: Database, name: db}]},
  spec: {selector: {matchLabels: {app: db}}, volumeClaimTemplates: [{metadata: {name: data}}], template: {metadata: {labels: {app: db}}, spec: {containers: []}}}}`
)

func TestAccess_PodsGoByTheirOwner(t *testing.T) {
	cron := yamlOf(
		service("web", `{app: web}`, port80),
		deployment("web", `{app: web, component: web}`), pod("web-1", `{app: web, component: web}`, "apps/v1 Deployment web"),
		`{apiVersion: batch/v1, kind: CronJob, metadata: {name: nightly, namespace: ns}, spec: {jobTemplate: {spec: {template: {metadata: {labels: {app: web, component: cron}}, spec: {containers: []}}}}}}`,
		pod("nightly-1", `{app: web, component: cron}`, "batch/v1 CronJob nightly"),
		policy("web-only", `{podSelector: {matchLabels: {component: web}}, policyTypes: [Ingress]}`),
	)
	for name, documents := range map[string]string{"running": cron, "finished": strings.Replace(cron,
		"batch/v1, kind: CronJob, name: nightly}]}, spec: {containers: []}, status: {phase: Running}",
		"batch/v1, kind: CronJob, name: nightly}]}, spec: {containers: []}, status: {phase: Succeeded}", 1)} {
		t.Run("a run of a CronJob, "+name, func(t *testing.T) {
			result := worldOf(t, documents).build(t, "services", "web", check)
			assert.True(t, edgeOf(t, result, "Service/ns/web->Deployment/ns/web:selects").Blocked)
			assert.Nil(t, edgeOf(t, result, "Service/ns/web->CronJob/ns/nightly:selects").Access, "the policy is not of it")
			assert.NotContains(t, edges(result), "NetworkPolicy/ns/web-only->CronJob/ns/nightly:isolates")
		})
	}

	result := worldOf(t, yamlOf(
		service("web", `{app: web}`, port80),
		deployment("web", `{app: web}`), pod("web-1", `{app: web}`, "apps/v1 Deployment web"),
		deployment("canary", `{app: web, track: canary}`), pod("canary-1", `{app: web, track: canary}`, "apps/v1 Deployment canary"),
		policy("canary-only", `{podSelector: {matchLabels: {track: canary}}, policyTypes: [Ingress]}`),
	)).build(t, "services", "web", check)
	assert.Nil(t, edgeOf(t, result, "Service/ns/web->Deployment/ns/web:selects").Access, "selectors overlap, pods do not")
	assert.True(t, edgeOf(t, result, "Service/ns/web->Deployment/ns/canary:selects").Blocked)
	assert.NotContains(t, edges(result), "NetworkPolicy/ns/canary-only->Deployment/ns/web:isolates")
}

func TestAccess_PodsNobodyRuns(t *testing.T) {
	lone := yamlOf(service("web", `{app: web}`, port80), pod("web-1", `{app: web}`, ""), policy("deny", denyAll))
	for resourceType, name := range map[string]string{"services": "web", "pods": "web-1"} {
		result := worldOf(t, lone).build(t, resourceType, name, check)
		assert.True(t, edgeOf(t, result, "Service/ns/web->Pod/ns/web-1:selects").Blocked, resourceType)
		assert.Contains(t, edges(result), "NetworkPolicy/ns/deny->Pod/ns/web-1:isolates", resourceType)
	}
	assert.Equal(t, []string{"NetworkPolicy/ns/deny->Pod/ns/web-1:isolates"},
		edges(worldOf(t, lone).build(t, "networkpolicies", "deny", func(o *topology.BuildOptions) { o.MaxDepth = 1 })))
}

// The owner of the pods may not be read: the Service has no line to a workload.
func TestAccess_WorkloadNotOnTheGraph(t *testing.T) {
	const slices = `{apiVersion: discovery.k8s.io/v1, kind: EndpointSlice, metadata: {name: web-x, namespace: ns, labels: {kubernetes.io/service-name: web}}, endpoints: []}`
	const route = `{apiVersion: networking.k8s.io/v1, kind: Ingress, metadata: {name: in, namespace: ns}, spec: {defaultBackend: {service: {name: web}}}}`
	documents := []string{
		service("web", `{app: web}`, port80), pod("web-1", `{app: web}`, "example.com/v1 Database db"), database, policy("deny", denyAll)}
	hidden := func(documents ...string) *world {
		w := worldOf(t, yamlOf(documents...))
		w.refused["example.com.databases/ns/db"] = "databases is forbidden"
		return w
	}

	result := hidden(append(documents, slices)...).build(t, "services", "web", check)
	assert.True(t, edgeOf(t, result, "Service/ns/web->EndpointSlice/ns/web-x:selects").Blocked, "on the line to its endpoints")
	assert.Equal(t, []topology.PartialError{{ResourceID: "Database/ns/db", Message: "databases is forbidden", Code: topology.ErrorForbidden}},
		result.Errors, "it is the owner that is not on the graph")

	result = hidden(append(documents, route)...).build(t, "ingresses", "in", check, func(o *topology.BuildOptions) { o.MaxDepth = 1 })
	assert.True(t, edgeOf(t, result, "Ingress/ns/in->Service/ns/web:routes").Blocked, "the graph ends at the Service")

	result = hidden(documents...).build(t, "services", "web", check)
	assert.Equal(t, []string{"Service web of namespace ns: policies limit it, but its pods are not on the graph"}, result.Graph.Policies.Failures)
}

func TestAccess_OtherPoliciesMayOpenIt(t *testing.T) {
	const served = "Service/ns/web->Deployment/ns/web:selects"
	for _, other := range []string{
		`{apiVersion: cilium.io/v2, kind: CiliumNetworkPolicy, metadata: {name: x, namespace: ns}}`,
		`{apiVersion: networking.k8s.aws/v1alpha1, kind: ClusterNetworkPolicy, metadata: {name: x}}`,
		`{apiVersion: projectcalico.org/v3, kind: GlobalNetworkPolicy, metadata: {name: x}}`,
	} {
		result := worldOf(t, yamlOf(guarded, other)).build(t, "deployments", "web", check)
		require.Len(t, result.Graph.Policies.Ignored, 1, other)
		closed := edgeOf(t, result, served)
		assert.False(t, closed.Blocked, "not certain")
		assert.Equal(t, topology.EdgeDashed, closed.Style)
		assert.Equal(t, netpolicy.Closed, closed.Access.State, "of the NetworkPolicies alone")
	}
}

func TestAccess_OwnedByAnOperator(t *testing.T) {
	result := worldOf(t, yamlOf(database, ownedSet, policy("deny", denyAll))).build(t, "statefulsets", "db", check)
	assert.Contains(t, edges(result), "NetworkPolicy/ns/deny->StatefulSet/ns/db:isolates", "its owner has no pods to show it at")
}

func TestAccess_Neighbours(t *testing.T) {
	documents := []string{
		service("web", `{app: web}`, `[{port: 80, targetPort: 8080}, {port: 9090}]`),
		deployment("web", `{app: web}`), pod("web-1", `{app: web}`, "apps/v1 Deployment web"),
		deployment("front", `{app: front}`), // no pods now
		deployment("batch", `{app: batch}`), pod("debug", `{app: front}`, ""), deployment("other", `{app: other}`),
		policy("allow", `{podSelector: {matchLabels: {app: web}}, ingress: [
  {from: [{podSelector: {matchLabels: {app: front}}}, {podSelector: {matchLabels: {app: web}}}, {podSelector: {}, namespaceSelector: {}}]},
  {ports: [{port: 9090}], from: [{namespaceSelector: {matchLabels: {kubernetes.io/metadata.name: ns}}, podSelector: {matchLabels: {app: batch}}}]},
  {ports: [{port: 9090}], from: [{namespaceSelector: {matchLabels: {kubernetes.io/metadata.name: far}}, podSelector: {matchLabels: {app: other}}}]}]}`),
	}
	result := worldOf(t, yamlOf(documents...)).build(t, "deployments", "web", check)
	allowed := slices.DeleteFunc(edges(result), func(id string) bool { return !strings.HasSuffix(id, ":allowed") })
	assert.Equal(t, []string{
		"Deployment/ns/batch->Service/ns/web:allowed", "Deployment/ns/front->Service/ns/web:allowed", "Pod/ns/debug->Service/ns/web:allowed",
	}, allowed, "neither its own workload nor those of another namespace")
	assert.Nil(t, edgeOf(t, result, "Deployment/ns/front->Service/ns/web:allowed").Access, "every port")
	assert.Equal(t, []netpolicy.PortAccess{{Port: "9090", State: netpolicy.Open}},
		edgeOf(t, result, "Deployment/ns/batch->Service/ns/web:allowed").Access.Ports)
	assert.Empty(t, result.Graph.Policies.Failures)

	everyone := worldOf(t, yamlOf(append(slices.Clone(documents[:7]), policy("ns", `{podSelector: {}, ingress: [{from: [{podSelector: {}}]}]}`))...)).
		build(t, "deployments", "web", check)
	assert.NotContains(t, strings.Join(edges(everyone), " "), ":allowed", "everyone in the namespace is named, not drawn")

	full := worldOf(t, yamlOf(documents...)).build(t, "deployments", "web", check, func(o *topology.BuildOptions) { o.MaxNodes = 3 })
	assert.True(t, full.Graph.Truncated)
	assert.Len(t, full.Graph.Nodes, 3)
}

func TestAccess_NeighboursOfAHeadlessService(t *testing.T) {
	const onNodes = `{apiVersion: apps/v1, kind: DaemonSet, metadata: {name: probe, namespace: ns}, spec: {selector: {matchLabels: {app: probe}}, template: {metadata: {labels: {app: probe}}, spec: {hostNetwork: true, containers: []}}}}`
	result := worldOf(t, yamlOf(
		`{apiVersion: v1, kind: Service, metadata: {name: db, namespace: ns}, spec: {clusterIP: None, selector: {app: db}}}`,
		deployment("db", `{app: db}`), deployment("front", `{app: front}`), deployment("batch", `{app: batch}`), onNodes,
		policy("allow", `{podSelector: {matchLabels: {app: db}}, ingress: [
  {from: [{podSelector: {matchLabels: {app: front}}}]},
  {ports: [{port: 9090}], from: [{podSelector: {matchLabels: {app: batch}}}, {podSelector: {matchLabels: {app: probe}}}]}]}`),
	)).build(t, "deployments", "db", check)
	assert.Nil(t, edgeOf(t, result, "Deployment/ns/front->Service/ns/db:allowed").Access, "any port")
	assert.Equal(t, []netpolicy.PortAccess{{Port: "9090", State: netpolicy.Open}},
		edgeOf(t, result, "Deployment/ns/batch->Service/ns/db:allowed").Access.Ports)
	assert.NotContains(t, strings.Join(edges(result), " "), "DaemonSet", "in the node's network its labels do not count")
}

func TestAccess_LeadsNowhere(t *testing.T) {
	result := worldOf(t, yamlOf(service("web", `{app: web}`, `[{port: 80, targetPort: gone}]`), deployment("web", `{app: web}`), policy("deny", denyAll))).
		build(t, "deployments", "web", check)
	line := edgeOf(t, result, "Service/ns/web->Deployment/ns/web:selects")
	assert.Equal(t, netpolicy.NoPort, line.Access.State)
	assert.False(t, line.Blocked, "not by a policy")
}

func TestAccess_ExternalName(t *testing.T) {
	result := worldOf(t, strings.Replace(guarded, "spec: {selector: {app: web}, ports",
		"spec: {type: ExternalName, externalName: example.com, selector: {app: web}, ports", 1)).build(t, "deployments", "web", check)
	assert.Nil(t, edgeOf(t, result, "Service/ns/web->Deployment/ns/web:selects").Access, "it is a name, its traffic goes elsewhere")
}

func TestTruncated(t *testing.T) {
	objects := []string{`{apiVersion: gateway.networking.k8s.io/v1, kind: Gateway, metadata: {name: gw, namespace: ns}}`}
	for i := range 12 {
		objects = append(objects, fmt.Sprintf(`{apiVersion: gateway.networking.k8s.io/v1, kind: HTTPRoute, metadata: {name: r%d, namespace: ns}, spec: {parentRefs: [{name: gw}]}}`, i))
	}
	limit := func(nodes int) func(*topology.BuildOptions) {
		return func(o *topology.BuildOptions) { o.MaxNodes = nodes }
	}
	assert.True(t, worldOf(t, yamlOf(objects...)).build(t, topology.GatewayAPIGroup+".gateways", "gw", limit(10)).Graph.Truncated)
	assert.False(t, worldOf(t, yamlOf(objects...)).build(t, topology.GatewayAPIGroup+".gateways", "gw", limit(20)).Graph.Truncated)
}

func TestClaimsOfABigStatefulSet(t *testing.T) {
	objects := []string{ownedSet, service("db", `{app: db}`, port80)}
	for i := range 60 {
		objects = append(objects, claim(fmt.Sprintf("data-db-%d", i)))
	}
	result := worldOf(t, yamlOf(objects...)).build(t, "statefulsets", "db", func(o *topology.BuildOptions) { o.MaxNodes = 30; o.MaxDepth = 1 })
	assert.True(t, result.Graph.HasNode("Service/ns/db"), "not pushed out by the claims")
	assert.True(t, result.Graph.HasNode("PersistentVolumeClaim/ns/data-db-19"))
	assert.False(t, result.Graph.HasNode("PersistentVolumeClaim/ns/data-db-20"))
	assert.Equal(t, "60, the first 20 shown", result.Graph.Nodes["StatefulSet/ns/db"].Summary["claims"])
}

func TestClaimUsers(t *testing.T) {
	depth1 := func(o *topology.BuildOptions) { o.MaxDepth = 1 }
	w := worldOf(t, yamlOf(database, ownedSet, claim("data-db-0"),
		strings.Replace(pod("db-0", `{app: db}`, "apps/v1 StatefulSet db"), "containers: []", "volumes: [{persistentVolumeClaim: {claimName: data-db-0}}]", 1)))
	assert.Equal(t, []string{"StatefulSet/ns/db->PersistentVolumeClaim/ns/data-db-0:uses-storage"},
		edges(w.build(t, "persistentvolumeclaims", "data-db-0", depth1)), "not from its owner too")
	assert.NotContains(t, w.lists, "pods/ns", "all pods of the namespace are read only when nothing else tells")

	w = worldOf(t, volumes)
	w.refused["postgresql.cnpg.io.clusters/ns/pg"] = "clusters is forbidden"
	result := w.build(t, "persistentvolumeclaims", "pg-1", depth1)
	require.Len(t, result.Errors, 1, "not taken for unused")
	assert.Equal(t, topology.ErrorForbidden, result.Errors[0].Code)
}

func TestIncludePods(t *testing.T) {
	documents := yamlOf(deployment("web", `{app: web}`), service("web", `{app: web}`, port80),
		`{apiVersion: apps/v1, kind: ReplicaSet, metadata: {name: web-a, namespace: ns, ownerReferences: [{apiVersion: apps/v1, kind: Deployment, name: web}]}, spec: {}}`,
		pod("web-1", `{app: web}`, "apps/v1 ReplicaSet web-a"), pod("web-2", `{app: web}`, "apps/v1 ReplicaSet web-a"),
		pod("alien", `{app: web}`, "batch/v1 Job x"))
	assert.Equal(t, []string{"Service/ns/web->Deployment/ns/web:selects"}, slices.DeleteFunc(
		edges(worldOf(t, documents).build(t, "deployments", "web")), func(id string) bool { return strings.Contains(id, "alien") }))
	assert.Equal(t, []string{
		"Deployment/ns/web->Pod/ns/web-1:owns", "Deployment/ns/web->Pod/ns/web-2:owns", "Service/ns/web->Deployment/ns/web:selects",
	}, slices.DeleteFunc(edges(worldOf(t, documents).build(t, "deployments", "web", func(o *topology.BuildOptions) { o.IncludePods = true })),
		func(id string) bool { return strings.Contains(id, "alien") }))
}

func withPods(o *topology.BuildOptions) { o.IncludePods = true }

// A CronJob has no selector: its pods are found by its Jobs, not among all pods
// of the namespace.
func TestIncludePods_OfCronJobs(t *testing.T) {
	objects := []string{`{apiVersion: v1, kind: ConfigMap, metadata: {name: env, namespace: ns}}`, pod("alien", `{app: x}`, "")}
	var want []string
	for i := range 3 {
		objects = append(objects,
			fmt.Sprintf(`{apiVersion: batch/v1, kind: CronJob, metadata: {name: c%d, namespace: ns}, spec: {jobTemplate: {spec: {template: {spec: {containers: [{envFrom: [{configMapRef: {name: env}}]}]}}}}}}`, i),
			fmt.Sprintf(`{apiVersion: batch/v1, kind: Job, metadata: {name: c%d-1, namespace: ns, ownerReferences: [{apiVersion: batch/v1, kind: CronJob, name: c%d}]}, spec: {selector: {matchLabels: {job: c%d-1}}}}`, i, i, i),
			pod(fmt.Sprintf("c%d-1-x", i), fmt.Sprintf(`{job: c%d-1}`, i), fmt.Sprintf("batch/v1 Job c%d-1", i)))
		want = append(want, fmt.Sprintf("CronJob/ns/c%d->Pod/ns/c%d-1-x:owns", i, i))
	}
	w := worldOf(t, yamlOf(objects...))
	owned := slices.DeleteFunc(edges(w.build(t, "configmaps", "env", withPods)), func(id string) bool { return !strings.HasSuffix(id, ":owns") })
	assert.Equal(t, want, owned)
	assert.Zero(t, w.allPods)
}

func TestIncludePods_AtTheNearestOwner(t *testing.T) {
	const template = `template: {spec: {containers: [{envFrom: [{configMapRef: {name: env}}]}]}}`
	owned := edges(worldOf(t, yamlOf(`{apiVersion: v1, kind: ConfigMap, metadata: {name: env, namespace: ns}}`,
		`{apiVersion: batch/v1, kind: CronJob, metadata: {name: c, namespace: ns}, spec: {jobTemplate: {spec: {`+template+`}}}}`,
		`{apiVersion: batch/v1, kind: Job, metadata: {name: c-1, namespace: ns, ownerReferences: [{apiVersion: batch/v1, kind: CronJob, name: c}]}, spec: {selector: {matchLabels: {job: c-1}}, `+template+`}}`,
		pod("c-1-x", `{job: c-1}`, "batch/v1 Job c-1"))).build(t, "configmaps", "env", withPods))
	assert.Equal(t, []string{"CronJob/ns/c->Job/ns/c-1:owns", "Job/ns/c-1->Pod/ns/c-1-x:owns"},
		slices.DeleteFunc(owned, func(id string) bool { return !strings.HasSuffix(id, ":owns") }))
}

// The plural of an operator's kind is the cluster's to tell.
func TestOwnerWithAPluralOfItsOwn(t *testing.T) {
	result := worldOf(t, yamlOf(
		`{apiVersion: elasticsearch.k8s.elastic.co/v1, kind: Elasticsearch, metadata: {name: es, namespace: ns}}`,
		strings.Replace(strings.Replace(ownedSet, "example.com/v1", "elasticsearch.k8s.elastic.co/v1", 1), "kind: Database, name: db", "kind: Elasticsearch, name: es", 1),
	)).build(t, "statefulsets", "db")
	assert.Contains(t, edges(result), "Elasticsearch/ns/es->StatefulSet/ns/db:owns")
	for _, err := range result.Errors {
		assert.NotContains(t, err.ResourceID, "Elasticsearch")
	}
}

func TestIncludePods_ByExpressions(t *testing.T) {
	w := worldOf(t, yamlOf(`{apiVersion: apps/v1, kind: Deployment, metadata: {name: web, namespace: ns}, spec: {selector: {matchExpressions: [{key: app, operator: In, values: [web]}]}, template: {metadata: {labels: {app: web}}, spec: {containers: []}}}}`,
		pod("web-1", `{app: web}`, "apps/v1 Deployment web")))
	assert.Equal(t, []string{"Deployment/ns/web->Pod/ns/web-1:owns"}, edges(w.build(t, "deployments", "web", withPods)))
	assert.Zero(t, w.allPods)
}

// What is named is what is not on the graph, not what it was looked for from.
func TestErrorsNameWhatIsMissing(t *testing.T) {
	web := strings.Replace(deployment("web", `{app: web}`), "namespace: ns}",
		"namespace: ns, ownerReferences: [{apiVersion: example.com/v1, kind: Database, name: db}]}", 1)
	cluster := yamlOf(service("web", `{app: web}`, port80), web, database, pod("web-1", `{app: web}`, "apps/v1 ReplicaSet web-a"),
		`{apiVersion: apps/v1, kind: ReplicaSet, metadata: {name: web-a, namespace: ns, ownerReferences: [{apiVersion: apps/v1, kind: Deployment, name: web}]}, spec: {}}`,
		`{apiVersion: v1, kind: ServiceAccount, metadata: {name: default, namespace: ns}}`, policy("deny", denyAll))
	for name, tc := range map[string]struct{ refused, resourceType, root, want string }{
		"the owner of a workload":    {"example.com.databases/ns/db", "services", "web", "Database/ns/db"},
		"the ReplicaSet of the pods": {"replicasets/ns/web-a", "deployments", "web", "ReplicaSet/ns/web-a"},
		"the pods of a policy":       {"pods/ns", "networkpolicies", "deny", "pods/ns"},
		"the secrets":                {"secrets/ns", "serviceaccounts", "default", "secrets/ns"},
	} {
		t.Run(name, func(t *testing.T) {
			w := worldOf(t, cluster)
			w.refused[tc.refused] = "forbidden"
			errors := w.build(t, tc.resourceType, tc.root, withPods, func(o *topology.BuildOptions) { o.MaxDepth = 1 }).Errors
			assert.Equal(t, []topology.PartialError{{ResourceID: tc.want, Message: "forbidden", Code: topology.ErrorForbidden}}, errors)
		})
	}
}

func TestMissingReferences(t *testing.T) {
	result := worldOf(t, `{apiVersion: apps/v1, kind: Deployment, metadata: {name: web, namespace: ns}, spec: {template: {spec: {
  serviceAccountName: web, imagePullSecrets: [{name: registry}],
  containers: [{envFrom: [{configMapRef: {name: extra, optional: true}}, {configMapRef: {name: both, optional: true}}],
    env: [{valueFrom: {secretKeyRef: {name: token, key: a, optional: true}}}, {valueFrom: {configMapKeyRef: {name: both, key: a}}}]}],
  volumes: [{configMap: {name: rules, optional: true}}, {secret: {secretName: cert}}, {projected: {sources: [{secret: {name: maybe, optional: true}}]}}]}}}}`).
		build(t, "deployments", "web")
	var missing []string
	for _, err := range result.Errors {
		assert.Equal(t, topology.ErrorNotFound, err.Code)
		missing = append(missing, err.ResourceID)
	}
	assert.ElementsMatch(t, []string{"ConfigMap/ns/both", "Secret/ns/cert", "Secret/ns/registry", "ServiceAccount/ns/web"}, missing,
		"what the pod runs without is not missing")
}

func TestReadsNothingTwice(t *testing.T) {
	w := worldOf(t, yamlOf(routes, policy("deny", denyAll)))
	w.build(t, "deployments", "web", check)
	seen := map[string]int{}
	for _, list := range w.lists {
		if !strings.HasPrefix(list, "pods/") { // by selector
			seen[list]++
		}
	}
	for list, times := range seen {
		assert.Equal(t, 1, times, list)
	}
}

func TestRouteOfAWorkload(t *testing.T) {
	result := worldOf(t, routes).build(t, "deployments", "web")
	assert.Contains(t, edges(result), "Gateway/ns/gw->HTTPRoute/ns/web:routes", "a route alone says little")
	assert.Contains(t, edges(result), "ListenerSet/ns/set->TLSRoute/ns/tls:routes")

	mesh := worldOf(t, yamlOf(service("web", `{app: web}`, port80), service("web-v2", `{app: v2}`, port80),
		`{apiVersion: gateway.networking.k8s.io/v1, kind: HTTPRoute, metadata: {name: split, namespace: ns}, spec: {parentRefs: [{group: "", kind: Service, name: web}], rules: [{backendRefs: [{name: web-v2}]}]}}`))
	assert.Equal(t, []string{"HTTPRoute/ns/split->Service/ns/web-v2:routes", "Service/ns/web->HTTPRoute/ns/split:routes"},
		edges(mesh.build(t, "services", "web")), "in a mesh, from the Service it is attached to")
}

func TestRouteStatus(t *testing.T) {
	accepted := `{type: Accepted, status: "True"}, {type: ResolvedRefs, status: "True"}`
	route := func(parents, status string) *topology.Node {
		result := worldOf(t, fmt.Sprintf(`{apiVersion: gateway.networking.k8s.io/v1, kind: HTTPRoute, metadata: {name: web, namespace: ns}, spec: {parentRefs: %s}, status: {parents: %s}}`,
			parents, status)).build(t, topology.GatewayAPIGroup+".httproutes", "web")
		return result.Graph.Nodes["HTTPRoute/ns/web"]
	}
	for name, tc := range map[string]struct {
		parents, status string
		want            topology.NodeStatus
		problem         string
	}{
		"accepted": {`[{name: gw}]`, `[{parentRef: {group: gateway.networking.k8s.io, kind: Gateway, name: gw}, conditions: [` + accepted + `]}]`, topology.StatusHealthy, ""},
		"by one of two": {`[{name: gw}, {name: gw2, namespace: far}]`, `[{parentRef: {name: gw}, conditions: [` + accepted + `]}]`,
			topology.StatusWarning, "No controller has accepted it for Gateway/gw2"},
		"some rules dropped": {`[{name: gw}]`, `[{parentRef: {name: gw}, conditions: [` + accepted + `, {type: PartiallyInvalid, status: "True", reason: UnsupportedValue}]}]`,
			topology.StatusWarning, "Some of its rules are not used: UnsupportedValue"},
	} {
		t.Run(name, func(t *testing.T) {
			node := route(tc.parents, tc.status)
			assert.Equal(t, tc.want, node.Status)
			assert.Equal(t, tc.problem, node.Summary["problem"])
		})
	}
	assert.Equal(t, "XListenerSet/set", route(`[{group: gateway.networking.x-k8s.io, kind: XListenerSet, name: set}]`, `[]`).Summary["otherParents"])
}
