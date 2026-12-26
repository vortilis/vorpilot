// world_test.go — whole graphs, built by the builder and every matcher over a
// cluster given as YAML: Gateway API, volumes, NetworkPolicies.
package matchers

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/labels"
	"sigs.k8s.io/yaml"

	"vortilis.com/vorpilot/internal/core/netpolicy"
	"vortilis.com/vorpilot/internal/core/topology"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// world is a cluster: Scout's own parsing and kind mapping over objects at hand.
type world struct {
	*topology.ResourceCrawler
	objects []*unstructured.Unstructured
	absent  []string          // types the cluster does not have
	refused map[string]string // "type/namespace", and "/name" for one object → the error
	lists   []string          // what was listed, "type/namespace"
	allPods int               // lists of all pods of a namespace
}

func worldOf(t *testing.T, documents string) *world {
	t.Helper()
	w := &world{ResourceCrawler: topology.NewResourceCrawler(nil, "c", nil), refused: map[string]string{}}
	for _, document := range strings.Split(documents, "\n---\n") {
		object := &unstructured.Unstructured{}
		require.NoError(t, yaml.Unmarshal([]byte(document), &object.Object))
		w.objects = append(w.objects, object)
	}
	return w
}

func (w *world) node(object *unstructured.Unstructured) *topology.Node {
	kind, version := object.GetKind(), object.GroupVersionKind()
	return &topology.Node{
		ID: topology.MakeNodeID(kind, object.GetNamespace(), object.GetName()), Kind: kind, Name: object.GetName(),
		Namespace: object.GetNamespace(), APIGroup: version.Group, APIVersion: version.Version,
		Group: topology.NodeGroupOf(kind), Summary: map[string]string{}, Object: object.Object,
	}
}

// plurals are those that cannot be told from the kind.
var plurals = map[string]string{"Elasticsearch": "elasticsearches"}

func (w *world) ResourceTypeOf(_ context.Context, group, kind string) (string, error) {
	for _, object := range w.objects {
		if version := object.GroupVersionKind(); version.Group == group && version.Kind == kind {
			plural := cmp.Or(plurals[kind], w.KindToResourceType(kind))
			return group + "." + strings.TrimPrefix(plural, group+"."), nil
		}
	}
	return "", fmt.Errorf("no %s in %s", kind, group)
}

func (w *world) is(object *unstructured.Unstructured, resourceType string) bool {
	plain := cmp.Or(plurals[object.GetKind()], w.KindToResourceType(object.GetKind()))
	return resourceType == plain || resourceType == object.GroupVersionKind().Group+"."+plain
}

func (w *world) Serves(_ context.Context, resourceType string) bool {
	return !slices.Contains(w.absent, resourceType) && slices.ContainsFunc(w.objects,
		func(object *unstructured.Unstructured) bool { return w.is(object, resourceType) })
}

func (w *world) HasAny(ctx context.Context, resourceType string) (bool, error) {
	nodes, err := w.ListResources(ctx, resourceType, "", "")
	return len(nodes) > 0, err
}

func (w *world) GetResource(_ context.Context, resourceType, namespace, name string) (*topology.Node, error) {
	if refusal := w.refused[resourceType+"/"+namespace+"/"+name]; refusal != "" {
		return nil, fmt.Errorf("%s", refusal)
	}
	for _, object := range w.objects {
		if w.is(object, resourceType) && object.GetName() == name && (object.GetNamespace() == namespace || object.GetNamespace() == "") {
			return w.node(object), nil
		}
	}
	return nil, fmt.Errorf("%s %s/%s not found", resourceType, namespace, name)
}

