// Package netpolicy answers who the NetworkPolicies of a namespace let in to the
// ports of its pods.
//
// It judges the receiving side alone: what a policy says about a pod is known,
// who will come to it is not. So the answer is a state and a description of the
// peers, never "A cannot reach B". Whether the cluster's network enforces
// policies at all cannot be told from the API either.
//
// Only networking.k8s.io/v1 is read: the policies of a CNI (Cilium, Calico) and
// AdminNetworkPolicy have rules of their own.
package netpolicy

import (
	"fmt"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/util/intstr"
)

// State is who is let in.
type State int

const (
	Open    State = iota // anyone: no policy applies, or a rule lets everyone in
	Limited              // some peers, or some of the pods
	Closed               // no rule lets anyone in
	NoPort               // no pod has the port, or any of them: the Service sends it nowhere
)

// Pod is what policies and Services look at in a pod.
type Pod struct {
	Labels map[string]string
	// HostNetwork: policies do not apply to a pod in its node's network.
	HostNetwork bool
	Ports       []corev1.ContainerPort
}

// PodOf takes it from a pod or a pod template. The ports are in the order
// Kubernetes looks a name up in: the containers, then the init containers that
// keep running; those of the others are of no use to a Service.
func PodOf(podLabels map[string]string, spec corev1.PodSpec) Pod {
	pod := Pod{Labels: podLabels, HostNetwork: spec.HostNetwork}
	for _, container := range spec.Containers {
		pod.Ports = append(pod.Ports, container.Ports...)
	}
	for _, container := range spec.InitContainers {
		if container.RestartPolicy != nil && *container.RestartPolicy == corev1.ContainerRestartPolicyAlways {
			pod.Ports = append(pod.Ports, container.Ports...)
		}
	}
	return pod
}

// Access is the answer for one Service, or for pods without one.
type Access struct {
	State State
	Ports []PortAccess // as the Service has them; one without a name for "any port"
	// Varies: the policies treat the pods differently, From is of all of them.
	Varies bool
	// Policies are the names of those that limit who gets to the pods.
	Policies []string
	// Neighbours are the pods of the same namespace that rules name.
	Neighbours []Neighbour
}

// Neighbour are pods of the policies' own namespace that a rule lets in by
// their labels. A rule for every pod of the namespace names none.
type Neighbour struct {
	Selector string // as a list takes it
	// Ports of the Service, as PortAccess has them. Of a headless Service without
	// ports, the pods' own as the rule has them; "" for any.
	Ports []string
}

// PortAccess is the answer for one port.
type PortAccess struct {
	Port  string // "80", "53/UDP"; empty: any port
	State State
	From  []string // who is let in when Limited, readable
}

// Policies are the policies of one namespace.
type Policies []*networkingv1.NetworkPolicy

// Selecting returns the policies that apply to a pod, in either direction.
func (p Policies) Selecting(pod Pod) Policies {
	if pod.HostNetwork {
		return nil
	}
	var out Policies
	for _, policy := range p {
		selector, err := metav1.LabelSelectorAsSelector(&policy.Spec.PodSelector)
		if err == nil && selector.Matches(labels.Set(pod.Labels)) {
			out = append(out, policy)
		}
	}
	return out
}

// limitsIngress: a policy without types is an Ingress one.
func limitsIngress(policy *networkingv1.NetworkPolicy) bool {
	types := policy.Spec.PolicyTypes
	return len(types) == 0 || slices.Contains(types, networkingv1.PolicyTypeIngress)
}

// Check answers for the pods behind a Service with these ports; without ports,
// a headless Service, for any port of the pods.
func (p Policies) Check(pods []Pod, ports []corev1.ServicePort) Access {
	access := Access{}
	if len(ports) == 0 {
		p.checkPort(&access, pods, nil)
	}
	for i := range ports {
		p.checkPort(&access, pods, &ports[i])
	}
	states := make([]State, 0, len(access.Ports))
	for _, port := range access.Ports {
		if port.State != NoPort {
			states = append(states, port.State)
		}
	}
	access.State = combine(states)
	if len(states) == 0 {
		access.State = NoPort
	}
	for _, pod := range pods {
		for _, policy := range p.Selecting(pod) {
			if limitsIngress(policy) {
				access.Policies = append(access.Policies, policy.Name)
			}
		}
	}
	slices.Sort(access.Policies)
	access.Policies = slices.Compact(access.Policies)
	return access
}

