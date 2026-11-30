// node_identity_test.go pins the caller identity for ExecuteNodeAction:
// cordon / uncordon / drain build their typed client and select their nodes
// with the caller's identity (impersonation is stamped, the visibility gate
// judges the caller), a hidden cluster answers exactly like an absent one, an
// identity-less (system / Desktop / CE) call is unchanged, and cancelling the
// stream once the action runs neither stops it nor changes the processed set.
//
// The cluster is a fake Kubernetes API over httptest, not
// fake.NewSimpleClientset: only a real HTTP round trip carries the
// Impersonate-* headers and honours (or ignores) the request context, which is
// exactly what these tests must observe.
package operations

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/status"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/client-go/rest"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/clusteraccess"
	"vortilis.com/vorpilot/internal/config"
	"vortilis.com/vorpilot/internal/identity"
	"vortilis.com/vorpilot/internal/kubernetes"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

const (
	idTestUser     = "alice@example.com"
	idTestSelector = "role=worker"
)

var idTestGroups = []string{"dev", "ops"}

// apiRequest is what the fake API server saw: the call and the identity the
// client impersonated (empty user = Scout's own credentials).
type apiRequest struct {
	method string
	path   string
	user   string
	groups []string
}

// fakeNodeAPI serves the node / pod endpoints cordon, uncordon and drain use.
// Evicting or deleting a pod removes it at once, so a drain's wait phase ends
// on its first poll.
type fakeNodeAPI struct {
	mu       sync.Mutex
	nodes    map[string]*corev1.Node
	pods     map[string]*corev1.Pod // namespace/name
	requests []apiRequest
	// onRequest runs before the request is served (outside the lock).
	onRequest func(r *http.Request)
}

func newFakeNodeAPI(t *testing.T, unschedulable bool) (*fakeNodeAPI, *httptest.Server) {
	t.Helper()
	api := &fakeNodeAPI{nodes: map[string]*corev1.Node{}, pods: map[string]*corev1.Pod{}}
	for _, name := range []string{"n1", "n2"} {
		api.nodes[name] = &corev1.Node{
			TypeMeta:   metav1.TypeMeta{Kind: "Node", APIVersion: "v1"},
			ObjectMeta: metav1.ObjectMeta{Name: name, Labels: map[string]string{"role": "worker"}},
			Spec:       corev1.NodeSpec{Unschedulable: unschedulable},
		}
	}
	// Only n1 runs a pod: the drain of n1 evicts and waits, n2 has nothing.
	api.pods["default/p1"] = &corev1.Pod{
		TypeMeta:   metav1.TypeMeta{Kind: "Pod", APIVersion: "v1"},
		ObjectMeta: metav1.ObjectMeta{Name: "p1", Namespace: "default"},
		Spec:       corev1.PodSpec{NodeName: "n1"},
	}
	server := httptest.NewServer(http.HandlerFunc(api.serve))
	t.Cleanup(server.Close)
	return api, server
}

func (a *fakeNodeAPI) serve(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	a.requests = append(a.requests, apiRequest{
		method: r.Method, path: r.URL.Path,
		user: r.Header.Get("Impersonate-User"), groups: r.Header.Values("Impersonate-Group"),
	})
	hook := a.onRequest
	a.mu.Unlock()
	if hook != nil {
		hook(r)
	}

	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	a.mu.Lock()
	defer a.mu.Unlock()
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/nodes":
		a.listNodes(w, r)
	case len(parts) == 4 && parts[2] == "nodes":
		a.serveNode(w, r, parts[3])
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/pods":
		a.listPods(w, r)
	case len(parts) >= 6 && parts[2] == "namespaces" && parts[4] == "pods" &&
		(r.Method == http.MethodDelete || (len(parts) == 7 && parts[6] == "eviction")):
		delete(a.pods, parts[3]+"/"+parts[5])
		writeJSON(w, http.StatusCreated, &metav1.Status{
			TypeMeta: metav1.TypeMeta{Kind: "Status", APIVersion: "v1"}, Status: metav1.StatusSuccess,
		})
	default:
		writeNotFound(w, r.URL.Path)
	}
}

func (a *fakeNodeAPI) listNodes(w http.ResponseWriter, r *http.Request) {
	selector, err := labels.Parse(r.URL.Query().Get("labelSelector"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, &metav1.Status{Status: metav1.StatusFailure, Code: http.StatusBadRequest})
		return
	}
	list := &corev1.NodeList{TypeMeta: metav1.TypeMeta{Kind: "NodeList", APIVersion: "v1"}}
	for _, name := range []string{"n1", "n2"} {
		if node := a.nodes[name]; node != nil && selector.Matches(labels.Set(node.Labels)) {
			list.Items = append(list.Items, *node)
		}
	}
	writeJSON(w, http.StatusOK, list)
}

