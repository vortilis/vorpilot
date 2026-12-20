// collect_backend_service.go: what a backend's Service is, read once per
// Service (collect_backends.go). It exists or not; without a selector it is
// served from outside the cluster; with one, its EndpointSlices tell whether
// a pod is ready behind it and on which ports — where the API server sends
// its call — and only when they hold no endpoint at all does a list of one
// pod tell "selects no pods" from "none is ready". A webhook or conversion
// also needs a Service the API server can call: not headless (except where
// it routes to endpoints, aggregatorRouting), with the port it names, a
// ready endpoint on that port.
//
// Where EndpointSlices cannot be listed (refused in a namespace, or an API
// the cluster lacks), the Service is judged by its pods as before readiness
// was read: any pod serves; the coverage says so.
package upgrade

import (
	"context"
	"fmt"
	"strings"

	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
)

// maxBackendServices bounds the Services followed: each costs a GET and a
// list of EndpointSlices, and a list of one pod when they hold no endpoint.
const maxBackendServices = 200

// sliceLimit is the one page of a Service's EndpointSlices read: one slice per
// address family, another past each 100 endpoints. A Service with more is
// taken as served: one that large is not what this check looks for.
const sliceLimit = 10

// serviceState is what a Service was found to be: served from outside the
// cluster, gone or without a ready pod (missing), or what a webhook's call
// needs of it.
type serviceState struct {
	missing BackendMissing
	outside bool
	// headless: the API server does not call a Service without a cluster IP.
	headless bool
	// ports are the Service's port names by number.
	ports map[int32]string
	// readyPorts are the port names a ready endpoint serves; nil when not
	// known per port (EndpointSlices past one page, or not readable).
	readyPorts map[string]bool
}

// verdict is why nothing serves a backend of kind calling port on platform,
// MissingNone when something does, and for MissingUnreachable why the API
// server cannot reach it. An APIService's port is the API server's to judge:
// its Available condition, read before the Service was.
func (s serviceState) verdict(kind BackendKind, port int32, platform Platform) (BackendMissing, string) {
	if s.missing != MissingNone || kind == BackendAPIService {
		return s.missing, ""
	}
	if s.headless && !aggregatorRouting(platform) {
		return MissingUnreachable, "the Service is headless"
	}
	name, ok := s.ports[port]
	if !ok {
		return MissingUnreachable, fmt.Sprintf("the Service has no port %d", port)
	}
	if s.readyPorts != nil && !s.readyPorts[name] {
		return MissingUnreachable, fmt.Sprintf("no ready pod serves the Service's port %d", port)
	}
	return MissingNone, ""
}

// aggregatorRouting: the platform's API server calls webhooks, conversions
// and aggregated APIs at a ready endpoint of the Service rather than at its
// cluster IP (k3s, and RKE2 built on it, set --enable-aggregator-routing), so
// a headless Service works there. Such a call also skips endpoints that are
// only serving while they terminate; the check still counts those, as the
// cluster IP path through kube-proxy does elsewhere.
func aggregatorRouting(platform Platform) bool {
	return platform == PlatformK3s || platform == PlatformRKE2
}

// backendResolver follows Services, each once, up to maxBackendServices of
// them.
type backendResolver struct {
	ctx   context.Context
	src   Sources
	cache map[string]serviceState
	// unread are the Services past the bound or that could not be followed;
	// firstFailure says why the first of the latter could not.
	unread       map[string]bool
	skipped      int
	failures     int
	firstFailure Coverage
	// noSlices are the namespaces whose EndpointSlices cannot be listed:
	// their Services are judged by their pods. slicesRefused and slicesAbsent
	// say why, for the coverage.
	noSlices                    map[string]bool
	slicesRefused, slicesAbsent bool
	// judged counts the APIServices their condition judged without a
	// Service followed: the check ran for them.
	judged int
}

func newBackendResolver(ctx context.Context, src Sources) *backendResolver {
	return &backendResolver{ctx: ctx, src: src, cache: map[string]serviceState{}, unread: map[string]bool{}, noSlices: map[string]bool{}}
}

// resolve is what service is; ok=false when it was not followed.
func (r *backendResolver) resolve(service string) (serviceState, bool) {
	if state, seen := r.cache[service]; seen {
		return state, true
	}
	if r.unread[service] {
		return serviceState{}, false
	}
	if len(r.cache)+r.failures >= maxBackendServices {
		r.unread[service] = true
		r.skipped++
		return serviceState{}, false
	}
	state, err := r.follow(service)
	if err != nil {
		r.unread[service] = true
		if r.failures == 0 {
			r.firstFailure = coverageOf(err, "follow the Service "+service)
		}
		r.failures++
		return serviceState{}, false
	}
	r.cache[service] = state
	return state, true
}

