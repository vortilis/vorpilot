// upgrade_test.go: UpgradeService refuses a missing cluster ID, waits for a
// free check slot only as long as its caller does, converts the report field
// by field, and its raw GET carries params and Accept and reads a refusal as a
// Kubernetes error.
package service

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/core/upgrade"
)

func TestUpgradeService_RequiresClusterID(t *testing.T) {
	svc := NewUpgradeService(nil, nil, visLogger(t))
	_, err := svc.CheckUpgradeReadiness(context.Background(), &pbv1.CheckUpgradeReadinessRequest{})
	require.Equal(t, codes.InvalidArgument, status.Code(err))
}

func TestUpgradeService_AcquireHonoursTheCaller(t *testing.T) {
	svc := NewUpgradeService(nil, nil, visLogger(t))
	for range upgradeConcurrentChecks {
		require.NoError(t, svc.acquire(context.Background()))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	err := svc.acquire(ctx)
	require.Equal(t, codes.DeadlineExceeded, status.Code(err), "a full queue waits only as long as the caller")
	<-svc.checks
	require.NoError(t, svc.acquire(context.Background()), "a freed slot is taken")
}

func TestUpgradeResponse(t *testing.T) {
	server, err := upgrade.ParseServerVersion("v1.31.4-eks-a737599")
	require.NoError(t, err)
	seen := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	step, _ := upgrade.ParseMinor("1.32")
	report := &upgrade.Report{
		Server: server, Platform: upgrade.PlatformEKS,
		Steps: []upgrade.StepInfo{{Step: upgrade.Step{From: server.Minor, To: step}, Available: true}},
		Findings: []upgrade.Finding{
			{Check: upgrade.CheckDrainPods, Severity: upgrade.SeverityWarning, Title: "general", Timing: upgrade.TimingBeforeNodes},
			{Check: upgrade.CheckRemovedAPIs, Severity: upgrade.SeverityBlocker, Step: step, Title: "step", Signal: upgrade.SignalManagedFields,
				Evidence: []string{"Written by flux (Apply), 3 objects."},
				LastSeen: seen, Objects: []upgrade.ObjectRef{{Kind: "FlowSchema", ResourceType: "flowcontrol.apiserver.k8s.io.flowschemas", Name: "fs"}}, MoreObjects: 2},
		},
		Coverage:     []upgrade.Coverage{{Check: upgrade.CheckHelmAPIs, State: upgrade.CoveragePartial, Note: "n", Scanned: 3, Total: 5}},
		Support:      []upgrade.SupportInfo{{Minor: server.Minor, Product: "Amazon EKS", Listed: true, Phases: []upgrade.SupportPhase{{Name: "Standard support", End: seen}}}},
		DataDate:     time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC),
		APIDataMinor: upgrade.APIDataMinor,
		RulesDate:    time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
		CheckedAt:    seen,
		Components: []upgrade.Component{{
			ID: "coredns", Title: "CoreDNS", Version: "v1.11.1-eksbuild.3", Image: "eks/coredns:v1.11.1-eksbuild.3",
			Install: upgrade.InstallHelm, HelmRelease: "kube-system/dns", Default: "v1.11.1-eksbuild.3",
			Workloads: []upgrade.ObjectRef{{Kind: "Deployment", ResourceType: "apps.deployments", Namespace: "kube-system", Name: "coredns"}},
			Steps:     []upgrade.ComponentStep{{To: step, Status: upgrade.ComponentIncompatible, Wanted: "v1.12.1-eksbuild.2", Timing: upgrade.TimingBeforeControlPlane}},
			Source:    "https://docs.aws.amazon.com/eks/",
		}, {
			ID: "cert-manager", Title: "cert-manager", Install: upgrade.InstallSelf,
			Steps: []upgrade.ComponentStep{{To: step, Status: upgrade.ComponentNotDeclared, Wanted: "1.19"}},
		}},
	}
	resp := upgradeResponse(report)
	require.Equal(t, "v1.31.4-eks-a737599", resp.ServerVersion)
	require.Equal(t, "1.31", resp.CurrentMinor)
	require.Equal(t, "eks", resp.Platform)
	require.Equal(t, "2026-12-13", resp.DataDate)
	require.Equal(t, "1.37", resp.ApiDataMinor)
	require.Equal(t, "2026-12-01", resp.RulesDate)
	require.Equal(t, &pbv1.UpgradeStep{From: "1.31", To: "1.32", Available: true}, resp.Steps[0])
	require.Equal(t, "", resp.Findings[0].Step)
	require.Equal(t, pbv1.UpgradeTiming_UPGRADE_TIMING_BEFORE_NODES, resp.Findings[0].Timing)
	require.Nil(t, resp.Findings[0].LastSeen)
	second := resp.Findings[1]
	require.Equal(t, "1.32", second.Step)
	require.Equal(t, pbv1.UpgradeSeverity_UPGRADE_SEVERITY_BLOCKER, second.Severity)
	require.Equal(t, "managed-fields", second.Signal)
	require.Equal(t, []string{"Written by flux (Apply), 3 objects."}, second.Evidence)
	require.Equal(t, seen, second.LastSeen.AsTime())
	require.Equal(t, int32(2), second.MoreObjects)
	require.Equal(t, "flowcontrol.apiserver.k8s.io.flowschemas", second.Objects[0].ResourceType)
	require.Equal(t, pbv1.UpgradeCoverageState_UPGRADE_COVERAGE_STATE_PARTIAL, resp.Coverage[0].State)
	require.Equal(t, int32(5), resp.Coverage[0].Total)
	require.Equal(t, "2026-11-01", resp.Support[0].Phases[0].End)
	require.Equal(t, "", resp.Support[0].Released)
	component := resp.Components[0]
	require.Equal(t, "coredns", component.Id)
	require.Equal(t, pbv1.UpgradeComponentInstall_UPGRADE_COMPONENT_INSTALL_HELM, component.Install)
	require.Equal(t, "kube-system/dns", component.HelmRelease)
	require.Equal(t, "v1.11.1-eksbuild.3", component.DefaultVersion)
	require.Equal(t, "apps.deployments", component.Workloads[0].ResourceType)
	require.Equal(t, &pbv1.UpgradeComponentStep{To: "1.32", Status: pbv1.UpgradeComponentStatus_UPGRADE_COMPONENT_STATUS_INCOMPATIBLE,
		Wanted: "v1.12.1-eksbuild.2", Timing: pbv1.UpgradeTiming_UPGRADE_TIMING_BEFORE_CONTROL_PLANE}, component.Steps[0])
	require.Equal(t, "https://docs.aws.amazon.com/eks/", component.Source)
	require.Equal(t, pbv1.UpgradeComponentStatus_UPGRADE_COMPONENT_STATUS_NOT_DECLARED, resp.Components[1].Steps[0].Status)
}