// neighbour notes that ports let the pods of a selector in.
func (a *Access) neighbour(selector string, ports ...string) {
	at := slices.IndexFunc(a.Neighbours, func(known Neighbour) bool { return known.Selector == selector })
	if at < 0 {
		at = len(a.Neighbours)
		a.Neighbours = append(a.Neighbours, Neighbour{Selector: selector})
	}
	known := &a.Neighbours[at].Ports
	for _, port := range ports {
		if !slices.Contains(*known, port) {
			*known = append(*known, port)
		}
	}
}

// checkPort answers for one port of a Service over all its pods.
func (p Policies) checkPort(access *Access, pods []Pod, port *corev1.ServicePort) {
	out := PortAccess{Port: portName(port)}
	answers := make([]podAnswer, 0, len(pods))
	states := make([]State, 0, len(pods))
	for _, pod := range pods {
		if port != nil {
			if _, known := targetPort(pod, port); !known {
				continue // the Service sends this pod nothing: no policy to blame
			}
		}
		answer := p.checkPod(pod, port)
		answers, states = append(answers, answer), append(states, answer.state)
		out.From = append(out.From, answer.from...)
		for _, neighbour := range answer.neighbours {
			if port != nil {
				neighbour.Ports = []string{out.Port}
			}
			access.neighbour(neighbour.Selector, neighbour.Ports...)
		}
	}
	out.State = combine(states)
	switch {
	case len(answers) == 0 && len(pods) > 0:
		out.State = NoPort
	case out.State == Limited && slices.Contains(states, Open):
		out.From = append(out.From, "anyone, on some of the pods")
	}
	slices.Sort(out.From)
	out.From = slices.Compact(out.From)
	access.Ports = append(access.Ports, out)
	access.Varies = access.Varies || slices.ContainsFunc(answers, func(answer podAnswer) bool {
		return answer.state != answers[0].state || !slices.Equal(answer.from, answers[0].from)
	})
}

// combine is the state of a whole: closed or open only when every part is.
func combine(parts []State) State {
	for _, part := range parts {
		if part != parts[0] {
			return Limited
		}
	}
	if len(parts) == 0 {
		return Open
	}
	return parts[0]
}

// podAnswer is who is let in to one pod, on one port or on any.
type podAnswer struct {
	state      State
	from       []string    // when Limited, readable
	neighbours []Neighbour // the ports are those of the rule
}

func (p Policies) checkPod(pod Pod, port *corev1.ServicePort) podAnswer {
	answer := podAnswer{state: Open}
	for _, policy := range p.Selecting(pod) {
		if !limitsIngress(policy) {
			continue
		}
		if answer.state == Open {
			answer.state = Closed
		}
		for _, rule := range policy.Spec.Ingress {
			if !covers(rule.Ports, pod, port) {
				continue
			}
			anyPort := len(rule.Ports) == 0 || port != nil
			if len(rule.From) == 0 && anyPort {
				return podAnswer{state: Open}
			}
			answer.state = Limited
			answer.from = append(answer.from, peersOf(rule, anyPort)...)
			answer.neighbours = append(answer.neighbours, neighboursOf(rule, policy.Namespace)...)
		}
	}
	slices.Sort(answer.from)
	answer.from = slices.Compact(answer.from)
	return answer
}

// neighboursOf are the pods of the policy's own namespace the rule names.
func neighboursOf(rule networkingv1.NetworkPolicyIngressRule, namespace string) []Neighbour {
	ports := rulePorts(rule.Ports)
	if len(ports) == 0 {
		ports = []string{""}
	}
	var out []Neighbour
	for _, peer := range rule.From {
		if isEmpty(peer.PodSelector) {
			continue
		}
		if peer.NamespaceSelector != nil {
			if name, ok := onlyNamespace(peer.NamespaceSelector); !ok || name != namespace {
				continue
			}
		}
		if selector, err := metav1.LabelSelectorAsSelector(peer.PodSelector); err == nil {
			out = append(out, Neighbour{Selector: selector.String(), Ports: ports})
		}
	}
	return out
}

