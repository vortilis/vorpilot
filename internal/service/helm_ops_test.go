// helm_ops_test.go covers the HelmService operation plumbing that needs no
// cluster: request validation, the subchart values refusal both RPCs apply,
// the extension guards, the stream pump and the audit log's error class.
package service

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/core/helm"
	"vortilis.com/vorpilot/internal/core/helm/ops"
)

func TestOperationRequest(t *testing.T) {
	rollback := &pbv1.RunHelmOperationRequest{
		ClusterId: "c", Namespace: "apps", Name: "web",
		Kind: pbv1.HelmOperationKind_HELM_OPERATION_KIND_ROLLBACK, Revision: 3,
	}
	got, err := operationRequest(rollback, time.Minute)
	if err != nil || got.Kind != ops.Rollback || got.Revision != 3 || got.Timeout != time.Minute {
		t.Fatalf("%+v %v", got, err)
	}
	for name, req := range map[string]*pbv1.RunHelmOperationRequest{
		"no cluster":       {Namespace: "apps", Name: "web", Kind: pbv1.HelmOperationKind_HELM_OPERATION_KIND_UNINSTALL},
		"no kind":          {ClusterId: "c", Namespace: "apps", Name: "web"},
		"rollback no rev":  {ClusterId: "c", Namespace: "apps", Name: "web", Kind: pbv1.HelmOperationKind_HELM_OPERATION_KIND_ROLLBACK},
		"no release name":  {ClusterId: "c", Namespace: "apps", Kind: pbv1.HelmOperationKind_HELM_OPERATION_KIND_UNINSTALL},
		"no namespace set": {ClusterId: "c", Name: "web", Kind: pbv1.HelmOperationKind_HELM_OPERATION_KIND_UNINSTALL},
	} {
		if _, err := operationRequest(req, time.Minute); status.Code(err) != codes.InvalidArgument {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestOperationRequestValues(t *testing.T) {
	req := &pbv1.RunHelmOperationRequest{
		ClusterId: "c", Namespace: "apps", Name: "web",
		Kind: pbv1.HelmOperationKind_HELM_OPERATION_KIND_UPGRADE_VALUES, ValuesYaml: "message: hi\n",
	}
	got, err := operationRequest(req, time.Minute)
	if err != nil || got.Kind != ops.UpgradeValues || got.Values["message"] != "hi" {
		t.Fatalf("%+v %v", got, err)
	}
	req.ValuesYaml = "a: [unclosed"
	if _, err := operationRequest(req, time.Minute); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("bad yaml: %v", err)
	}
	req.ValuesYaml = ""
	if got, err := operationRequest(req, time.Minute); err != nil || got.Values == nil {
		t.Fatalf("empty values: %+v %v", got, err)
	}
}

func TestOperationRequestChartUpgrade(t *testing.T) {
	req := &pbv1.RunHelmOperationRequest{
		ClusterId: "c", Namespace: "apps", Name: "web",
		Kind: pbv1.HelmOperationKind_HELM_OPERATION_KIND_UPGRADE_CHART, ValuesYaml: "message: hi\n",
		Source: "repo", ChartVersion: "1.2.0",
	}
	got, err := operationRequest(req, time.Minute)
	if err != nil || got.Kind != ops.UpgradeChart || got.Values["message"] != "hi" {
		t.Fatalf("%+v %v", got, err)
	}
	req.ChartVersion = ""
	if _, err := operationRequest(req, time.Minute); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("no version: %v", err)
	}
}

func TestCheckValuesRefusesSubchartValues(t *testing.T) {
	latest := &helm.Release{
		Chart: helm.Chart{Metadata: helm.ChartMetadata{Dependencies: []helm.Dependency{
			{Name: "one", Alias: "one", Condition: "one.enabled", Enabled: true},
		}}},
		Config: map[string]any{"one": map[string]any{"greeting": "hello"}, "message": "a"},
	}
	if err := checkValues(latest, map[string]any{"one": map[string]any{"greeting": "hello"}, "message": "b"}); err != nil {
		t.Fatalf("parent values: %v", err)
	}
	err := checkValues(latest, map[string]any{"one": map[string]any{"greeting": "hi"}})
	if status.Code(err) != codes.InvalidArgument || !strings.Contains(err.Error(), "one") {
		t.Fatalf("subchart values: %v", err)
	}
}

func TestPumpOperationDrainsProgressBeforeTheResult(t *testing.T) {
	progress := make(chan string, 4)
	done := make(chan *pbv1.HelmOperationResult, 1)
	progress <- "a"
	progress <- "b"
	done <- &pbv1.HelmOperationResult{Success: true}
	var got []string
	err := pumpOperation(t.Context(), func(u *pbv1.HelmOperationUpdate) error {
		if r := u.GetResult(); r != nil {
			got = append(got, "result")
		} else {
			got = append(got, u.GetProgress())
		}
		return nil
	}, progress, done)
	if err != nil || strings.Join(got, ",") != "a,b,result" {
		t.Fatalf("got %v %v", got, err)
	}
}

func TestPumpOperationStopsWhenTheClientLeaves(t *testing.T) {
	progress := make(chan string, 1)
	progress <- "a"
	err := pumpOperation(t.Context(), func(*pbv1.HelmOperationUpdate) error { return errors.New("gone") }, progress, make(chan *pbv1.HelmOperationResult))
	if err != nil {
		t.Fatalf("a gone client is not an error: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := pumpOperation(ctx, func(*pbv1.HelmOperationUpdate) error { return nil }, make(chan string), make(chan *pbv1.HelmOperationResult)); err != nil {
		t.Fatalf("cancelled stream: %v", err)
	}
}

func TestErrorClassHidesTheText(t *testing.T) {
	if got := errorClass(`values don't meet the specifications of the schema: password: does not match pattern "s3cr3t"`); got != "helm error" {
		t.Fatalf("got %q", got)
	}
	if got := errorClass("deployments.apps is forbidden: User cannot patch"); got != "forbidden" {
		t.Fatalf("got %q", got)
	}
}

func TestRefusalOwnReleaseThenGuards(t *testing.T) {
	s := NewHelmService(nil, nil, nil)
	web := GuardedRelease{Namespace: "apps", Name: "web", Chart: "web"}
	bridge := GuardedRelease{Namespace: "vp", Name: "b", Chart: "bridge"}
	if reason := s.refusal(t.Context(), "c", web, false); reason != "" {
		t.Fatalf("no guard: %q", reason)
	}
	if reason := s.refusal(t.Context(), "c", web, true); reason != selfReleaseReason {
		t.Fatalf("own release: %q", reason)
	}
	s.AddReleaseGuard(func(_ context.Context, clusterID string, release GuardedRelease) string {
		if clusterID == "c" && release.Chart == "bridge" {
			return "the bridge runs from this release"
		}
		return ""
	})
	if reason := s.refusal(t.Context(), "c", bridge, false); reason != "the bridge runs from this release" {
		t.Fatalf("guard: %q", reason)
	}
	if reason := s.refusal(t.Context(), "c", web, false); reason != "" {
		t.Fatalf("other release: %q", reason)
	}
}

// A guard sees the operation; this server's and the guards' reasons come
// before the records'.
func TestRefusalOperationAndOrder(t *testing.T) {
	s := NewHelmService(nil, nil, nil)
	s.AddReleaseGuard(func(_ context.Context, _ string, release GuardedRelease) string {
		if release.Operation == pbv1.HelmOperationKind_HELM_OPERATION_KIND_UNINSTALL {
			return "no uninstall"
		}
		return ""
	})
	web := GuardedRelease{Namespace: "apps", Name: "web", Chart: "web", Operation: pbv1.HelmOperationKind_HELM_OPERATION_KIND_UPGRADE_CHART}
	if reason := s.refusal(t.Context(), "c", web, false); reason != "" {
		t.Fatalf("upgrade: %q", reason)
	}
	web.Operation = pbv1.HelmOperationKind_HELM_OPERATION_KIND_UNINSTALL
	if reason := s.refusal(t.Context(), "c", web, false); reason != "no uninstall" {
		t.Fatalf("uninstall: %q", reason)
	}
	if got := firstReason("", "the records' reason"); got != "the records' reason" {
		t.Fatalf("records only: %q", got)
	}
	if got := firstReason("a guard's reason", "the records' reason"); got != "a guard's reason" {
		t.Fatalf("guard first: %q", got)
	}
}

// A rollback or an uninstall run after the release changed since its plan is
// refused: what it deletes was listed for another revision.
func TestPrepareUpgrade_RollbackAndUninstallSincePlan(t *testing.T) {
	s := NewHelmService(nil, nil, nil)
	latest := &helm.Release{Version: 5}
	for _, kind := range []ops.Kind{ops.Rollback, ops.Uninstall} {
		req := &pbv1.RunHelmOperationRequest{ExpectedRevision: 4}
		if err := s.prepareUpgrade(t.Context(), req, &ops.Request{Kind: kind}, latest); status.Code(err) != codes.FailedPrecondition {
			t.Errorf("%v changed: %v", kind, err)
		}
		req.ExpectedRevision = 5
		if err := s.prepareUpgrade(t.Context(), req, &ops.Request{Kind: kind}, latest); err != nil {
			t.Errorf("%v unchanged: %v", kind, err)
		}
		req.ExpectedRevision = 0
		if err := s.prepareUpgrade(t.Context(), req, &ops.Request{Kind: kind}, latest); err != nil {
			t.Errorf("%v from an older client: %v", kind, err)
		}
	}
}

func TestOperationTimeoutOption(t *testing.T) {
	if s := NewHelmService(nil, nil, nil); s.ops.timeout != ops.DefaultTimeout {
		t.Fatalf("default %v", s.ops.timeout)
	}
	if s := NewHelmService(nil, nil, nil, WithHelmOperationTimeout(time.Minute)); s.ops.timeout != time.Minute {
		t.Fatalf("option %v", s.ops.timeout)
	}
}
