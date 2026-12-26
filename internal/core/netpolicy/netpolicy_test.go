package netpolicy

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"sigs.k8s.io/yaml"
)

// policies reads one policy spec per text, each for the pods app=web unless it
// says otherwise.
func policies(t *testing.T, specs ...string) Policies {
	t.Helper()
	var out Policies
	for i, spec := range specs {
		policy := &networkingv1.NetworkPolicy{}
		policy.Name = string(rune('a' + i))
		policy.Spec.PodSelector.MatchLabels = map[string]string{"app": "web"}
		require.NoError(t, yaml.UnmarshalStrict([]byte("spec: "+spec), policy))
		out = append(out, policy)
	}
	return out
}

func webPod() Pod {
	return Pod{Labels: map[string]string{"app": "web", "tier": "front"}, Ports: []corev1.ContainerPort{
		{Name: "http", ContainerPort: 8080}, {Name: "dns", ContainerPort: 53, Protocol: corev1.ProtocolUDP},
	}}
}

func TestCheck_OnePort(t *testing.T) {
	http := corev1.ServicePort{Port: 80, TargetPort: intstr.FromString("http")}
	for name, tc := range map[string]struct {
		specs []string
		port  corev1.ServicePort
		want  State
		from  []string
	}{
		"no policy":                     {want: Open},
		"a policy of other pods":        {specs: []string{`{podSelector: {matchLabels: {app: db}}}`}, want: Open},
		"default deny":                  {specs: []string{`{podSelector: {matchLabels: null}, policyTypes: [Ingress]}`}, want: Closed},
		"no types: an ingress policy":   {specs: []string{`{}`}, want: Closed},
		"egress only":                   {specs: []string{`{policyTypes: [Egress]}`}, want: Open},
		"a rule for everyone":           {specs: []string{`{ingress: [{}]}`}, want: Open},
		"one policy opens what another": {specs: []string{`{}`, `{ingress: [{}]}`}, want: Open},
		"selected by an expression": {
			specs: []string{`{podSelector: {matchLabels: null, matchExpressions: [{key: tier, operator: In, values: [front, mid]}]}}`},
			want:  Closed,
		},
		"not selected by an expression": {
			specs: []string{`{podSelector: {matchExpressions: [{key: tier, operator: DoesNotExist}]}}`}, want: Open,
		},

		"pods": {
			specs: []string{`{ingress: [{from: [{podSelector: {matchLabels: {app: front}}}, {podSelector: {}}]}]}`},
			want:  Limited, from: []string{"any pod in this namespace", "pods app=front in this namespace"},
		},
		"namespaces": {
			specs: []string{`{ingress: [{from: [
				{namespaceSelector: {}},
				{namespaceSelector: {matchLabels: {kubernetes.io/metadata.name: ingress-nginx}}},
				{namespaceSelector: {matchExpressions: [{key: team, operator: In, values: [a, b]}]}, podSelector: {matchLabels: {app: x}}}]}]}`},
			want: Limited, from: []string{
				"any pod in namespace ingress-nginx", "any pod in the cluster", "pods app=x in namespaces team in (a, b)"},
		},
		"addresses": {
			specs: []string{`{ingress: [{from: [{ipBlock: {cidr: 10.0.0.0/8, except: [10.1.0.0/16]}}, {ipBlock: {cidr: 192.168.0.0/16}}]}]}`},
			want:  Limited, from: []string{"10.0.0.0/8 except 10.1.0.0/16", "192.168.0.0/16"},
		},
		"policies add up": {
			specs: []string{
				`{ingress: [{from: [{podSelector: {matchLabels: {app: a}}}]}]}`,
				`{ingress: [{from: [{podSelector: {matchLabels: {app: b}}}]}]}`,
			},
			want: Limited, from: []string{"pods app=a in this namespace", "pods app=b in this namespace"},
		},

		"the number of the pod's port": {specs: []string{`{ingress: [{ports: [{port: 8080}]}]}`}, want: Open},
		"the number of the Service's port is not the pod's": {
			specs: []string{`{ingress: [{ports: [{port: 80}]}]}`}, want: Closed},
		"the name of the port": {specs: []string{`{ingress: [{ports: [{port: http}]}]}`}, want: Open},
		"a name the pod lacks": {specs: []string{`{ingress: [{ports: [{port: metrics}]}]}`}, want: Closed},
		"a range":              {specs: []string{`{ingress: [{ports: [{port: 8000, endPort: 8080}]}]}`}, want: Open},
		"outside a range":      {specs: []string{`{ingress: [{ports: [{port: 8081, endPort: 9000}]}]}`}, want: Closed},
		"any port of UDP":      {specs: []string{`{ingress: [{ports: [{protocol: UDP}]}]}`}, want: Closed},
		"UDP": {
			specs: []string{`{ingress: [{ports: [{protocol: UDP, port: 53}]}]}`},
			port:  corev1.ServicePort{Port: 53, Protocol: corev1.ProtocolUDP}, want: Open},
		"a port without a protocol is TCP": {
			specs: []string{`{ingress: [{ports: [{port: 53}]}]}`},
			port:  corev1.ServicePort{Port: 53, Protocol: corev1.ProtocolUDP}, want: Closed},
		"a Service's port without a target": {
			specs: []string{`{ingress: [{ports: [{port: 9000}]}]}`}, port: corev1.ServicePort{Port: 9000}, want: Open},
		"a target the pod does not have": {
			specs: []string{`{}`}, port: corev1.ServicePort{Port: 1, TargetPort: intstr.FromString("gone")}, want: NoPort},
	} {
		t.Run(name, func(t *testing.T) {
			port := tc.port
			if port.Port == 0 {
				port = http
			}
			got := policies(t, tc.specs...).Check([]Pod{webPod()}, []corev1.ServicePort{port})
			assert.Equal(t, tc.want, got.State)
			assert.Equal(t, tc.from, got.Ports[0].From)
			assert.False(t, got.Varies)
		})
	}
}