// covers says the rule is about the port traffic for the Service's port reaches
// on the pod. A rule without ports is about all of them; without a port asked
// about, any rule counts.
func covers(rule []networkingv1.NetworkPolicyPort, pod Pod, port *corev1.ServicePort) bool {
	if len(rule) == 0 || port == nil {
		return true
	}
	protocol := protocolOr(port.Protocol)
	number, _ := targetPort(pod, port)
	return slices.ContainsFunc(rule, func(allowed networkingv1.NetworkPolicyPort) bool {
		if allowed.Protocol != nil && *allowed.Protocol != protocol || allowed.Protocol == nil && protocol != corev1.ProtocolTCP {
			return false
		}
		if allowed.Port == nil {
			return true
		}
		if allowed.Port.Type == intstr.String {
			named, ok := namedPort(pod, allowed.Port.StrVal, protocol)
			return ok && named == number
		}
		if allowed.EndPort != nil {
			return number >= allowed.Port.IntVal && number <= *allowed.EndPort
		}
		return number == allowed.Port.IntVal
	})
}

// targetPort is the number the Service's port has on the pod; false when it is
// a name the pod does not have, and the Service sends nothing there.
func targetPort(pod Pod, port *corev1.ServicePort) (int32, bool) {
	switch {
	case port.TargetPort.Type == intstr.String && port.TargetPort.StrVal != "":
		return namedPort(pod, port.TargetPort.StrVal, protocolOr(port.Protocol))
	case port.TargetPort.IntVal != 0:
		return port.TargetPort.IntVal, true
	}
	return port.Port, true
}

func namedPort(pod Pod, name string, protocol corev1.Protocol) (int32, bool) {
	for _, port := range pod.Ports {
		if port.Name == name && protocolOr(port.Protocol) == protocol {
			return port.ContainerPort, true
		}
	}
	return 0, false
}

func protocolOr(protocol corev1.Protocol) corev1.Protocol {
	if protocol == "" {
		return corev1.ProtocolTCP
	}
	return protocol
}

func portName(port *corev1.ServicePort) string {
	if port == nil {
		return ""
	}
	return withProtocol(fmt.Sprint(port.Port), port.Protocol)
}

func withProtocol(port string, protocol corev1.Protocol) string {
	if protocolOr(protocol) == corev1.ProtocolTCP {
		return port
	}
	return port + "/" + string(protocol)
}

// peersOf describes who the rule lets in, and on which ports when no one port
// was asked about.
func peersOf(rule networkingv1.NetworkPolicyIngressRule, anyPort bool) []string {
	suffix := ""
	if !anyPort {
		suffix = " on " + strings.Join(rulePorts(rule.Ports), ", ")
	}
	if len(rule.From) == 0 {
		return []string{"anyone" + suffix}
	}
	out := make([]string, 0, len(rule.From))
	for _, peer := range rule.From {
		out = append(out, describe(peer)+suffix)
	}
	return out
}

func rulePorts(ports []networkingv1.NetworkPolicyPort) []string {
	out := make([]string, 0, len(ports))
	for _, port := range ports {
		protocol := corev1.ProtocolTCP
		if port.Protocol != nil {
			protocol = *port.Protocol
		}
		text := "any port"
		if port.Port != nil {
			text = port.Port.String()
			if port.EndPort != nil {
				text += fmt.Sprintf("-%d", *port.EndPort)
			}
		}
		out = append(out, withProtocol(text, protocol))
	}
	return out
}

func describe(peer networkingv1.NetworkPolicyPeer) string {
	if peer.IPBlock != nil {
		if len(peer.IPBlock.Except) > 0 {
			return peer.IPBlock.CIDR + " except " + strings.Join(peer.IPBlock.Except, ", ")
		}
		return peer.IPBlock.CIDR
	}
	pods := "any pod"
	if !isEmpty(peer.PodSelector) {
		pods = "pods " + selectorText(peer.PodSelector)
	}
	switch {
	case peer.NamespaceSelector == nil:
		return pods + " in this namespace"
	case isEmpty(peer.NamespaceSelector):
		return pods + " in the cluster"
	}
	if name, ok := onlyNamespace(peer.NamespaceSelector); ok {
		return pods + " in namespace " + name
	}
	return pods + " in namespaces " + selectorText(peer.NamespaceSelector)
}

func isEmpty(selector *metav1.LabelSelector) bool {
	return selector == nil || len(selector.MatchLabels) == 0 && len(selector.MatchExpressions) == 0
}

// onlyNamespace is the name of the one namespace the selector is of, by the
// label every namespace has.
func onlyNamespace(selector *metav1.LabelSelector) (string, bool) {
	name, ok := selector.MatchLabels[corev1.LabelMetadataName]
	return name, ok && len(selector.MatchLabels) == 1 && len(selector.MatchExpressions) == 0
}

func selectorText(selector *metav1.LabelSelector) string {
	return strings.ReplaceAll(metav1.FormatLabelSelector(selector), ",", ", ")
}