func (w *world) ListResources(_ context.Context, resourceType, namespace, selector string) ([]*topology.Node, error) {
	w.lists = append(w.lists, resourceType+"/"+namespace)
	if resourceType == "pods" && selector == "" {
		w.allPods++
	}
	if refusal := w.refused[resourceType+"/"+namespace]; refusal != "" {
		return nil, fmt.Errorf("%s", refusal)
	}
	wanted, err := labels.Parse(selector)
	if err != nil {
		return nil, err
	}
	var nodes []*topology.Node
	for _, object := range w.objects {
		if w.is(object, resourceType) && (namespace == "" || object.GetNamespace() == namespace) && wanted.Matches(labels.Set(object.GetLabels())) {
			nodes = append(nodes, w.node(object))
		}
	}
	return nodes, nil
}

func (w *world) build(t *testing.T, resourceType, name string, change ...func(*topology.BuildOptions)) *topology.BuildResult {
	t.Helper()
	logger, err := logpkg.New(&logpkg.Config{Level: logpkg.LevelError, Format: "text", Output: "stderr", Component: "test"})
	require.NoError(t, err)
	opts := topology.DefaultBuildOptions()
	opts.IncludeRBAC = false
	opts.MaxConcurrent = 1 // the world keeps no lock
	for _, set := range change {
		set(&opts)
	}
	result, err := topology.NewTopologyBuilder(w, NewDefaultRegistry(), logger, 1).BuildGraph(context.Background(), resourceType, "ns", name, opts)
	require.NoError(t, err)
	return result
}

// edges are the relations of a graph as text, those to service accounts aside.
func edges(result *topology.BuildResult) []string {
	var out []string
	for _, edge := range result.Graph.Edges {
		if edge.Relation != topology.RelationUsesIdentity {
			out = append(out, edge.ID)
		}
	}
	slices.Sort(out)
	return out
}

const routes = `
{apiVersion: gateway.networking.k8s.io/v1, kind: GatewayClass, metadata: {name: eg}, status: {conditions: [{type: Accepted, status: "True"}]}}
---
{apiVersion: gateway.networking.k8s.io/v1, kind: Gateway, metadata: {name: gw, namespace: ns}, spec: {gatewayClassName: eg,
  allowedListeners: {namespaces: {from: Same}},
  listeners: [{name: a, tls: {certificateRefs: [{name: cert}, {name: cert}, {group: other.io, kind: Cert, name: x}]}, allowedRoutes: {namespaces: {from: All}}}]},
  status: {addresses: [{value: 10.0.0.1}], conditions: [{type: Programmed, status: "True"}]}}
---
{apiVersion: v1, kind: ServiceAccount, metadata: {name: default, namespace: ns}}
---
{apiVersion: v1, kind: Secret, metadata: {name: cert, namespace: ns}}
---
{apiVersion: gateway.networking.k8s.io/v1, kind: ListenerSet, metadata: {name: set, namespace: ns}, spec: {parentRef: {name: gw}, listeners: [{name: b}]}}
---
{apiVersion: gateway.networking.k8s.io/v1, kind: HTTPRoute, metadata: {name: web, namespace: ns}, spec: {hostnames: [a.example, b.example],
  parentRefs: [{name: gw, sectionName: a}, {name: gw, sectionName: c}],
  rules: [{backendRefs: [{name: web, port: 80}, {group: gateway.envoyproxy.io, kind: Backend, name: ext}],
    filters: [{type: RequestMirror, requestMirror: {backendRef: {name: shadow}}}]}]},
  status: {parents: [{conditions: [{type: Accepted, status: "True"}, {type: ResolvedRefs, status: "False", reason: BackendNotFound}]}]}}
---
{apiVersion: gateway.networking.k8s.io/v1, kind: GRPCRoute, metadata: {name: api, namespace: other}, spec: {
  parentRefs: [{name: gw, namespace: ns}], rules: [{backendRefs: [{name: web, namespace: ns}]}]}}
---
{apiVersion: gateway.networking.k8s.io/v1, kind: TLSRoute, metadata: {name: tls, namespace: ns}, spec: {
  parentRefs: [{kind: ListenerSet, name: set}], rules: [{backendRefs: [{name: web}]}]}}
---
{apiVersion: gateway.networking.k8s.io/v1, kind: HTTPRoute, metadata: {name: elsewhere, namespace: ns}, spec: {parentRefs: [{name: gw, namespace: other}]}}
---
{apiVersion: gateway.networking.k8s.io/v1, kind: ReferenceGrant, metadata: {name: grant, namespace: ns}, spec: {
  from: [{group: gateway.networking.k8s.io, kind: GRPCRoute, namespace: other}], to: [{group: "", kind: Service}]}}
---
{apiVersion: v1, kind: Service, metadata: {name: web, namespace: ns}, spec: {selector: {app: web}, ports: [{port: 80}]}}
---
{apiVersion: v1, kind: Service, metadata: {name: shadow, namespace: ns}, spec: {ports: [{port: 80}]}}
---
{apiVersion: networking.k8s.io/v1, kind: Ingress, metadata: {name: in, namespace: ns}, spec: {defaultBackend: {service: {name: web}}}}
---
{apiVersion: apps/v1, kind: Deployment, metadata: {name: web, namespace: ns}, spec: {selector: {matchLabels: {app: web}}, template: {metadata: {labels: {app: web}}, spec: {containers: []}}}}`