func TestRawGetter(t *testing.T) {
	// What the server saw, read back on the test goroutine.
	var mu sync.Mutex
	var metricsAccept, pageContinue string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.URL.Path {
		case "/metrics":
			metricsAccept = r.Header.Get("Accept")
			_, _ = w.Write([]byte("ok"))
		case "/apis/x":
			pageContinue = r.URL.Query().Get("continue")
			_, _ = w.Write([]byte("page"))
		default:
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"kind":"Status","apiVersion":"v1","status":"Failure","reason":"Forbidden","code":403}`))
		}
	}))
	defer srv.Close()
	client, err := rest.RESTClientFor(&rest.Config{Host: srv.URL, ContentConfig: rest.ContentConfig{
		GroupVersion: &schema.GroupVersion{Version: "v1"}, NegotiatedSerializer: scheme.Codecs.WithoutConversion(),
	}})
	require.NoError(t, err)
	get := rawGetter(client)

	body, err := get(context.Background(), "/metrics", nil, "text/plain")
	require.NoError(t, err)
	_ = body.Close()
	body, err = get(context.Background(), "/apis/x", url.Values{"continue": {"next"}}, "application/json")
	require.NoError(t, err)
	_ = body.Close()
	_, err = get(context.Background(), "/denied", nil, "text/plain")
	require.True(t, apierrors.IsForbidden(err), err)
	mu.Lock()
	defer mu.Unlock()
	require.Equal(t, "text/plain", metricsAccept)
	require.Equal(t, "next", pageContinue)
}
