// helm_running_test.go pins when an operation on a release counts as still
// running (helm_running.go): a pending-* or uninstalling record within the
// operation timeout plus the margin of its start when it has no hooks, within
// three timeouts of its latest hook start when it has; never the record this
// replica's own ended operation left; the refusal of rollback, uninstall and
// mapping over such a record and while this replica runs one, wired into the
// plan and the run; and the page's flag, read through fake release Secrets.
package service

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	kubefake "k8s.io/client-go/kubernetes/fake"
	metadatafake "k8s.io/client-go/metadata/fake"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/core/helm"
	"vortilis.com/vorpilot/internal/core/helm/ops"
)

var runningNow = time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)

const testKey = "c1/apps/web"

// record is a latest record in status whose operation started ago before
// runningNow (both timestamps set, InFlight picks the right one).
func record(status string, ago time.Duration) *helm.Release {
	at := helm.Time{Time: runningNow.Add(-ago)}
	return &helm.Release{Version: 4, Info: helm.Info{Status: status, LastDeployed: at, Deleted: at}}
}

// withHook adds a hook that started ago before runningNow.
func withHook(r *helm.Release, ago time.Duration) *helm.Release {
	r.Hooks = append(r.Hooks, helm.Hook{Name: "migrate", LastRun: helm.LastRun{StartedAt: helm.Time{Time: runningNow.Add(-ago)}}})
	return r
}

func TestMayBeRunning(t *testing.T) {
	s := NewHelmService(nil, nil, nil, WithHelmOperationTimeout(5*time.Minute))
	plain := 5*time.Minute + runningMargin
	hooked := 3*5*time.Minute + runningMargin
	cases := []struct {
		name string
		rel  *helm.Release
		want bool
	}{
		{"young pending-upgrade", record("pending-upgrade", time.Minute), true},
		{"no hooks: just inside timeout+margin", record("pending-upgrade", plain-time.Second), true},
		{"no hooks: past timeout+margin is stuck", record("pending-upgrade", plain+time.Second), false},
		{"hooks: past timeout+margin of the start, a hook started 2 min ago",
			withHook(record("pending-upgrade", 20*time.Minute), 2*time.Minute), true},
		{"hooks: three timeouts after the last hook start is stuck",
			withHook(record("pending-upgrade", time.Hour), hooked+time.Second), false},
		{"hooks: an old run of the hook does not count, the start does",
			withHook(record("pending-rollback", 10*time.Minute), 2*time.Hour), true},
		{"young uninstalling", record("uninstalling", time.Minute), true},
		{"old uninstalling", record("uninstalling", time.Hour), false},
		{"deployed", record("deployed", time.Minute), false},
		{"pending without a time", &helm.Release{Info: helm.Info{Status: "pending-rollback"}}, false},
		{"start a little ahead of Scout's clock", record("pending-install", -30*time.Second), true},
		{"start far in the future", record("pending-install", -2*time.Hour), false},
	}
	for _, tc := range cases {
		if _, _, got := s.mayBeRunning(testKey, tc.rel, runningNow); got != tc.want {
			t.Errorf("%s: running %v, want %v", tc.name, got, tc.want)
		}
	}
}

// A rollback or uninstall of this replica that failed in a hook leaves its
// record in flight; this replica knows it ended.
func TestMayBeRunning_EndedHere(t *testing.T) {
	s := NewHelmService(nil, nil, nil)
	young := record("pending-rollback", time.Minute)
	s.ops.ended[testKey] = young.Version
	if _, _, running := s.mayBeRunning(testKey, young, runningNow); running {
		t.Error("the record this replica's ended operation left is not running")
	}
	next := record("pending-rollback", time.Minute)
	next.Version = young.Version + 1
	if _, _, running := s.mayBeRunning(testKey, next, runningNow); !running {
		t.Error("a later revision is another operation's")
	}
}

var refusedKinds = []pbv1.HelmOperationKind{
	pbv1.HelmOperationKind_HELM_OPERATION_KIND_ROLLBACK,
	pbv1.HelmOperationKind_HELM_OPERATION_KIND_UNINSTALL,
	pbv1.HelmOperationKind_HELM_OPERATION_KIND_MAP_APIS,
}

func TestRunningRefusal(t *testing.T) {
	s := NewHelmService(nil, nil, nil, WithHelmOperationTimeout(5*time.Minute))
	young, old := record("pending-upgrade", time.Minute), record("pending-upgrade", time.Hour)
	for _, kind := range refusedKinds {
		reason := s.runningRefusal(testKey, young, kind, runningNow)
		if !strings.Contains(reason, "started at 2026-12-22 11:59:00 UTC and may still be running") ||
			!strings.Contains(reason, "or after 2026-12-22 12:05:00 UTC") {
			t.Errorf("%s on a young pending record: %q", kind, reason)
		}
		if reason := s.runningRefusal(testKey, old, kind, runningNow); reason != "" {
			t.Errorf("%s on a stuck record must be allowed (it is the way out): %q", kind, reason)
		}
		if reason := s.runningRefusal(testKey, record("deployed", time.Minute), kind, runningNow); reason != "" {
			t.Errorf("%s on a deployed release: %q", kind, reason)
		}
	}
	// Helm refuses these on a pending record itself; no second word from here.
	for _, kind := range []pbv1.HelmOperationKind{
		pbv1.HelmOperationKind_HELM_OPERATION_KIND_UPGRADE_VALUES,
		pbv1.HelmOperationKind_HELM_OPERATION_KIND_UPGRADE_CHART,
	} {
		if reason := s.runningRefusal(testKey, young, kind, runningNow); reason != "" {
			t.Errorf("%s: %q", kind, reason)
		}
	}
	// This replica's own operation refuses whatever the record's age.
	s.ops.running[testKey] = struct{}{}
	if reason := s.runningRefusal(testKey, old, pbv1.HelmOperationKind_HELM_OPERATION_KIND_ROLLBACK, runningNow); reason == "" {
		t.Error("a rollback over this replica's running operation must be refused")
	}
}