// follow reads service, then whether a pod is ready behind it.
func (r *backendResolver) follow(service string) (serviceState, error) {
	namespace, name, _ := strings.Cut(service, "/")
	svc, err := r.src.Core.CoreV1().Services(namespace).Get(r.ctx, name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return serviceState{missing: MissingService}, nil
	}
	if err != nil {
		return serviceState{}, err
	}
	// An ExternalName Service is called at its name: nothing in the cluster
	// serves it, selector or not.
	if len(svc.Spec.Selector) == 0 || svc.Spec.Type == corev1.ServiceTypeExternalName {
		return serviceState{outside: true}, nil
	}
	state := serviceState{headless: svc.Spec.ClusterIP == corev1.ClusterIPNone, ports: map[int32]string{}}
	for _, port := range svc.Spec.Ports {
		// The API server takes the first port of a number (TCP and UDP may share one).
		if _, seen := state.ports[port.Port]; !seen {
			state.ports[port.Port] = port.Name
		}
	}
	slicesRead, judged, err := r.judgeBySlices(namespace, name, &state)
	if err != nil {
		return serviceState{}, err
	}
	if judged {
		return state, nil
	}
	pods, err := r.src.Metadata.Resource(podsGVR).Namespace(namespace).List(r.ctx, metav1.ListOptions{
		LabelSelector: labels.SelectorFromSet(svc.Spec.Selector).String(), Limit: 1,
	})
	switch {
	case err != nil && slicesRead:
		// No endpoint is behind it whatever the pods are: nothing serves it.
		state.missing = MissingReady
	case err != nil:
		return serviceState{}, err
	case len(pods.Items) == 0:
		state.missing = MissingPods
	case slicesRead:
		state.missing = MissingReady // pods without an address: pending, or ended
	}
	return state, nil
}

// judgeBySlices sets state from the Service's EndpointSlices. read: they
// could be read (not refused or absent in namespace, which is then
// remembered); judged: they told — something serves, or there are endpoints
// and none is ready (endpoints are pods with an address, so no pod list is
// needed).
func (r *backendResolver) judgeBySlices(namespace, service string, state *serviceState) (read, judged bool, err error) {
	if r.noSlices[namespace] {
		return false, false, nil
	}
	readyPorts, served, endpoints, err := r.readySlices(namespace, service)
	switch {
	case apierrors.IsForbidden(err):
		r.noSlices[namespace], r.slicesRefused = true, true
		return false, false, nil
	case apierrors.IsNotFound(err):
		r.noSlices[namespace], r.slicesAbsent = true, true
		return false, false, nil
	case err != nil:
		return false, false, err
	case served:
		state.readyPorts = readyPorts
		return true, true, nil
	case endpoints > 0:
		state.missing = MissingReady
		return true, true, nil
	}
	return true, false, nil
}

// readySlices reads one page of the Service's EndpointSlices: the port names
// a serving endpoint stands behind, whether something serves (a ready
// endpoint, or more slices than the page holds) and how many endpoints there
// are.
func (r *backendResolver) readySlices(namespace, service string) (map[string]bool, bool, int, error) {
	list, err := r.src.Core.DiscoveryV1().EndpointSlices(namespace).List(r.ctx, metav1.ListOptions{
		LabelSelector: discoveryv1.LabelServiceName + "=" + service, Limit: sliceLimit,
	})
	if err != nil {
		return nil, false, 0, err
	}
	if list.Continue != "" {
		return nil, true, 0, nil
	}
	readyPorts := map[string]bool{}
	served, endpoints := false, 0
	for i := range list.Items {
		slice := &list.Items[i]
		endpoints += len(slice.Endpoints)
		if !slicesServe(slice) {
			continue
		}
		// Ready pods serve, whatever port: a slice without the port a
		// webhook calls (its pods lack the named targetPort) is the verdict's
		// to tell, not "no pod is ready".
		served = true
		for _, port := range slice.Ports {
			name := ""
			if port.Name != nil {
				name = *port.Name
			}
			readyPorts[name] = true
		}
	}
	return readyPorts, served, endpoints, nil
}

// slicesServe: an endpoint of slice takes calls — ready (unset reads as
// ready), or still serving while it terminates, as kube-proxy falls back to
// when nothing is ready (a one-pod webhook's rollout).
func slicesServe(slice *discoveryv1.EndpointSlice) bool {
	for _, endpoint := range slice.Endpoints {
		conditions := endpoint.Conditions
		if conditions.Ready == nil || *conditions.Ready {
			return true
		}
		if conditions.Terminating != nil && *conditions.Terminating && (conditions.Serving == nil || *conditions.Serving) {
			return true
		}
	}
	return false
}

// coverage: checked when every list was read and every Service followed with
// its EndpointSlices; partial otherwise, with why; the first failure's state
// when nothing could be checked — no Service followed and no APIService
// judged by its condition, and every Service there was failed, or no list
// was read.
func (r *backendResolver) coverage(failed []Coverage, read bool) Coverage {
	followed := len(r.cache)
	coverage := Coverage{State: CoverageChecked, Scanned: followed, Total: followed + len(r.unread)}
	var notes []string
	for _, part := range failed {
		notes = append(notes, sentence(part.Note))
	}
	if r.failures > 0 {
		notes = append(notes, fmt.Sprintf("%d %s not followed: %s", r.failures, plural(r.failures, "Service was", "Services were"),
			lower(sentence(r.firstFailure.Note))))
	}
	if r.skipped > 0 {
		notes = append(notes, fmt.Sprintf("Only the first %d Services were followed.", maxBackendServices))
	}
	if r.slicesRefused {
		notes = append(notes, "No permission to list EndpointSlices: pods that are not ready count as serving.")
	}
	if r.slicesAbsent {
		notes = append(notes, "The cluster serves no EndpointSlices: pods that are not ready count as serving.")
	}
	if len(notes) == 0 {
		return coverage
	}
	coverage.State = CoveragePartial
	if followed == 0 && r.judged == 0 {
		switch {
		case r.failures > 0:
			coverage.State = r.firstFailure.State
		case !read && len(failed) > 0 && failed[0].State != CoveragePartial:
			coverage.State = failed[0].State
		}
	}
	coverage.Note = strings.Join(notes, " ")
	return coverage
}
