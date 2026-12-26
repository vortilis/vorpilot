// ownership_test.go — which fields a deploy takes out of an object and what the
// preview says about it. The managed fields are as kube-apiserver 1.34 records
// them, cut to what a case is about.
package ownership

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/structured-merge-diff/v6/fieldpath"
	"sigs.k8s.io/yaml"
)

const me = "kubectl-client-side-apply"

// parse reads the fields of an object.
func parse(t *testing.T, text string) map[string]any {
	t.Helper()
	var object unstructured.Unstructured
	data, err := yaml.YAMLToJSON([]byte(text))
	require.NoError(t, err)
	data = append([]byte(`{"apiVersion":"v1","kind":"Test","metadata":{},`), data[1:]...)
	data = bytes.Replace(data, []byte(`,}`), []byte(`}`), 1) // of an empty text
	require.NoError(t, object.UnmarshalJSON(data))
	return object.Object
}

func set(t *testing.T, fields string) *fieldpath.Set {
	t.Helper()
	data, err := yaml.YAMLToJSON([]byte(fields))
	require.NoError(t, err)
	return entryFields(metav1.ManagedFieldsEntry{FieldsV1: metav1.NewFieldsV1(string(data))})
}

func surplus(t *testing.T, own, keep string) []string {
	t.Helper()
	var out []string
	for _, path := range Surplus(set(t, own), set(t, keep), true) {
		out = append(out, Render(path))
	}
	return out
}

func TestSurplus(t *testing.T) {
	const container = `'k:{"name":"b"}'`
	for name, tc := range map[string]struct {
		own, keep string
		want      []string
	}{
		"what nobody keeps goes": {
			own: `f:data: {f:drop: {}, f:keep: {}}`, keep: `f:data: {f:keep: {}}`, want: []string{"data.drop"},
		},
		"a value others hold too stays": {
			own: `f:data: {f:both: {}}`, keep: `f:data: {f:both: {}}`,
		},
		"a map stays while others have something in it": {
			own: `f:data: {.: {}, f:drop: {}}`, keep: `f:data: {f:theirs: {}}`, want: []string{"data.drop"},
		},
		"our container goes with the image Set image wrote in it": {
			own:  `f:containers: {` + container + `: {.: {}, f:name: {}, f:args: {}}}`,
			keep: `f:containers: {` + container + `: {f:image: {}}}`,
			want: []string{`containers[name="b"]`, `containers[name="b"].args`},
		},
		"a container others hold too loses only what is ours": {
			own:  `f:containers: {` + container + `: {.: {}, f:name: {}, f:args: {}}}`,
			keep: `f:containers: {` + container + `: {.: {}, f:name: {}, f:image: {}}}`,
			want: []string{`containers[name="b"].args`},
		},
		"the key of an item is never removed alone": {
			own:  `f:containers: {` + container + `: {f:name: {}}}`,
			keep: `f:containers: {` + container + `: {.: {}}}`,
		},
		"a block goes with its last field, the defaults of the server in it too": {
			own: `f:spec: {f:probe: {f:httpGet: {f:port: {}}}}`, keep: `f:spec: {f:image: {}}`,
			want: []string{"spec.probe", "spec.probe.httpGet", "spec.probe.httpGet.port"},
		},
		"a block stays while something kept is in it": {
			own: `f:spec: {f:probe: {f:port: {}, f:path: {}}}`, keep: `f:spec: {f:probe: {f:path: {}}}`,
			want: []string{"spec.probe.port"},
		},
		"the user's own entries go one by one": {
			own: `f:metadata: {f:labels: {f:a: {}}}`, keep: ``, want: []string{"metadata.labels.a"},
		},
		"values of a set": {
			own: `f:finalizers: {'v:"a"': {}, 'v:"b"': {}}`, keep: `f:finalizers: {'v:"a"': {}}`,
			want: []string{`finalizers["b"]`},
		},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.want, surplus(t, tc.own, tc.keep))
		})
	}
}