func (a *fakeNodeAPI) serveNode(w http.ResponseWriter, r *http.Request, name string) {
	node := a.nodes[name]
	if node == nil {
		writeNotFound(w, name)
		return
	}
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, node)
	case http.MethodPut:
		updated := &corev1.Node{}
		if err := json.NewDecoder(r.Body).Decode(updated); err != nil {
			writeJSON(w, http.StatusBadRequest, &metav1.Status{Status: metav1.StatusFailure, Code: http.StatusBadRequest})
			return
		}
		updated.TypeMeta = metav1.TypeMeta{Kind: "Node", APIVersion: "v1"}
		a.nodes[name] = updated
		writeJSON(w, http.StatusOK, updated)
	default:
		writeNotFound(w, name)
	}
}

func (a *fakeNodeAPI) listPods(w http.ResponseWriter, r *http.Request) {
	nodeName := strings.TrimPrefix(r.URL.Query().Get("fieldSelector"), "spec.nodeName=")
	list := &corev1.PodList{TypeMeta: metav1.TypeMeta{Kind: "PodList", APIVersion: "v1"}}
	for _, pod := range a.pods {
		if pod.Spec.NodeName == nodeName {
			list.Items = append(list.Items, *pod)
		}
	}
	writeJSON(w, http.StatusOK, list)
}

func writeJSON(w http.ResponseWriter, code int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(body)
}

func writeNotFound(w http.ResponseWriter, what string) {
	writeJSON(w, http.StatusNotFound, &metav1.Status{
		TypeMeta: metav1.TypeMeta{Kind: "Status", APIVersion: "v1"},
		Status:   metav1.StatusFailure, Code: http.StatusNotFound, Reason: metav1.StatusReasonNotFound,
		Message: what + " not found",
	})
}

func (a *fakeNodeAPI) setOnRequest(hook func(r *http.Request)) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.onRequest = hook
}

func (a *fakeNodeAPI) seen() []apiRequest {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]apiRequest(nil), a.requests...)
}

func (a *fakeNodeAPI) unschedulable(name string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.nodes[name].Spec.Unschedulable
}

func (a *fakeNodeAPI) podCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.pods)
}

// gateRecorder is a visibility gate that records the identity it judged and
// hides "prod" from identified callers when hide is set (the production
// contract: no identity → visible).
type gateRecorder struct {
	mu    sync.Mutex
	users []string
	hide  bool
}

func (g *gateRecorder) Check(ctx context.Context, key clusteraccess.Key) clusteraccess.Outcome {
	user := identity.UserFromContext(ctx)
	g.mu.Lock()
	defer g.mu.Unlock()
	g.users = append(g.users, user)
	if g.hide && user != "" && key.ID == "prod" {
		return clusteraccess.OutcomeInvisible
	}
	return clusteraccess.OutcomeVisible
}

func (g *gateRecorder) seen() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]string(nil), g.users...)
}

// newIdentityNodeHandler is a NodeHandler over the real operation handler and
// client pool, on a ClusterManager whose context name points at host and whose
// deployment would impersonate (standalone, an extension that acts as the caller).
func newIdentityNodeHandler(t *testing.T, contextName, host string, gate kubernetes.AccessGate) *NodeHandler {
	t.Helper()
	log, err := logpkg.New(&logpkg.Config{Level: "ERROR", Format: "text", Output: "stdout"})
	require.NoError(t, err)
	restConfig := &rest.Config{Host: host, ContentConfig: rest.ContentConfig{ContentType: "application/json"}}
	cm, err := kubernetes.NewClusterManagerWithConfig(restConfig, contextName)
	require.NoError(t, err)
	t.Cleanup(func() { _ = cm.Stop() })
	cm.SetAppConfig(&config.Config{})
	cm.SetCallerCredential(testCallerCredential{})
	if gate != nil {
		cm.SetAccessGate(gate)
	}
	pool := kubernetes.NewClientPool(log)
	t.Cleanup(pool.Stop)
	return NewNodeHandler(NewOperationHandler(pool, cm, "scout-test", log), log, nil)
}