func TestGatewayAPI(t *testing.T) {
	const group = topology.GatewayAPIGroup + "."
	for name, tc := range map[string]struct {
		resourceType, name string
		want               []string
	}{
		"from a gateway": {group + "gateways", "gw", []string{
			"Gateway/ns/gw->GRPCRoute/other/api:routes", "Gateway/ns/gw->GatewayClass//eg:uses-config",
			"Gateway/ns/gw->HTTPRoute/ns/web:routes", "Gateway/ns/gw->ListenerSet/ns/set:routes",
			"Gateway/ns/gw->Secret/ns/cert:uses-config", "GRPCRoute/other/api->Service/ns/web:routes",
			"HTTPRoute/ns/web->Service/ns/shadow:routes", "HTTPRoute/ns/web->Service/ns/web:routes",
			"ListenerSet/ns/set->TLSRoute/ns/tls:routes",
		}},
		"from its class": {group + "gatewayclasses", "eg", []string{
			"Gateway/ns/gw->GatewayClass//eg:uses-config", "Gateway/ns/gw->Secret/ns/cert:uses-config",
		}},
		"from a listener set": {group + "listenersets", "set", []string{
			"Gateway/ns/gw->GatewayClass//eg:uses-config", "Gateway/ns/gw->ListenerSet/ns/set:routes",
			"Gateway/ns/gw->Secret/ns/cert:uses-config",
			"ListenerSet/ns/set->TLSRoute/ns/tls:routes", "TLSRoute/ns/tls->Service/ns/web:routes",
		}},
		"from the workload": {"deployments", "web", []string{
			"GRPCRoute/other/api->Service/ns/web:routes", "HTTPRoute/ns/web->Service/ns/web:routes",
			"Ingress/ns/in->Service/ns/web:routes", "Service/ns/web->Deployment/ns/web:selects",
			"TLSRoute/ns/tls->Service/ns/web:routes",
			// The graph ends at the routes, and what they are attached to comes with them
			"Gateway/ns/gw->GRPCRoute/other/api:routes", "Gateway/ns/gw->HTTPRoute/ns/web:routes",
			"ListenerSet/ns/set->TLSRoute/ns/tls:routes",
		}},
	} {
		t.Run(name, func(t *testing.T) {
			slices.Sort(tc.want)
			result := worldOf(t, routes).build(t, tc.resourceType, tc.name)
			assert.Equal(t, tc.want, edges(result))
			assert.Empty(t, result.Errors)
		})
	}

	nodes := worldOf(t, routes).build(t, group+"gateways", "gw").Graph.Nodes
	assert.Equal(t, map[string]string{
		"problem": "Some references do not resolve: BackendNotFound", "hostnames": "a.example, b.example", "otherBackends": "Backend/ext",
	}, nodes["HTTPRoute/ns/web"].Summary)
	assert.Equal(t, topology.StatusError, nodes["HTTPRoute/ns/web"].Status)
	assert.Equal(t, topology.StatusHealthy, nodes["Gateway/ns/gw"].Status)
	assert.Equal(t, map[string]string{"address": "10.0.0.1"}, nodes["Gateway/ns/gw"].Summary)
	assert.Equal(t, topology.StatusWarning, nodes["GRPCRoute/other/api"].Status, "nobody has accepted it")

	istio := &topology.Node{Kind: "Gateway", APIGroup: "networking.istio.io", Summary: map[string]string{}}
	result, err := NewGatewayMatcher().Match(context.Background(), istio, worldOf(t, routes), topology.DefaultBuildOptions())
	require.NoError(t, err)
	assert.Equal(t, &topology.MatchResult{}, result, "another thing by the same kind")
	assert.Empty(t, istio.Summary)
}

