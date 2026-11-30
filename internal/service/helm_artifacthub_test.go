// helm_artifacthub_test.go covers the service side of Artifact Hub: the switch
// (configuration, an extension's, Desktop always on), every catalog call
// refused before any request while it is off, exactly one of a source and a
// catalog repository, the catalog's charts ranked after the sources' of the
// same name in its own order, and the origin the audit log names.
package service

import (
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/core/helm/sources"
)

func TestArtifactHubSwitch(t *testing.T) {
	limits := sources.Limits{Timeout: time.Second, MaxIndexBytes: 1 << 20, MaxChartBytes: 1 << 20, MaxRedirects: 1}
	s := serviceWithSources(t, nil)
	s.sources.hub = sources.NewArtifactHub(sources.PublicGuard(), limits)
	if s.sources.artifactHubOn() {
		t.Fatal("off unless switched on")
	}
	// Off: refused before any request (the catalog's real address is never
	// reached by this test).
	_, err := s.GetHelmChart(t.Context(), &pbv1.GetHelmChartRequest{ArtifactHubRepository: "bitnami", Chart: "nginx", Version: "1.0.0"})
	if status.Code(err) != codes.FailedPrecondition || err.Error() != errArtifactHubOff.Error() {
		t.Fatalf("details while off: %v", err)
	}
	if _, _, err := s.installChart(t.Context(), "", "bitnami", "nginx", "1.0.0"); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("an install while off: %v", err)
	}
	// The preview and the run refuse it before reading anything (this service
	// has no cluster to read: a read would fail otherwise).
	_, err = s.PreviewHelmInstall(t.Context(), &pbv1.PreviewHelmInstallRequest{
		ClusterId: "c1", Namespace: "apps", Name: "web", ArtifactHubRepository: "bitnami", Chart: "nginx", ChartVersion: "1.0.0",
	})
	if err == nil || err.Error() != errArtifactHubOff.Error() {
		t.Fatalf("a preview while off: %v", err)
	}
	if err := s.prepareInstall(t.Context(), &pbv1.RunHelmOperationRequest{ArtifactHubRepository: "bitnami", ChartDigest: "sha256:x"}, nil, nil); err == nil ||
		err.Error() != errArtifactHubOff.Error() {
		t.Fatalf("a run while off: %v", err)
	}
	resp, err := s.SearchHelmCharts(t.Context(), &pbv1.SearchHelmChartsRequest{Query: "nginx"})
	if err != nil || len(resp.Results) != 0 || len(resp.Errors) != 0 {
		t.Fatalf("a search while off: %+v %v", resp, err)
	}
	if list, err := s.ListHelmSources(t.Context(), &pbv1.ListHelmSourcesRequest{}); err != nil || list.ArtifactHub {
		t.Fatalf("listed as on: %+v %v", list, err)
	}

	on := true
	s.SetArtifactHub(func() bool { return on })
	if !s.sources.artifactHubOn() {
		t.Fatal("the extension's switch turns it on")
	}
	on = false
	if s.sources.artifactHubOn() {
		t.Fatal("the extension's switch is read at every request")
	}
	s.sources.hubConfigured = true
	if !s.sources.artifactHubOn() {
		t.Fatal("the configuration turns it on whatever the extension says")
	}

	desktop := NewHelmService(nil, nil, nil)
	desktop.sources = &helmSources{desktop: true, hub: sources.NewArtifactHub(sources.OpenGuard(), limits)}
	desktop.SetArtifactHub(func() bool { return false })
	if !desktop.sources.artifactHubOn() {
		t.Fatal("Desktop has it on")
	}
	if (&helmSources{}).artifactHubOn() || (*helmSources)(nil).artifactHubOn() {
		t.Fatal("no client: off")
	}
}

func TestOneOrigin(t *testing.T) {
	s := serviceWithSources(t, nil)
	for _, req := range []*pbv1.GetHelmChartRequest{
		{Chart: "web", Version: "1.0.0"},
		{Chart: "web", Version: "1.0.0", Source: "local", ArtifactHubRepository: "bitnami"},
	} {
		if _, err := s.GetHelmChart(t.Context(), req); status.Code(err) != codes.InvalidArgument {
			t.Fatalf("%+v: %v", req, err)
		}
	}
	base := &pbv1.RunHelmOperationRequest{
		ClusterId: "c1", Namespace: "apps", Name: "web", Kind: pbv1.HelmOperationKind_HELM_OPERATION_KIND_INSTALL,
		Chart: "web", ChartVersion: "1.3.0", ArtifactHubRepository: "bitnami",
	}
	if _, err := operationRequest(base, 0); err != nil {
		t.Fatalf("an install from the catalog: %v", err)
	}
	base.Source = "local"
	if _, err := operationRequest(base, 0); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("both origins: %v", err)
	}
	// A chart upgrade comes from a source: a catalog repository beside it
	// would only mislead the audit log.
	upgrade := &pbv1.RunHelmOperationRequest{
		ClusterId: "c1", Namespace: "apps", Name: "web", Kind: pbv1.HelmOperationKind_HELM_OPERATION_KIND_UPGRADE_CHART,
		Source: "local", ChartVersion: "1.3.0", ArtifactHubRepository: "bitnami",
	}
	if _, err := operationRequest(upgrade, 0); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("an upgrade naming a catalog repository: %v", err)
	}
	upgrade.ArtifactHubRepository = ""
	if _, err := operationRequest(upgrade, 0); err != nil {
		t.Fatalf("a chart upgrade: %v", err)
	}
	if chartOrigin("local", "") != "local" || chartOrigin("", "bitnami") != "artifacthub:bitnami" {
		t.Fatal("origin")
	}
}

func TestRankResultsWithArtifactHub(t *testing.T) {
	results := []*pbv1.HelmChartSearchResult{
		{Name: "nginx", ArtifactHubRepository: "verified"},
		{Name: "nginx-proxy", Source: "local"},
		{Name: "nginx", Source: "zeta"},
		{Name: "nginx", ArtifactHubRepository: "another"},
		{Name: "nginx", Source: "local"},
	}
	rankResults(results, "nginx")
	var got []string
	for _, r := range results {
		got = append(got, r.Name+"@"+r.Source+r.ArtifactHubRepository)
	}
	want := []string{"nginx@local", "nginx@zeta", "nginx@verified", "nginx@another", "nginx-proxy@local"}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("ranked %v, want %v", got, want)
		}
	}
}