// The gentle way leaves the block, with what is recorded for nobody in it.
func TestSurplus_WithoutBlocks(t *testing.T) {
	own := set(t, `f:spec: {f:requests: {.: {}, f:cpu: {}}, f:volumes: {'k:{"name":"v"}': {.: {}, f:name: {}}}}`)
	var got []string
	for _, path := range Surplus(own, fieldpath.NewSet(), false) {
		got = append(got, Render(path))
	}
	assert.Equal(t, []string{"spec.requests.cpu", `spec.volumes[name="v"]`}, got)
}

func podTypes(t *testing.T) (*unstructured.Unstructured, Types) {
	t.Helper()
	pod := &unstructured.Unstructured{Object: parse(t, `{metadata: {annotations: {hook: a}}, spec: {nodeSelector: {disk: ssd},
      containers: [{name: a, image: i, resources: {limits: {cpu: 1}}, securityContext: {}}]}}`)}
	pod.SetKind("Pod")
	return pod, TypesOf(pod)
}

// A leaf of the managed fields is a map written as one value, or one that was
// empty then: the type tells which.
func TestIsFilled(t *testing.T) {
	pod, types := podTypes(t)
	own := set(t, `f:metadata: {f:annotations: {}}
f:spec: {f:nodeSelector: {}, f:containers: {'k:{"name":"a"}': {.: {}, f:name: {}, f:resources: {}, f:securityContext: {}}}}`)
	container := fieldpath.KeyByFields("name", "a")
	filled := func(path ...any) bool { return IsFilled(pod.Object, own, types, fieldpath.MakePathOrDie(path...)) }
	assert.True(t, filled("spec", "containers", container, "resources"))
	assert.True(t, filled("metadata", "annotations"))
	assert.False(t, filled("spec", "nodeSelector"), "written as one value")
	assert.False(t, filled("spec", "containers", container, "securityContext"), "still empty")

	custom := &unstructured.Unstructured{Object: parse(t, `{metadata: {annotations: {hook: a}}, spec: {nodeSelector: {a: b}}}`)}
	assert.True(t, IsFilled(custom.Object, own, TypesOf(custom), fieldpath.MakePathOrDie("metadata", "annotations")))
	assert.False(t, IsFilled(custom.Object, own, TypesOf(custom), fieldpath.MakePathOrDie("spec", "nodeSelector")), "nobody knows")
}

func TestMerge_ByType(t *testing.T) {
	pod, types := podTypes(t)
	manifest := parse(t, `{metadata: {annotations: {}}, spec: {nodeSelector: {}, containers: [{name: a, resources: {}}]}}`)
	fields := set(t, `f:spec: {f:containers: {'k:{"name":"a"}': {.: {}}}}`)
	merged := Merge(pod.Object, manifest, fields, fieldpath.NewSet(), types)
	spec := merged["spec"].(map[string]any)
	assert.Empty(t, spec["nodeSelector"], "one value")
	assert.Equal(t, map[string]any{"limits": map[string]any{"cpu": int64(1)}}, spec["containers"].([]any)[0].(map[string]any)["resources"])
	assert.Equal(t, map[string]any{"annotations": map[string]any{"hook": "a"}}, merged["metadata"])
}

func TestMerge_NullOverWhatOthersHold(t *testing.T) {
	merged := Merge(parse(t, `{free: {a: {b: 1}, c: 1}}`), parse(t, `{free: {a: null, c: null}}`), fieldpath.NewSet(), fieldpath.NewSet(), Types{})
	assert.Equal(t, map[string]any{"a": map[string]any{"b": int64(1)}, "c": nil}, merged["free"])
}

func TestLossOf_InsideAListWrittenAsAWhole(t *testing.T) {
	loss := func(from, to string) Loss {
		return LossOf(parse(t, from), parse(t, to), parse(t, to), fieldpath.NewSet(), Shapes{})
	}
	const pods, secrets = `{resources: [pods, secrets], verbs: [get, list], names: [x]}`, `{resources: [secrets], verbs: [get]}`
	assert.Equal(t, Loss{
		Removed: []string{"rules[0].names"},
		Lists:   []ListChange{{"rules[0].resources", 2, 1}, {"rules[0].verbs", 2, 1}},
	}, loss(`{rules: [`+pods+`]}`, `{rules: [`+secrets+`]}`))
	assert.Equal(t, Loss{}, loss(`{rules: [`+pods+`, `+secrets+`]}`, `{rules: [{new: 1}, `+secrets+`, `+pods+`]}`), "another place is no loss")
	assert.Equal(t, Loss{}, loss(`{args: [a, b]}`, `{args: [a, c]}`), "a value for another")
}