func TestGatewayAPI_NotThere(t *testing.T) {
	w := worldOf(t, routes)
	w.objects = slices.DeleteFunc(w.objects, func(o *unstructured.Unstructured) bool {
		return o.GroupVersionKind().Group == topology.GatewayAPIGroup
	})
	result := w.build(t, "services", "web")
	assert.Empty(t, result.Errors)
	assert.NotContains(t, strings.Join(w.lists, " "), topology.GatewayAPIGroup, "asked for nothing")
}

func TestGatewayAPI_MayNotListTheCluster(t *testing.T) {
	w := worldOf(t, routes)
	w.refused[topology.GatewayAPIGroup+".httproutes/"] = "forbidden"
	result := w.build(t, topology.GatewayAPIGroup+".gateways", "gw")
	assert.Contains(t, edges(result), "Gateway/ns/gw->HTTPRoute/ns/web:routes", "those of the namespace")
	assert.Len(t, result.Errors, 1, "and that there may be more")
}

const volumes = `
{apiVersion: v1, kind: PersistentVolume, metadata: {name: pv}, spec: {claimRef: {name: data, namespace: ns}}}
---
{apiVersion: v1, kind: PersistentVolumeClaim, metadata: {name: data, namespace: ns}, spec: {volumeName: pv}}
---
{apiVersion: v1, kind: PersistentVolumeClaim, metadata: {name: data-db-0, namespace: ns}, spec: {}}
---
{apiVersion: v1, kind: PersistentVolumeClaim, metadata: {name: data-db-12, namespace: ns}, spec: {}}
---
{apiVersion: v1, kind: PersistentVolumeClaim, metadata: {name: data-db-x, namespace: ns}, spec: {}}
---
{apiVersion: v1, kind: PersistentVolumeClaim, metadata: {name: pg-1, namespace: ns, ownerReferences: [{apiVersion: postgresql.cnpg.io/v1, kind: Cluster, name: pg}]}, spec: {}}
---
{apiVersion: postgresql.cnpg.io/v1, kind: Cluster, metadata: {name: pg, namespace: ns}}
---
{apiVersion: apps/v1, kind: StatefulSet, metadata: {name: db, namespace: ns}, spec: {replicas: 0, volumeClaimTemplates: [{metadata: {name: data}}], template: {spec: {}}}}
---
{apiVersion: apps/v1, kind: Deployment, metadata: {name: web, namespace: ns}, spec: {replicas: 0, template: {spec: {volumes: [{persistentVolumeClaim: {claimName: data}}]}}}}
---
{apiVersion: batch/v1, kind: CronJob, metadata: {name: nightly, namespace: ns}, spec: {jobTemplate: {spec: {template: {spec: {volumes: [{persistentVolumeClaim: {claimName: data}}]}}}}}}
---
{apiVersion: batch/v1, kind: Job, metadata: {name: nightly-1, namespace: ns, ownerReferences: [{apiVersion: batch/v1, kind: CronJob, name: nightly}]}, spec: {template: {spec: {volumes: [{persistentVolumeClaim: {claimName: data}}]}}}}
---
{apiVersion: v1, kind: PersistentVolumeClaim, metadata: {name: own, namespace: ns}, spec: {}}
---
{apiVersion: v1, kind: Pod, metadata: {name: alone, namespace: ns}, spec: {volumes: [{persistentVolumeClaim: {claimName: own}}]}}
---
{apiVersion: v1, kind: Pod, metadata: {name: web-1, namespace: ns, ownerReferences: [{apiVersion: apps/v1, kind: Deployment, name: web}]}, spec: {volumes: [{persistentVolumeClaim: {claimName: data}}]}}`

