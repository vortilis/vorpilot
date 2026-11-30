// helm_install_test.go covers the install side of HelmService: the search
// over the sources (name and description, an OCI source by exact name, the
// newest release version, ranking, sources not read), a chart's details from
// its archive (README, the defaults as written, schema, CRDs), and an install
// request's validation.
package service

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"helm.sh/helm/v4/pkg/chart/common"
	chart "helm.sh/helm/v4/pkg/chart/v2"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/core/helm/sources"
)

const searchIndex = `apiVersion: v1
entries:
  web:
  - version: 2.0.0-rc.1
    description: A web app
  - version: 1.3.0
    appVersion: "3"
    description: A web app
  webhook-relay:
  - version: 0.1.0
    description: Relays hooks
  db:
  - version: 1.0.0
    description: Database for the web app
    deprecated: true
`

func TestSearchHelmCharts(t *testing.T) {
	repo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(searchIndex)) }))
	defer repo.Close()
	broken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusForbidden) }))
	defer broken.Close()
	s := serviceWithSources(t, []sources.Source{
		{Name: "local", Kind: sources.KindHTTP, URL: repo.URL, AllowInternal: true},
		{Name: "private", Kind: sources.KindHTTP, URL: broken.URL, AllowInternal: true},
	})
	resp, err := s.SearchHelmCharts(t.Context(), &pbv1.SearchHelmChartsRequest{Query: "Web"})
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, r := range resp.Results {
		names = append(names, r.Name)
	}
	if strings.Join(names, ",") != "web,webhook-relay,db" {
		t.Fatalf("ranked %v", names)
	}
	if web := resp.Results[0]; web.Version != "1.3.0" || web.AppVersion != "3" || web.Source != "local" {
		t.Fatalf("web: %+v", web)
	}
	if !resp.Results[2].Deprecated {
		t.Fatal("db is deprecated")
	}
	if len(resp.Errors) != 1 || resp.Errors[0] != "private: refused access (403)" {
		t.Fatalf("errors %v", resp.Errors)
	}
	if _, err := s.SearchHelmCharts(t.Context(), &pbv1.SearchHelmChartsRequest{Query: strings.Repeat("x", 101)}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("a long query: %v", err)
	}
}

func TestAddressSource(t *testing.T) {
	desktop := &helmSources{desktop: true}
	source, ok := desktop.addressSource("oci://ghcr.io/org/charts")
	if !ok || source.Kind != sources.KindOCI || source.URL != "oci://ghcr.io/org/charts" || source.Name != source.URL || source.Password != "" {
		t.Fatalf("%+v %v", source, ok)
	}
	for _, bad := range []string{"https://ghcr.io/org", "oci://ghcr.io", "oci://u:p@ghcr.io/org", "oci://ghcr.io/org?x=1", "oci:/"} {
		if _, ok := desktop.addressSource(bad); ok {
			t.Errorf("%q accepted", bad)
		}
	}
	if _, ok := (&helmSources{}).addressSource("oci://ghcr.io/org/charts"); ok {
		t.Fatal("a server reads its sources only")
	}
	s := NewHelmService(nil, nil, nil)
	s.sources = desktop
	resp, err := s.SearchHelmCharts(t.Context(), &pbv1.SearchHelmChartsRequest{Query: "oci://ghcr.io"})
	if err != nil || len(resp.Results) != 0 || len(resp.Errors) != 1 || !strings.Contains(resp.Errors[0], "not an OCI chart address") {
		t.Fatalf("%+v %v", resp, err)
	}
	if _, _, err := serviceWithSources(t, nil).downloadChart(t.Context(), "oci://ghcr.io/org/charts", "web", "1.0.0"); status.Code(err) != codes.NotFound {
		t.Fatalf("a server downloads from its sources only: %v", err)
	}
}

func TestChartDetails(t *testing.T) {
	c := &chart.Chart{
		Metadata: &chart.Metadata{Name: "web", Version: "1.0.0", AppVersion: "2", Description: "A web app", KubeVersion: ">=1.29.0-0", Deprecated: true},
		Files: []*common.File{
			{Name: "README.md", Data: []byte("# web")},
			{Name: "crds/widgets.yaml", Data: []byte("apiVersion: apiextensions.k8s.io/v1\nkind: CustomResourceDefinition\nmetadata: {name: widgets.example.com}\nspec: {group: example.com, names: {kind: Widget, plural: widgets}, versions: [{name: v1}]}\n")},
		},
		Raw:    []*common.File{{Name: "values.yaml", Data: []byte("# how big\nsize: small\n")}},
		Values: map[string]any{"size": "small"},
		Schema: []byte(`{"type":"object"}`),
	}
	resp, err := chartDetails(c, "sha256:abc")
	if err != nil {
		t.Fatal(err)
	}
	if resp.Readme != "# web" || resp.ValuesYaml != "# how big\nsize: small\n" || resp.ValuesSchemaJson != `{"type":"object"}` ||
		resp.KubeVersion != ">=1.29.0-0" || !resp.Deprecated || len(resp.Crds) != 1 || resp.Crds[0] != "widgets.example.com" || resp.Digest != "sha256:abc" {
		t.Fatalf("%+v", resp)
	}
}

func TestOperationRequestInstall(t *testing.T) {
	base := &pbv1.RunHelmOperationRequest{
		ClusterId: "c1", Namespace: "apps", Name: "web", Kind: pbv1.HelmOperationKind_HELM_OPERATION_KIND_INSTALL,
		Source: "local", Chart: "web", ChartVersion: "1.3.0", ValuesYaml: "size: large\n", CreateNamespace: true,
	}
	req, err := operationRequest(base, 0)
	if err != nil || req.CreateNamespace != true || req.Values["size"] != "large" {
		t.Fatalf("%+v %v", req, err)
	}
	base.Chart = ""
	if _, err := operationRequest(base, 0); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("no chart: %v", err)
	}
	s := NewHelmService(nil, nil, nil)
	base.Chart = "web"
	if err := s.prepareInstall(t.Context(), base, &req, nil); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("an install without the previewed digest: %v", err)
	}
}