func TestStillThere(t *testing.T) {
	service := func(spec string) *unstructured.Unstructured {
		out := &unstructured.Unstructured{Object: parse(t, `{metadata: {labels: {hook: a}}, spec: `+spec+`}`)}
		out.SetKind("Service")
		return out
	}
	live := service(`{clusterIP: None, type: ClusterIP, ports: [{port: 80, nodePort: 1}]}`)
	own := set(t, `f:metadata: {f:labels: {f:hook: {}}}
f:spec: {f:clusterIP: {}, f:type: {}, f:ports: {'k:{"port":80}': {.: {}, f:port: {}, f:nodePort: {}}}}`)
	keep := set(t, `f:spec: {f:ports: {'k:{"port":80}': {.: {}, f:port: {}}}}`)
	assert.Equal(t, []string{"metadata.labels.hook", "spec.clusterIP", "spec.ports[port=80].nodePort"}, StillThere(live, live, own, keep),
		"the type is back at its default, which looks the same")
	assert.Equal(t, []string{"metadata.labels.hook"}, StillThere(live, service(`{clusterIP: a}`), own, keep))
}

func TestRemove(t *testing.T) {
	object := parse(t, `{list: [{name: a, x: 1}, {name: b, x: 2, y: 3}], set: [p, q], data: {a.b: "1", c: "2"}}`)
	untouched := object["list"].([]any)[0]
	Remove(object, []fieldpath.Path{
		fieldpath.MakePathOrDie("list", fieldpath.KeyByFields("name", "b"), "x"),
		fieldpath.MakePathOrDie("set", fieldpath.ValueElement(fieldpath.KeyByFields("v", "p").Copy()[0].Value)),
		fieldpath.MakePathOrDie("data", "a.b"),
		fieldpath.MakePathOrDie("list", fieldpath.KeyByFields("name", "gone"), "x"),
		fieldpath.MakePathOrDie("nothing", "here"),
	})
	assert.Equal(t, parse(t, `{list: [{name: a, x: 1}, {name: b, y: 3}], set: [q], data: {c: "2"}}`), object)
	assert.Equal(t, untouched, object["list"].([]any)[0])
}

const podFields = `f:metadata: {f:annotations: {f:hook: {}}}
f:spec: {f:replicas: {}, f:grace: {}, f:nodeSelector: {}, f:args: {}, f:containers: {
  'k:{"name":"a"}': {.: {}, f:name: {}, f:env: {'k:{"name":"E"}': {.: {}, f:name: {}, f:value: {}}},
    f:ports: {'k:{"containerPort":80,"protocol":"TCP"}': {.: {}, f:containerPort: {}, f:protocol: {}}}}}}`

