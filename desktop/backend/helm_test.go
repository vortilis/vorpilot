// helm_test.go — the Desktop's Helm release detail carries Scout's
// operation_running to the frontend as operationRunning: the release page
// tells a running operation from a stuck release by it.
package backend

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"google.golang.org/grpc"

	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

// detailOnlyHelmClient answers GetHelmRelease; any other call panics (nil
// embedded interface), which no test here makes.
type detailOnlyHelmClient struct {
	scoutv1.HelmServiceClient
	resp *scoutv1.GetHelmReleaseResponse
}

func (c detailOnlyHelmClient) GetHelmRelease(context.Context, *scoutv1.GetHelmReleaseRequest, ...grpc.CallOption) (*scoutv1.GetHelmReleaseResponse, error) {
	return c.resp, nil
}

func TestGetHelmReleaseCarriesOperationRunning(t *testing.T) {
	for _, running := range []bool{true, false} {
		b := &ScoutBackend{helmClient: detailOnlyHelmClient{resp: &scoutv1.GetHelmReleaseResponse{
			Summary:          &scoutv1.HelmReleaseSummary{Name: "web", Status: "pending-upgrade"},
			OperationRunning: running,
		}}}
		detail, err := b.GetHelmRelease("c1", "apps", "web", 0)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(detail)
		if err != nil {
			t.Fatal(err)
		}
		want := `"operationRunning":false`
		if running {
			want = `"operationRunning":true`
		}
		if !strings.Contains(string(raw), want) {
			t.Errorf("running=%v: %s lacks %s", running, raw, want)
		}
	}
}