// fakeReleaseReader serves one release revision as Helm stores it.
func fakeReleaseReader(t *testing.T, status string, started time.Time) *helm.Reader {
	t.Helper()
	at := started.UTC().Format(time.RFC3339)
	raw, err := json.Marshal(map[string]any{
		"name": "web", "namespace": "apps", "version": 4,
		"info":  map[string]any{"status": status, "last_deployed": at, "deleted": at, "first_deployed": at},
		"chart": map[string]any{"metadata": map[string]any{"name": "web", "version": "1.0.0"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	labels := map[string]string{
		helm.LabelOwner: helm.OwnerHelm, helm.LabelName: "web", helm.LabelStatus: status,
		helm.LabelVersion: "4", helm.LabelModifiedAt: fmt.Sprint(started.Unix()),
	}
	name := helm.SecretName("web", 4)
	scheme := runtime.NewScheme()
	if err := metav1.AddMetaToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	meta := metadatafake.NewSimpleMetadataClient(scheme, &metav1.PartialObjectMetadata{
		TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "Secret"},
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "apps", Labels: labels},
	})
	core := kubefake.NewClientset(&corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "apps", Labels: labels},
		Type:       helm.SecretType,
		Data:       map[string][]byte{"release": []byte(base64.StdEncoding.EncodeToString(raw))},
	})
	return helm.NewReaderWithClients("c1", meta, core, dynamicfake.NewSimpleDynamicClient(runtime.NewScheme()), nil, nil)
}

// The refusal is wired into the run: a rollback over a young pending record
// fails before anything else is prepared.
func TestPrepareOperation_RefusesOverARunningOperation(t *testing.T) {
	s := NewHelmService(nil, nil, nil, WithHelmOperationTimeout(5*time.Minute))
	ctx := context.Background()
	for _, kind := range refusedKinds {
		req := &pbv1.RunHelmOperationRequest{ClusterId: "c1", Namespace: "apps", Name: "web", Kind: kind, Revision: 3}
		opReq := ops.Request{Namespace: "apps", Release: "web", Revision: 3, Kind: operationKinds[kind]}
		err := s.prepareOperation(ctx, req, &opReq, fakeReleaseReader(t, "pending-upgrade", time.Now().Add(-time.Minute)))
		if status.Code(err) != codes.FailedPrecondition || !strings.Contains(err.Error(), "may still be running") {
			t.Errorf("%s over a running operation: %v", kind, err)
		}
	}
}

// GetHelmRelease's flag through the record: in flight and recent is running,
// in flight and old is stuck.
func TestOperationRunning_ReadsTheRecord(t *testing.T) {
	s := NewHelmService(nil, nil, nil, WithHelmOperationTimeout(5*time.Minute))
	ctx := context.Background()
	summary := &pbv1.HelmReleaseSummary{Status: "uninstalling"}
	if !s.operationRunning(ctx, fakeReleaseReader(t, "uninstalling", time.Now().Add(-time.Minute)), "c1", "apps", "web", summary) {
		t.Error("a recent uninstall is running")
	}
	if s.operationRunning(ctx, fakeReleaseReader(t, "uninstalling", time.Now().Add(-time.Hour)), "c1", "apps", "web", summary) {
		t.Error("an hour-old uninstall is stuck")
	}
}

// operationRunning answers without reading the record (a nil reader would
// panic if it did) for a settled summary and for this replica's own operation.
func TestOperationRunningWithoutARead(t *testing.T) {
	s := NewHelmService(nil, nil, nil)
	ctx := context.Background()
	if s.operationRunning(ctx, nil, "c1", "apps", "web", &pbv1.HelmReleaseSummary{Status: "deployed"}) {
		t.Error("a deployed release has no running operation")
	}
	s.ops.running[testKey] = struct{}{}
	if !s.operationRunning(ctx, nil, "c1", "apps", "web", &pbv1.HelmReleaseSummary{Status: "pending-upgrade"}) {
		t.Error("this replica's own operation is running")
	}
	if s.operationRunning(ctx, nil, "c1", "apps", "web", &pbv1.HelmReleaseSummary{Status: "superseded"}) {
		t.Error("the lock alone does not make a settled release running")
	}
}

// rememberEnded keeps the in-flight record an ended operation left, and
// forgets it when the operation left the release settled.
func TestRememberEnded(t *testing.T) {
	s := NewHelmService(nil, nil, nil)
	ctx := context.Background()
	s.rememberEnded(ctx, fakeReleaseReader(t, "pending-rollback", time.Now()), testKey, "apps", "web")
	if left, ok := s.ops.ended[testKey]; !ok || left != 4 {
		t.Fatalf("ended = %v %v, want revision 4", left, ok)
	}
	s.rememberEnded(ctx, fakeReleaseReader(t, "deployed", time.Now()), testKey, "apps", "web")
	if _, ok := s.ops.ended[testKey]; ok {
		t.Error("a settled release leaves nothing to remember")
	}
}