func TestLossOf(t *testing.T) {
	for name, tc := range map[string]struct {
		live, after, manifest string
		want                  Loss
	}{
		"a removed key, by name even when the whole map goes": {
			live: `{data: {a.conf: "", b: "1"}}`, after: `{}`, manifest: `{data: {}}`,
			want: Loss{Removed: []string{`data.b`, `data["a.conf"]`}},
		},
		"a new value of the manifest's is no loss": {
			live: `{data: {a: "1"}}`, after: `{data: {a: "2"}}`, manifest: `{data: {a: "2"}}`,
		},
		"replicas go back to the default: with numbers": {
			live: `{spec: {replicas: 3}}`, after: `{spec: {replicas: 1}}`, manifest: `{spec: {}}`,
			want: Loss{Replicas: &ReplicasChange{From: 3, To: 1}},
		},
		"any other field that does: as removed": {
			live: `{spec: {grace: 60}}`, after: `{spec: {grace: 30}}`, manifest: `{spec: {}}`,
			want: Loss{Removed: []string{"spec.grace: back to its default"}},
		},
		"a default put back is no loss": {
			live: `{spec: {grace: 30}}`, after: `{spec: {grace: 30}}`, manifest: `{spec: {}}`,
		},
		"items of a list by their keys": {
			live:     `{spec: {containers: [{name: a, env: [{name: E, value: x}], ports: [{containerPort: 80, protocol: TCP}, {containerPort: 80, protocol: UDP}]}, {name: b}]}}`,
			after:    `{spec: {containers: [{name: a, ports: [{containerPort: 80, protocol: TCP}]}]}}`,
			manifest: `{spec: {containers: [{name: a, ports: [{containerPort: 80, protocol: TCP}]}]}}`,
			want: Loss{Removed: []string{
				`spec.containers[name="a"].env[name="E"]`,
				`spec.containers[name="a"].ports[containerPort=80,protocol="UDP"]`,
				`spec.containers[name="b"]`,
			}},
		},
		"a shorter list written as a whole": {
			live: `{spec: {args: [a, b, c]}}`, after: `{spec: {args: [a]}}`, manifest: `{spec: {args: [a]}}`,
			want: Loss{Lists: []ListChange{{Path: "spec.args", From: 3, To: 1}}},
		},
		"the same list emptied": {
			live: `{spec: {args: [a]}}`, after: `{spec: {}}`, manifest: `{spec: {args: []}}`,
			want: Loss{Lists: []ListChange{{Path: "spec.args", From: 1, To: 0}}},
		},
		"a value nobody asked to change": {
			live: `{spec: {port: 1}}`, after: `{spec: {port: 2}}`, manifest: `{}`,
			want: Loss{Changed: []string{"spec.port"}},
		},
		"an annotation a webhook writes anew each time": {
			live:     `{metadata: {annotations: {hook: a}}}`,
			after:    `{metadata: {annotations: {hook: b}}}`,
			manifest: `{}`,
			want:     Loss{Changed: []string{"metadata.annotations.hook"}},
		},
		"what the API server and kubectl keep for themselves": {
			live:     `{metadata: {uid: a, generation: 1, resourceVersion: "1", annotations: {` + LastApplied + `: x}}}`,
			after:    `{metadata: {generation: 2, resourceVersion: "2"}}`,
			manifest: `{}`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			fields := set(t, podFields)
			got := LossOf(parse(t, tc.live), parse(t, tc.after), parse(t, tc.manifest), fields, ShapesOf(fields))
			assert.Equal(t, tc.want, got)
		})
	}
}

func objectWith(t *testing.T, object string, owners map[string]string) *unstructured.Unstructured {
	t.Helper()
	out := &unstructured.Unstructured{Object: parse(t, object)}
	var entries []metav1.ManagedFieldsEntry
	for manager, fields := range owners {
		data, err := yaml.YAMLToJSON([]byte(fields))
		require.NoError(t, err)
		entries = append(entries, metav1.ManagedFieldsEntry{
			Manager: manager, Operation: metav1.ManagedFieldsOperationUpdate, APIVersion: "v1",
			FieldsType: "FieldsV1", FieldsV1: metav1.NewFieldsV1(string(data)),
		})
	}
	out.SetManagedFields(entries)
	return out
}

func TestKeptBy(t *testing.T) {
	after := objectWith(t, `{metadata: {labels: {q: "1"}}, spec: {replicas: 5, dns: default, orphan: 1,
      containers: [{name: a}, {name: proxy, image: p, policy: Always}]}}`, map[string]string{
		me: `f:spec: {f:containers: {'k:{"name":"a"}': {.: {}, f:name: {}}}}`,
		"injector": `f:spec: {f:dns: {}, f:containers: {'k:{"name":"proxy"}': {.: {}, f:name: {}, f:image: {}, f:policy: {}}}}
f:metadata: {f:labels: {.: {}, f:q: {}}}`,
		"hpa": `f:spec: {f:replicas: {}}`,
	})
	manifest := parse(t, `{spec: {containers: [{name: a}]}}`)
	shapes := ShapesOf(Fields(after, func(metav1.ManagedFieldsEntry) bool { return true }))

	t.Run("beside what the manifest alone gives", func(t *testing.T) {
		alone := parse(t, `{spec: {replicas: 1, dns: default, containers: [{name: a}]}}`)
		assert.Equal(t, []Kept{
			{Manager: "", Paths: []string{"spec.orphan"}},
			{Manager: "hpa", Paths: []string{"spec.replicas"}},
			{Manager: "injector", Paths: []string{"metadata.labels.q", `spec.containers[name="proxy"]`}},
		}, KeptBy(after, alone, manifest, me, shapes))
	})
	t.Run("by the records alone, a default its owner sent included", func(t *testing.T) {
		assert.Equal(t, []Kept{
			{Manager: "hpa", Paths: []string{"spec.replicas"}},
			{Manager: "injector", Paths: []string{"metadata.labels.q", `spec.containers[name="proxy"]`, "spec.dns"}},
		}, KeptBy(after, nil, manifest, me, shapes))
	})
}