func TestVolumes(t *testing.T) {
	depth := func(max int) func(*topology.BuildOptions) {
		return func(o *topology.BuildOptions) { o.MaxDepth = max }
	}
	users := []string{
		"CronJob/ns/nightly->PersistentVolumeClaim/ns/data:uses-storage", "Deployment/ns/web->PersistentVolumeClaim/ns/data:uses-storage",
	}
	assert.Equal(t, []string{"Pod/ns/alone->PersistentVolumeClaim/ns/own:uses-storage"},
		edges(worldOf(t, volumes).build(t, "persistentvolumeclaims", "own")), "a pod nobody runs")
	assert.ElementsMatch(t, append(slices.Clone(users), "PersistentVolumeClaim/ns/data->PersistentVolume//pv:uses-storage"),
		edges(worldOf(t, volumes).build(t, "persistentvolumeclaims", "data", depth(1))), "from the claim")
	assert.ElementsMatch(t, append(slices.Clone(users), "PersistentVolumeClaim/ns/data->PersistentVolume//pv:owns"),
		edges(worldOf(t, volumes).build(t, "persistentvolumes", "pv", depth(1))), "from the volume")
	assert.Equal(t, []string{
		"StatefulSet/ns/db->PersistentVolumeClaim/ns/data-db-0:uses-storage", "StatefulSet/ns/db->PersistentVolumeClaim/ns/data-db-12:uses-storage",
	}, edges(worldOf(t, volumes).build(t, "statefulsets", "db")), "without a pod")
	assert.Equal(t, []string{"StatefulSet/ns/db->PersistentVolumeClaim/ns/data-db-0:uses-storage"},
		edges(worldOf(t, volumes).build(t, "persistentvolumeclaims", "data-db-0", depth(1))))
	assert.Equal(t, []string{"Cluster/ns/pg->PersistentVolumeClaim/ns/pg-1:uses-storage"},
		edges(worldOf(t, volumes).build(t, "persistentvolumeclaims", "pg-1")), "of an operator, by the claim's owner")
}

const guarded = `
{apiVersion: v1, kind: Service, metadata: {name: web, namespace: ns}, spec: {selector: {app: web}, ports: [{port: 80, targetPort: http}, {port: 9090}]}}
---
{apiVersion: v1, kind: Service, metadata: {name: outside, namespace: ns}, spec: {type: ExternalName, externalName: example.com}}
---
{apiVersion: apps/v1, kind: Deployment, metadata: {name: web, namespace: ns}, spec: {selector: {matchLabels: {app: web}}, template: {metadata: {labels: {app: web}}, spec: {containers: [{name: a, ports: [{name: http, containerPort: 8080}]}]}}}}
---
{apiVersion: networking.k8s.io/v1, kind: NetworkPolicy, metadata: {name: deny, namespace: ns}, spec: {podSelector: {}, policyTypes: [Ingress]}}`

