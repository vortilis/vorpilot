// api_get_resource_forbidden_test.go covers the Kubernetes status mapping of
// ApiService.GetResource (k8sstatus): the original diagnostic is kept and the
// code follows the API status, including a cluster 401 that neither signs the
// caller out nor reads as missing RBAC.
package service

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/rest"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/kubernetes"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

type getResourceStatusRoundTripper struct {
	code    int
	reason  metav1.StatusReason
	message string
}

func (rt *getResourceStatusRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	body, err := json.Marshal(&metav1.Status{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Status"},
		Status:   metav1.StatusFailure,
		Message:  rt.message,
		Reason:   rt.reason,
		Code:     int32(rt.code),
	})
	if err != nil {
		return nil, err
	}
	return &http.Response{
		StatusCode: rt.code,
		Status:     http.StatusText(rt.code),
		Header:     http.Header{"Content-Type": {"application/json"}},
		Body:       io.NopCloser(strings.NewReader(string(body))),
		Request:    req,
	}, nil
}

func TestGetResource_MapsKubernetesStatusToGRPCCode(t *testing.T) {
	tests := []struct {
		name     string
		code     int
		reason   metav1.StatusReason
		wantCode codes.Code
	}{
		{name: "Forbidden", code: http.StatusForbidden, reason: metav1.StatusReasonForbidden, wantCode: codes.PermissionDenied},
		{name: "NotFound", code: http.StatusNotFound, reason: metav1.StatusReasonNotFound, wantCode: codes.NotFound},
		{name: "Unauthorized", code: http.StatusUnauthorized, reason: metav1.StatusReasonUnauthorized, wantCode: codes.FailedPrecondition},
		{name: "ServiceUnavailable", code: http.StatusServiceUnavailable, reason: metav1.StatusReasonServiceUnavailable, wantCode: codes.Unavailable},
		{name: "InternalError remains Internal", code: http.StatusInternalServerError, reason: metav1.StatusReasonInternalError, wantCode: codes.Internal},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			const cluster = "api-resource"
			message := "original Kubernetes diagnostic for " + tt.name
			cm, err := kubernetes.NewClusterManagerWithConfig(&rest.Config{
				Host: "https://kubernetes.invalid",
				Transport: &getResourceStatusRoundTripper{
					code: tt.code, reason: tt.reason, message: message,
				},
			}, cluster)
			if err != nil {
				t.Fatalf("NewClusterManagerWithConfig: %v", err)
			}
			t.Cleanup(func() { _ = cm.Stop() })
			cm.RecordProbeResult(cluster, nil)
			logger, err := logpkg.New(&logpkg.Config{Level: "ERROR", Format: "text", Output: "stdout"})
			if err != nil {
				t.Fatalf("logger: %v", err)
			}

			_, err = NewApiService(cm, logger).GetResource(context.Background(), &pbv1.GetResourceRequest{
				Resource: &pbv1.ResourceIdentifier{
					ClusterId: cluster, ResourceType: "pods", Namespace: "default", Name: "p1",
				},
			})
			if status.Code(err) != tt.wantCode {
				t.Fatalf("GetResource code = %v, want %v: %v", status.Code(err), tt.wantCode, err)
			}
			if !strings.Contains(err.Error(), message) {
				t.Fatalf("GetResource lost original Kubernetes diagnostic: %v", err)
			}
		})
	}
}