func TestOverridden(t *testing.T) {
	shapes := ShapesOf(set(t, podFields))
	manifest := parse(t, `{metadata: {name: x, resourceVersion: "1"}, status: {a: 1}, spec: {
      hostNetwork: false, args: [], limits: {memory: 1024Mi, cpu: 1}, pull: Always, list: [1, 2],
      containers: [{name: a, image: x, env: [{name: E, value: ""}], ports: [{containerPort: 80, protocol: TCP}]}, {name: lost}]}}`)
	after := parse(t, `{metadata: {name: x, resourceVersion: "2"}, spec: {
      limits: {memory: 1Gi, cpu: "1"}, pull: Never, list: [1, 2, 3],
      containers: [{name: added}, {name: a, image: mirror/x, env: [{name: E}], ports: [{containerPort: 80, protocol: TCP}]}]}}`)
	assert.Equal(t, []string{
		`spec.containers[name="a"].image`, `spec.containers[name="lost"]`, "spec.list", "spec.pull",
	}, Overridden(manifest, after, shapes))
}

func TestMerge(t *testing.T) {
	fields := set(t, `f:spec: {f:selector: {}, f:args: {}, f:volumes: {'k:{"name":"v"}': {.: {}, f:name: {}, f:emptyDir: {}}},
  f:init: {'k:{"name":"mesh"}': {.: {}}, 'k:{"name":"one"}': {.: {}}, 'k:{"name":"two"}': {.: {}}}}
f:metadata: {f:labels: {f:a: {}}, f:finalizers: {'v:"x"': {}}}`)
	object := parse(t, `{metadata: {labels: {a: "1", theirs: "1"}, finalizers: [x]}, spec: {selector: {old: "1"}, args: [a, b],
      volumes: [{name: v}, {name: theirs, emptyDir: {}}], init: [{name: mesh}, {name: one, theirs: 1}, {name: two}]}}`)
	manifest := parse(t, `{metadata: {labels: {a: "2"}, finalizers: [y]}, spec: {selector: {new: "1"}, args: [c], extra: null,
      volumes: [{name: v, configMap: {name: c}}], init: [{name: one, image: i}, {name: between}, {name: two}]}}`)
	before := (&unstructured.Unstructured{Object: object}).DeepCopy().Object

	merged := Merge(object, manifest, fields, fieldpath.NewSet(), Types{})

	assert.Equal(t, parse(t, `{metadata: {labels: {a: "2", theirs: "1"}, finalizers: [x, y]}, spec: {selector: {new: "1"}, args: [c], extra: null,
      volumes: [{name: v, configMap: {name: c}}, {name: theirs, emptyDir: {}}],
      init: [{name: mesh}, {name: one, theirs: 1, image: i}, {name: between}, {name: two}]}}`), merged)
	assert.Equal(t, before, object, "the object given is not changed")
}

// An empty map is recorded as a selector is, as one value: only the object's own
// record tells which it is.
func TestMerge_EmptyMap(t *testing.T) {
	object := parse(t, `{annotations: {hook: a}, selector: {old: "1"}}`)
	merged := Merge(object, parse(t, `{annotations: {}, selector: {}}`),
		set(t, `f:selector: {}`), set(t, `{f:annotations: {}, f:selector: {}}`), Types{})
	assert.Equal(t, parse(t, `{annotations: {hook: a}, selector: {}}`), merged)
}