const letIn = guarded + `
---
{apiVersion: networking.k8s.io/v1, kind: NetworkPolicy, metadata: {name: allow, namespace: ns}, spec: {podSelector: {matchExpressions: [{key: app, operator: In, values: [web]}]},
  ingress: [{ports: [{port: 8080}], from: [{podSelector: {matchLabels: {app: front}}}]}]}}
---
{apiVersion: networking.k8s.io/v1, kind: NetworkPolicy, metadata: {name: of-others, namespace: ns}, spec: {podSelector: {matchLabels: {app: db}}}}
---
{apiVersion: v1, kind: Pod, metadata: {name: web-1, namespace: ns, labels: {app: web}, ownerReferences: [{apiVersion: apps/v1, kind: Deployment, name: web}]}, spec: {containers: [{name: a, ports: [{name: http, containerPort: 8080}]}]}, status: {phase: Running}}`

func check(o *topology.BuildOptions) { o.CheckNetworkPolicies = true }

func edgeOf(t *testing.T, result *topology.BuildResult, id string) *topology.Edge {
	t.Helper()
	for _, edge := range result.Graph.Edges {
		if edge.ID == id {
			return edge
		}
	}
	t.Fatalf("no edge %s in %v", id, edges(result))
	return nil
}

func TestAccess(t *testing.T) {
	const served = "Service/ns/web->Deployment/ns/web:selects"

	w := worldOf(t, guarded)
	result := w.build(t, "deployments", "web")
	assert.Nil(t, result.Graph.Policies)
	assert.False(t, edgeOf(t, result, served).Blocked)
	assert.NotContains(t, w.lists, "networkpolicies/ns", "nothing is asked for without the option")

	closed := edgeOf(t, worldOf(t, guarded).build(t, "deployments", "web", check), served)
	assert.True(t, closed.Blocked, "by the template: there is no pod")
	assert.Equal(t, topology.EdgeBlocked, closed.Style)
	assert.Equal(t, netpolicy.Closed, closed.Access.State)

	result = worldOf(t, letIn).build(t, "services", "web", check)
	limited := edgeOf(t, result, served)
	assert.False(t, limited.Blocked)
	assert.Equal(t, &netpolicy.Access{State: netpolicy.Limited, Policies: []string{"allow", "deny"}, Ports: []netpolicy.PortAccess{
		{Port: "80", State: netpolicy.Limited, From: []string{"pods app=front in this namespace"}},
		{Port: "9090", State: netpolicy.Closed},
	}, Neighbours: []netpolicy.Neighbour{{Selector: "app=front", Ports: []string{"80"}}}}, limited.Access)
	assert.Equal(t, &topology.PolicyCheck{}, result.Graph.Policies)
	assert.Equal(t, []string{
		"NetworkPolicy/ns/allow->Deployment/ns/web:isolates", "NetworkPolicy/ns/deny->Deployment/ns/web:isolates", served,
	}, edges(result))
	proto := limited.ToProto()
	assert.Equal(t, []string{"pods app=front in this namespace"}, proto.Access.Ports[0].AllowedFrom)
}

func TestAccess_NotRead(t *testing.T) {
	const served = "Service/ns/web->Deployment/ns/web:selects"
	w := worldOf(t, guarded+`
---
{apiVersion: cilium.io/v2, kind: CiliumNetworkPolicy, metadata: {name: x, namespace: other}}`)
	w.refused["networkpolicies/ns"] = "networkpolicies is forbidden"
	result := w.build(t, "deployments", "web", check)
	assert.Nil(t, edgeOf(t, result, served).Access, "not taken for open")
	assert.Equal(t, &topology.PolicyCheck{
		Failures: []string{"network policies of namespace ns: no permission to read them"}, Ignored: []string{"CiliumNetworkPolicy"},
	}, result.Graph.Policies)
}

func TestNetworkPolicyRoot(t *testing.T) {
	for name, want := range map[string][]string{
		"deny":      {"NetworkPolicy/ns/deny->Deployment/ns/web:isolates"},
		"allow":     {"NetworkPolicy/ns/allow->Deployment/ns/web:isolates"},
		"of-others": nil,
	} {
		result := worldOf(t, letIn).build(t, "networkpolicies", name, func(o *topology.BuildOptions) { o.MaxDepth = 1 })
		assert.Equal(t, want, edges(result), name)
	}
}
