// kubeapi.go counts the requests Scout sends to each cluster's Kubernetes API:
// by cluster name, verb and status class, with their latency. The per-cluster
// transport (kubernetes.NewContextualTransport, on every config Scout builds
// for a cluster) reports each round trip; a config built without it wraps
// KubeAPITransport. client-go's own metric hooks are not used: they see a host,
// not the cluster.
package ops

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

var (
	kubeAPIRequests = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "scout_kube_api_requests_total",
		Help: "Requests Scout sent to a cluster's Kubernetes API, by cluster name, verb and status class (1xx…5xx; canceled when the caller gave up, error for no response otherwise).",
	}, []string{TargetClusterLabel, "verb", "code_class"})

	kubeAPIRequestDuration = prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name: "scout_kube_api_request_duration_seconds",
		Help: "Time to the response headers of requests to a cluster's Kubernetes API (a watch: until it is established), by cluster name and verb.",
		// 5ms to about 82s: a LIST of a large or distant cluster takes long.
		Buckets: prometheus.ExponentialBuckets(0.005, 2.5, 12),
	}, []string{TargetClusterLabel, "verb"})
)

// ObserveKubeAPI records one round trip to clusterID's API. resp is nil when
// err is set. Cheap: two label lookups (and, for a GET, parsing its query).
func ObserveKubeAPI(clusterID string, req *http.Request, resp *http.Response, err error, elapsed time.Duration) {
	name := ClusterName(clusterID)
	verb := KubeVerb(req)
	kubeAPIRequests.WithLabelValues(name, verb, codeClass(resp, err)).Inc()
	kubeAPIRequestDuration.WithLabelValues(name, verb).Observe(elapsed.Seconds())
}

// ForgetCluster removes the API series of clusterID, which left: counters
// would otherwise keep its last values for the life of the process. Both the
// name it has now and its id go (series recorded before a namer knew it carry
// the id). A request still in flight may record one more series; the next
// removal of that name takes it.
func ForgetCluster(clusterID string) {
	ForgetClusterName(ClusterName(clusterID))
	ForgetClusterName(clusterID)
}

// ForgetClusterName removes the API series labeled name: the old name of a
// renamed cluster, or the id a cluster was counted under before it had a name.
func ForgetClusterName(name string) {
	if name == "" {
		return
	}
	match := prometheus.Labels{TargetClusterLabel: name}
	kubeAPIRequests.DeletePartialMatch(match)
	kubeAPIRequestDuration.DeletePartialMatch(match)
}

// KubeAPITransport wraps a round tripper so its requests to clusterID count,
// for a config built without the per-cluster contextual transport.
func KubeAPITransport(clusterID string) func(http.RoundTripper) http.RoundTripper {
	return func(base http.RoundTripper) http.RoundTripper {
		return &kubeAPITransport{base: base, clusterID: clusterID}
	}
}

type kubeAPITransport struct {
	base      http.RoundTripper
	clusterID string
}

func (t *kubeAPITransport) RoundTrip(req *http.Request) (*http.Response, error) {
	start := time.Now()
	resp, err := t.base.RoundTrip(req)
	ObserveKubeAPI(t.clusterID, req, resp, err, time.Since(start))
	return resp, err
}

// codeClass is 1xx…5xx for a response, canceled for a request its caller gave
// up (a user who closed the view mid-LIST: no fault of the cluster), error for
// any other request without a response.
func codeClass(resp *http.Response, err error) string {
	if errors.Is(err, context.Canceled) {
		return "canceled"
	}
	if err != nil || resp == nil {
		return "error"
	}
	switch code := resp.StatusCode; {
	case code >= 500:
		return "5xx"
	case code >= 400:
		return "4xx"
	case code >= 300:
		return "3xx"
	case code >= 200:
		return "2xx"
	default:
		return "1xx" // 101 Switching Protocols: exec, port-forward
	}
}

// KubeVerb names the API verb of a request: watch, list, get, create, update,
// patch, delete, or other. A GET is a list when its path ends at a resource
// collection (/api/v1/pods, /apis/apps/v1/namespaces/n/deployments), a get
// otherwise (an object, a subresource, discovery).
func KubeVerb(req *http.Request) string {
	switch req.Method {
	case http.MethodPost:
		return "create"
	case http.MethodPut:
		return "update"
	case http.MethodPatch:
		return "patch"
	case http.MethodDelete:
		return "delete"
	case http.MethodGet:
	default:
		return "other"
	}
	if w := req.URL.Query().Get("watch"); w == "true" || w == "1" {
		return "watch"
	}
	if isCollectionPath(req.URL.Path) {
		return "list"
	}
	return "get"
}

// isCollectionPath reports whether path names a resource collection:
// /api/v1/<resource>, /apis/<group>/<version>/<resource>, either with a
// namespaces/<name> prefix before the resource.
func isCollectionPath(path string) bool {
	segments := strings.Split(strings.Trim(path, "/"), "/")
	switch {
	case len(segments) >= 2 && segments[0] == "api":
		segments = segments[2:]
	case len(segments) >= 3 && segments[0] == "apis":
		segments = segments[3:]
	default:
		return false
	}
	if len(segments) >= 3 && segments[0] == "namespaces" {
		segments = segments[2:]
	}
	return len(segments) == 1 && segments[0] != ""
}