func TestShown(t *testing.T) {
	shapes := ShapesOf(set(t, podFields))
	manifest := parse(t, `{status: {a: 1}, spec: {replicas: 1, missing: 1, args: [a],
      containers: [{name: a, image: x}, {name: new}]}}`)
	object := parse(t, `{metadata: {uid: u}, status: {a: 2}, spec: {replicas: 3, theirs: 1, args: [a, b],
      containers: [{name: proxy}, {name: a, image: z, tty: true}]}}`)
	shown := shapes.Shown(object, manifest).(map[string]any)
	assert.Equal(t, map[string]any{
		"replicas": int64(3), "args": []any{"a", "b"},
		"containers": map[string]any{`[name="a"]`: map[string]any{"name": "a", "image": "z"}},
	}, shown["spec"], "the manifest's fields only")
	assert.NotContains(t, shown, "status")
}

// The API server records the owner of a Secret's key under stringData when it
// was sent there: the key is in data.
func TestFields_SecretWrittenAsStringData(t *testing.T) {
	secret := objectWith(t, `{data: {k: MQ==}}`, map[string]string{me: `f:stringData: {f:k: {}}`})
	secret.SetKind("Secret")
	all := func(metav1.ManagedFieldsEntry) bool { return true }
	assert.True(t, Fields(secret, all).Has(fieldpath.MakePathOrDie("data", "k")))
	secret.SetKind("Other")
	assert.False(t, Fields(secret, all).Has(fieldpath.MakePathOrDie("data", "k")))
}

func TestWithoutFields(t *testing.T) {
	entry := metav1.ManagedFieldsEntry{Manager: "m", FieldsV1: metav1.NewFieldsV1(`{"f:data":{"f:a":{},"f:b":{}}}`)}
	left, any, err := WithoutFields(entry, func(p fieldpath.Path) bool { return Render(p) == "data.a" })
	require.NoError(t, err)
	require.True(t, any)
	assert.JSONEq(t, `{"f:data":{"f:b":{}}}`, string(left.FieldsV1.GetRawBytes()))
	assert.JSONEq(t, `{"f:data":{"f:a":{},"f:b":{}}}`, string(entry.FieldsV1.GetRawBytes()), "the entry given is not changed")

	_, any, err = WithoutFields(entry, func(fieldpath.Path) bool { return true })
	require.NoError(t, err)
	assert.False(t, any)
}

func TestComplete(t *testing.T) {
	// zone has a default, which only the API server knows
	applied := set(t, `f:grid: {'k:{"id":"q","zone":"main"}': {.: {}, f:id: {}, f:val: {}, f:ports: {'k:{"port":53,"protocol":"UDP"}': {.: {}, f:port: {}}}},
  'k:{"id":"q","zone":"other"}': {.: {}, f:id: {}, f:zone: {}}}`)
	manifest := parse(t, `{grid: [{id: q, zone: other}, {id: q, val: x, ports: [{port: 53}]}, {id: unknown}]}`)
	Complete(manifest, applied)
	assert.Equal(t, parse(t,
		`{grid: [{id: q, zone: other}, {id: q, zone: main, val: x, ports: [{port: 53, protocol: UDP}]}, {id: unknown}]}`), manifest)
}

func TestCompletePorts(t *testing.T) {
	shapes := ShapesOf(set(t, `f:ports: {'k:{"port":53,"protocol":"UDP"}': {.: {}}}
f:grid: {'k:{"id":"q","zone":"main"}': {.: {}}}`))
	manifest := parse(t, `{ports: [{port: 53}, {port: 53, protocol: UDP}]}`)
	assert.True(t, CompletePorts(manifest, shapes))
	assert.Equal(t, parse(t, `{ports: [{port: 53, protocol: TCP}, {port: 53, protocol: UDP}]}`), manifest)
	assert.False(t, CompletePorts(parse(t, `{grid: [{id: q}]}`), shapes), "nothing tells the zone")
}

func TestLookup(t *testing.T) {
	object := parse(t, `{ports: [{port: 53, protocol: UDP}, {port: 80, protocol: TCP, x: null}]}`)
	at := func(port int, protocol string, more ...any) bool {
		_, ok := Lookup(object, fieldpath.MakePathOrDie(append([]any{"ports", fieldpath.KeyByFields("port", port, "protocol", protocol)}, more...)...))
		return ok
	}
	assert.True(t, at(53, "UDP"))
	assert.False(t, at(53, "TCP"), "another port")
	assert.False(t, at(80, "TCP", "x"), "null is no value")
}
