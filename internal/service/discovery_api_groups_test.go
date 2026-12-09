// discovery_api_groups_test.go covers DiscoveryService.GetApiGroups: the
// fold of a discovery snapshot into groups, the gate (not visible, not a
// kubeconfig context, not ready) and the mapping of a failed discovery fill.
package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/clusteraccess"
	"vortilis.com/vorpilot/internal/kubernetes"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// fakePreferredResources serves a fixed discovery document.
type fakePreferredResources struct {
	lists []*metav1.APIResourceList
}

func (f fakePreferredResources) ServerPreferredResources() ([]*metav1.APIResourceList, error) {
	return f.lists, nil
}

// apiGroupsClusterManager is a DiscoveryCacheProvider that also serves
// GetApiGroups (apiGroupsSource).
type apiGroupsClusterManager struct {
	mockClusterManager
	accessErr error
	cluster   *kubernetes.Cluster
	ensureErr error
	ensured   int
}

func (m *apiGroupsClusterManager) CheckAccess(context.Context, string) error { return m.accessErr }

func (m *apiGroupsClusterManager) GetClusterByName(string) (*kubernetes.Cluster, bool) {
	return m.cluster, m.cluster != nil
}

func (m *apiGroupsClusterManager) EnsureDiscoveryCache(context.Context, string) (*kubernetes.DiscoveryCache, error) {
	m.ensured++
	if m.ensureErr != nil {
		return nil, m.ensureErr
	}
	return m.cache, nil
}

func newAPIGroupsTestService(t *testing.T, cm DiscoveryCacheProvider) *DiscoveryService {
	t.Helper()
	logger, err := logpkg.New(&logpkg.Config{Level: "ERROR", Format: "text", Output: "stdout"})
	if err != nil {
		t.Fatalf("logger: %v", err)
	}
	return NewDiscoveryService(cm, nil, 30*time.Second, logger)
}

func filledDiscoveryCache(t *testing.T) *kubernetes.DiscoveryCache {
	t.Helper()
	logger, err := logpkg.New(&logpkg.Config{Level: "ERROR", Format: "text", Output: "stdout"})
	if err != nil {
		t.Fatalf("logger: %v", err)
	}
	cache := kubernetes.NewDiscoveryCache("c1", logger)
	err = cache.UpdateFromCluster(fakePreferredResources{lists: []*metav1.APIResourceList{
		{GroupVersion: "v1", APIResources: []metav1.APIResource{
			{Name: "pods", Kind: "Pod", Namespaced: true, Verbs: []string{"list"}},
			{Name: "pods/log", Kind: "Pod", Namespaced: true, Verbs: []string{"get"}},
			{Name: "nodes", Kind: "Node", Verbs: []string{"list"}},
		}},
		{GroupVersion: "cert-manager.io/v1", APIResources: []metav1.APIResource{
			{Name: "certificates", Kind: "Certificate", Namespaced: true, Verbs: []string{"list"}},
		}},
		{GroupVersion: "metrics.k8s.io/v1beta1", APIResources: []metav1.APIResource{
			{Name: "nodes", Kind: "NodeMetrics", Verbs: []string{"list"}},
			{Name: "pods", Kind: "PodMetrics", Namespaced: true, Verbs: []string{"list"}},
		}},
	}})
	if err != nil {
		t.Fatalf("UpdateFromCluster: %v", err)
	}
	return cache
}

func TestGetApiGroups_FoldsSnapshotByGroup(t *testing.T) {
	cm := &apiGroupsClusterManager{
		mockClusterManager: mockClusterManager{cache: filledDiscoveryCache(t)},
		cluster:            &kubernetes.Cluster{Status: pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY},
	}
	resp, err := newAPIGroupsTestService(t, cm).GetApiGroups(context.Background(), &pbv1.GetApiGroupsRequest{ClusterId: "c1"})
	if err != nil {
		t.Fatalf("GetApiGroups: %v", err)
	}
	want := []struct {
		name, version string
		count         int32
	}{
		{"", "v1", 2}, // pods/log is a subresource
		{"cert-manager.io", "v1", 1},
		{"metrics.k8s.io", "v1beta1", 2},
	}
	if len(resp.Groups) != len(want) {
		t.Fatalf("got %d groups, want %d: %v", len(resp.Groups), len(want), resp.Groups)
	}
	for i, w := range want {
		g := resp.Groups[i]
		if g.Name != w.name || g.Version != w.version || g.ResourceCount != w.count {
			t.Errorf("group %d = {%q %q %d}, want {%q %q %d}", i, g.Name, g.Version, g.ResourceCount, w.name, w.version, w.count)
		}
	}
	if resp.UpdatedAt == nil {
		t.Error("UpdatedAt is nil for a filled cache")
	}
}

func TestGetApiGroups_Gate(t *testing.T) {
	healthy := &kubernetes.Cluster{Status: pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY}
	tests := []struct {
		name      string
		cm        *apiGroupsClusterManager
		wantCode  codes.Code
		wantFetch bool
	}{
		{"hidden from the caller", &apiGroupsClusterManager{accessErr: errors.New("hidden"), cluster: healthy}, codes.NotFound, false},
		{"visibility not loaded", &apiGroupsClusterManager{accessErr: clusteraccess.ErrVisibilityNotLoaded, cluster: healthy}, codes.Unavailable, false},
		{"not a kubeconfig context", &apiGroupsClusterManager{}, codes.NotFound, false},
		{"unverified", &apiGroupsClusterManager{cluster: &kubernetes.Cluster{Status: pbv1.ClusterStatus_CLUSTER_STATUS_UNVERIFIED}}, codes.FailedPrecondition, false},
		{"unhealthy", &apiGroupsClusterManager{cluster: &kubernetes.Cluster{Status: pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY}}, codes.FailedPrecondition, false},
		{"discovery fails", &apiGroupsClusterManager{cluster: healthy, ensureErr: errors.New("dial tcp: connection refused")}, codes.Internal, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := newAPIGroupsTestService(t, tt.cm).GetApiGroups(context.Background(), &pbv1.GetApiGroupsRequest{ClusterId: "c1"})
			if status.Code(err) != tt.wantCode {
				t.Fatalf("code = %v, want %v: %v", status.Code(err), tt.wantCode, err)
			}
			if fetched := tt.cm.ensured > 0; fetched != tt.wantFetch {
				t.Errorf("discovery fill attempted = %v, want %v", fetched, tt.wantFetch)
			}
		})
	}
}

func TestGetApiGroups_RequiresClusterID(t *testing.T) {
	_, err := newAPIGroupsTestService(t, &apiGroupsClusterManager{}).GetApiGroups(context.Background(), &pbv1.GetApiGroupsRequest{})
	if status.Code(err) != codes.InvalidArgument {
		t.Fatalf("code = %v, want InvalidArgument", status.Code(err))
	}
}

func TestGetApiGroups_UnimplementedWithoutSource(t *testing.T) {
	// A provider that cannot check readiness never serves groups.
	_, err := newAPIGroupsTestService(t, &mockClusterManager{}).GetApiGroups(context.Background(), &pbv1.GetApiGroupsRequest{ClusterId: "c1"})
	if status.Code(err) != codes.Unimplemented {
		t.Fatalf("code = %v, want Unimplemented", status.Code(err))
	}
}