func identityCtx() context.Context {
	return identity.ContextWithIdentity(context.Background(), idTestUser, idTestGroups)
}

func nodeActionRequest(action pbv1.NodeActionRequest_ActionType) *pbv1.NodeActionRequest {
	return &pbv1.NodeActionRequest{
		ClusterId: "prod", Action: action,
		TargetSelector: &pbv1.NodeActionRequest_LabelSelector{LabelSelector: idTestSelector},
	}
}

// nodeActionCase is one action with its starting node state and the requests
// only that action makes.
type nodeActionCase struct {
	action        pbv1.NodeActionRequest_ActionType
	unschedulable bool // node state before the action
	wantCalls     []string
}

func nodeActionCases() map[string]nodeActionCase {
	return map[string]nodeActionCase{
		"cordon": {action: pbv1.NodeActionRequest_CORDON,
			wantCalls: []string{"GET /api/v1/nodes", "PUT /api/v1/nodes/n1", "PUT /api/v1/nodes/n2"}},
		"uncordon": {action: pbv1.NodeActionRequest_UNCORDON, unschedulable: true,
			wantCalls: []string{"GET /api/v1/nodes", "PUT /api/v1/nodes/n1", "PUT /api/v1/nodes/n2"}},
		"drain": {action: pbv1.NodeActionRequest_DRAIN,
			wantCalls: []string{"GET /api/v1/nodes", "PUT /api/v1/nodes/n1", "GET /api/v1/pods",
				"POST /api/v1/namespaces/default/pods/p1/eviction", "PUT /api/v1/nodes/n2"}},
	}
}

func callsOf(requests []apiRequest) []string {
	calls := make([]string, 0, len(requests))
	for _, request := range requests {
		calls = append(calls, request.method+" "+request.path)
	}
	return calls
}

// assertBothNodesProcessed checks the full outcome: both nodes SUCCESS, the
// summary 2 / 0, and the cluster state the action leaves.
func assertBothNodesProcessed(t *testing.T, tc nodeActionCase, api *fakeNodeAPI, stream *mockNodeStream) {
	t.Helper()
	final := map[string]pbv1.NodeStatusUpdate_Status{}
	var summary *pbv1.JobSummary
	for _, update := range stream.updates {
		if s := update.GetNodeStatus(); s != nil {
			final[s.NodeName] = s.Status
		}
		if s := update.GetSummary(); s != nil {
			summary = s
		}
	}
	assert.Equal(t, map[string]pbv1.NodeStatusUpdate_Status{
		"n1": pbv1.NodeStatusUpdate_SUCCESS, "n2": pbv1.NodeStatusUpdate_SUCCESS,
	}, final, "processed nodes")
	require.NotNil(t, summary, "summary sent")
	assert.Equal(t, int32(2), summary.TotalTargets)
	assert.Equal(t, int32(2), summary.Successful)
	assert.Equal(t, int32(0), summary.Failed)
	wantUnschedulable := tc.action != pbv1.NodeActionRequest_UNCORDON
	assert.Equal(t, wantUnschedulable, api.unschedulable("n1"), "n1 schedulability")
	assert.Equal(t, wantUnschedulable, api.unschedulable("n2"), "n2 schedulability")
	if tc.action == pbv1.NodeActionRequest_DRAIN {
		assert.Zero(t, api.podCount(), "drain evicted every pod")
	}
}

// TestNodeAction_IdentityReachesClientConstruction: with an OIDC identity on
// the stream, every API call of cordon / uncordon / drain — node selection and
// each per-node call — carries the caller's impersonation, and the visibility
// gate judged the caller. Without an identity (system, Desktop, Server CE) the
// same action runs on Scout's own credentials, as before D7.
func TestNodeAction_IdentityReachesClientConstruction(t *testing.T) {
	for name, tc := range nodeActionCases() {
		for _, identified := range []bool{true, false} {
			variant := name + "/system"
			if identified {
				variant = name + "/identity"
			}
			t.Run(variant, func(t *testing.T) {
				t.Parallel()
				api, server := newFakeNodeAPI(t, tc.unschedulable)
				gate := &gateRecorder{}
				nh := newIdentityNodeHandler(t, "prod", server.URL, gate)
				ctx, wantUser, wantGroups := context.Background(), "", []string(nil)
				if identified {
					ctx, wantUser, wantGroups = identityCtx(), idTestUser, idTestGroups
				}
				stream := &mockNodeStream{ctx: ctx}

				require.NoError(t, nh.Execute(nodeActionRequest(tc.action), stream))

				requests := api.seen()
				assert.Subset(t, callsOf(requests), tc.wantCalls, "the action reached the cluster")
				for _, request := range requests {
					assert.Equal(t, wantUser, request.user, "impersonated user of %s %s", request.method, request.path)
					assert.Equal(t, wantGroups, request.groups, "impersonated groups of %s %s", request.method, request.path)
				}
				users := gate.seen()
				require.NotEmpty(t, users, "the visibility gate was consulted")
				for _, user := range users {
					assert.Equal(t, wantUser, user, "identity the gate judged")
				}
				assertBothNodesProcessed(t, tc, api, stream)
			})
		}
	}
}