func TestCheck_SeveralPorts(t *testing.T) {
	ports := []corev1.ServicePort{
		{Port: 80, TargetPort: intstr.FromInt32(8080)}, {Port: 9090}, {Port: 53, Protocol: corev1.ProtocolUDP}}
	got := policies(t,
		`{ingress: [{ports: [{port: 8080}]}, {ports: [{port: 9090}], from: [{podSelector: {}}]}]}`,
		`{policyTypes: [Egress]}`, `{podSelector: {matchLabels: {app: db}}}`,
	).Check([]Pod{webPod()}, ports)
	assert.Equal(t, Access{State: Limited, Policies: []string{"a"}, Ports: []PortAccess{
		{Port: "80", State: Open},
		{Port: "9090", State: Limited, From: []string{"any pod in this namespace"}},
		{Port: "53/UDP", State: Closed},
	}}, got)
}

func TestCheck_PortNoPodHas(t *testing.T) {
	ports := []corev1.ServicePort{{Port: 80, TargetPort: intstr.FromString("http")}, {Port: 9090, TargetPort: intstr.FromString("metrics")}}
	got := policies(t, `{}`).Check([]Pod{webPod()}, ports)
	assert.Equal(t, Closed, got.State, "the other port lets no one in either")
	assert.Equal(t, NoPort, got.Ports[1].State)

	sidecar, always := corev1.PodSpec{}, corev1.ContainerRestartPolicyAlways
	sidecar.InitContainers = []corev1.Container{
		{Ports: []corev1.ContainerPort{{Name: "http", ContainerPort: 1}, {Name: "gone", ContainerPort: 2}}},
		{RestartPolicy: &always, Ports: []corev1.ContainerPort{{Name: "metrics", ContainerPort: 9090}}},
	}
	sidecar.Containers = []corev1.Container{{Ports: []corev1.ContainerPort{{Name: "http", ContainerPort: 8080}}}}
	assert.Equal(t, []corev1.ContainerPort{{Name: "http", ContainerPort: 8080}, {Name: "metrics", ContainerPort: 9090}},
		PodOf(nil, sidecar).Ports, "an init container that ends has no ports to reach")
}

