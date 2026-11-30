// server_warnings_test.go: a health check refused with a 401 keeps what the
// server said in its Warning header in the error the cluster shows, and the
// error is still a typed Unauthorized; the recorder keeps few, distinct,
// bounded texts.
package kubernetes

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/rest"
)

const renewalWarning = "access needs renewal: open https://hub.example/renew"

func refusingServer(t *testing.T, warning string) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if warning != "" {
			w.Header().Add("Warning", `299 - "`+warning+`"`)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"kind":"Status","apiVersion":"v1","status":"Failure","message":"` + warning + `","reason":"Unauthorized","code":401}`))
	}))
	t.Cleanup(server.Close)
	return server
}

func TestHealthCheck_KeepsTheServersWarningOfARefusal(t *testing.T) {
	server := refusingServer(t, renewalWarning)
	cm, err := NewClusterManagerWithConfig(&rest.Config{Host: server.URL, BearerToken: "token"}, "hub")
	require.NoError(t, err)
	cm.managerConfig.ValidationTimeout = 2 * time.Second
	t.Cleanup(func() { _ = cm.Stop() })

	err = cm.validateClusterHealthWithIntent(context.Background(), "hub", ExecIntentBackground)
	require.Error(t, err)
	require.Contains(t, err.Error(), "the server says: "+renewalWarning)
	require.True(t, apierrors.IsUnauthorized(err), "the error lost its type: %v", err)
}

func TestHealthCheck_WithoutAWarningKeepsTheError(t *testing.T) {
	server := refusingServer(t, "")
	cm, err := NewClusterManagerWithConfig(&rest.Config{Host: server.URL, BearerToken: "token"}, "hub")
	require.NoError(t, err)
	cm.managerConfig.ValidationTimeout = 2 * time.Second
	t.Cleanup(func() { _ = cm.Stop() })

	err = cm.validateClusterHealthWithIntent(context.Background(), "hub", ExecIntentBackground)
	require.Error(t, err)
	require.NotContains(t, err.Error(), "the server says")
}

func TestServerWarnings_FewDistinctBounded(t *testing.T) {
	warnings := &serverWarnings{}
	for i := 0; i < 2; i++ {
		warnings.HandleWarningHeader(299, "", "same")
	}
	warnings.HandleWarningHeader(299, "", "  ")
	warnings.HandleWarningHeader(299, "", strings.Repeat("x", 2*maxServerWarningLength))
	warnings.HandleWarningHeader(299, "", "third")
	warnings.HandleWarningHeader(299, "", "fourth")
	require.Len(t, warnings.texts, maxServerWarnings)
	require.Equal(t, "same", warnings.texts[0])
	require.LessOrEqual(t, len(warnings.texts[1]), maxServerWarningLength+len("…"))
	require.NoError(t, warnings.annotate(nil))
	require.Nil(t, (*serverWarnings)(nil).annotate(nil))
}