// TestNodeAction_HiddenClusterAnswersAsAbsent: for a cluster the policy hides
// from the caller, every node action answers exactly like a kubeconfig context
// that does not exist, sends nothing and never reaches the cluster.
func TestNodeAction_HiddenClusterAnswersAsAbsent(t *testing.T) {
	for name, tc := range nodeActionCases() {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			api, server := newFakeNodeAPI(t, tc.unschedulable)
			hidden := newIdentityNodeHandler(t, "prod", server.URL, &gateRecorder{hide: true})
			absent := newIdentityNodeHandler(t, "other", server.URL, nil)

			gotStream := &mockNodeStream{ctx: identityCtx()}
			got := hidden.Execute(nodeActionRequest(tc.action), gotStream)
			wantStream := &mockNodeStream{ctx: identityCtx()}
			want := absent.Execute(nodeActionRequest(tc.action), wantStream)

			require.Error(t, want, "absent cluster")
			assert.Equal(t, status.Code(want), status.Code(got), "code: absent %v, hidden %v", want, got)
			assert.Equal(t, status.Convert(want).Message(), status.Convert(got).Message(), "message")
			assert.Empty(t, gotStream.updates, "nothing sent for a hidden cluster")
			assert.Empty(t, wantStream.updates, "nothing sent for an absent cluster")
			assert.Empty(t, api.seen(), "the hidden cluster was never reached")
		})
	}
}

// TestNodeAction_StreamCancelDoesNotStopAction: the stream is cancelled while
// the action runs — during node selection, or during the first node's work
// (its cordon update, or its pod eviction for drain). The action still
// processes exactly the nodes it would have: a node action must not stop
// halfway (Desktop cancels the running action when the next one starts,
// gRPC-Web aborts after 60 s without an update).
func TestNodeAction_StreamCancelDoesNotStopAction(t *testing.T) {
	cases := map[string]struct {
		action   string
		cancelOn string // "METHOD path" whose arrival cancels the stream
	}{
		"cordon/during-selection":    {action: "cordon", cancelOn: "GET /api/v1/nodes"},
		"cordon/during-first-node":   {action: "cordon", cancelOn: "PUT /api/v1/nodes/n1"},
		"uncordon/during-first-node": {action: "uncordon", cancelOn: "PUT /api/v1/nodes/n1"},
		"drain/during-selection":     {action: "drain", cancelOn: "GET /api/v1/nodes"},
		"drain/during-eviction":      {action: "drain", cancelOn: "POST /api/v1/namespaces/default/pods/p1/eviction"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			tc := nodeActionCases()[c.action]
			api, server := newFakeNodeAPI(t, tc.unschedulable)
			nh := newIdentityNodeHandler(t, "prod", server.URL, nil)
			ctx, cancel := context.WithCancel(identityCtx())
			defer cancel()

			var once sync.Once
			cancelled := make(chan struct{})
			api.setOnRequest(func(r *http.Request) {
				if r.Method+" "+r.URL.Path != c.cancelOn {
					return
				}
				once.Do(func() {
					cancel()
					close(cancelled)
					// A client bound to the stream context aborts this request
					// now; give it the time to do so before answering.
					select {
					case <-r.Context().Done():
					case <-time.After(300 * time.Millisecond):
					}
				})
			})
			stream := &mockNodeStream{ctx: ctx}

			require.NoError(t, nh.Execute(nodeActionRequest(tc.action), stream))

			select {
			case <-cancelled:
			default:
				t.Fatalf("the stream was never cancelled (no %s)", c.cancelOn)
			}
			require.Error(t, ctx.Err(), "stream context cancelled mid-action")
			assert.Subset(t, callsOf(api.seen()), tc.wantCalls, "every call of the action was made")
			assertBothNodesProcessed(t, tc, api, stream)
		})
	}
}