func TestCheck_Neighbours(t *testing.T) {
	ports := []corev1.ServicePort{{Port: 80, TargetPort: intstr.FromInt32(8080)}, {Port: 9090}}
	all := policies(t,
		`{ingress: [{from: [{podSelector: {matchLabels: {app: a}}}, {podSelector: {}}, {ipBlock: {cidr: 10.0.0.0/8}}]}]}`,
		`{ingress: [{ports: [{port: 9090}], from: [
			{podSelector: {matchLabels: {app: b}}, namespaceSelector: {matchLabels: {kubernetes.io/metadata.name: ns}}},
			{podSelector: {matchLabels: {app: c}}, namespaceSelector: {matchLabels: {kubernetes.io/metadata.name: far}}},
			{podSelector: {matchLabels: {app: d}}, namespaceSelector: {}}]}]}`)
	for _, policy := range all {
		policy.Namespace = "ns"
	}
	assert.Equal(t, []Neighbour{{Selector: "app=a", Ports: []string{"80", "9090"}}, {Selector: "app=b", Ports: []string{"9090"}}},
		all.Check([]Pod{webPod()}, ports).Neighbours)
	assert.Equal(t, []Neighbour{{Selector: "app=a", Ports: []string{""}}, {Selector: "app=b", Ports: []string{"9090"}}},
		all.Check([]Pod{webPod()}, nil).Neighbours, "without ports of the Service, those of the rule")
}

func TestCheck_AnyPort(t *testing.T) {
	check := func(spec string) PortAccess { return policies(t, spec).Check([]Pod{webPod()}, nil).Ports[0] }
	assert.Equal(t, PortAccess{State: Closed}, check(`{}`))
	assert.Equal(t, PortAccess{State: Open}, check(`{ingress: [{}]}`))
	assert.Equal(t, PortAccess{State: Limited, From: []string{"anyone on 80, 1-5/UDP"}},
		check(`{ingress: [{ports: [{port: 80}, {port: 1, endPort: 5, protocol: UDP}]}]}`))
	assert.Equal(t, PortAccess{State: Limited, From: []string{"any pod in this namespace"}},
		check(`{ingress: [{from: [{podSelector: {}}]}]}`))
}

func TestCheck_SeveralPods(t *testing.T) {
	other := webPod()
	other.Labels = map[string]string{"app": "other"}
	port := []corev1.ServicePort{{Port: 80, TargetPort: intstr.FromInt32(8080)}}
	got := policies(t, `{}`).Check([]Pod{webPod(), other}, port)
	assert.Equal(t, Access{State: Limited, Varies: true, Policies: []string{"a"}, Ports: []PortAccess{
		{Port: "80", State: Limited, From: []string{"anyone, on some of the pods"}}}}, got)

	some := policies(t, `{ingress: [{from: [{podSelector: {matchLabels: {app: x}}}]}]}`).Check([]Pod{webPod(), other}, port)
	assert.Equal(t, []string{"anyone, on some of the pods", "pods app=x in this namespace"}, some.Ports[0].From)

	host := webPod()
	host.HostNetwork = true
	assert.Equal(t, Open, policies(t, `{}`).Check([]Pod{host}, port).State, "the node's network is not the pod's")
	assert.Equal(t, Open, policies(t, `{}`).Check(nil, port).State)
}

func TestSelecting(t *testing.T) {
	all := policies(t, `{policyTypes: [Egress]}`, `{podSelector: {matchLabels: {app: db}}}`)
	assert.Equal(t, all[:1], all.Selecting(webPod()), "in either direction")
}
