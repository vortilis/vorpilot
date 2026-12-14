// watch_crd_client_test.go — the CRD printer-column lookup is a background read
// and takes a client of its own: the client pool holds clients built for user
// operations, and a pooled client keeps the exec intent of its first config.
package service

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/rest"

	"vortilis.com/vorpilot/internal/core/printers"
	"vortilis.com/vorpilot/internal/kubernetes"
)

const widgetCRD = `{"apiVersion":"apiextensions.k8s.io/v1","kind":"CustomResourceDefinition",
"metadata":{"name":"widgets.example.com"},
"spec":{"group":"example.com","scope":"Namespaced","names":{"plural":"widgets","kind":"Widget"},
"versions":[{"name":"v1","served":true,"storage":true,
"additionalPrinterColumns":[{"name":"Size","type":"integer","jsonPath":".spec.size"}]}]}}`

func TestCRDPrinterColumns_TakeNoPooledClient(t *testing.T) {
	var served atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/apis/apiextensions.k8s.io/v1/customresourcedefinitions/widgets.example.com" {
			http.NotFound(w, r)
			return
		}
		served.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(widgetCRD))
	}))
	defer server.Close()

	log := visLogger(t)
	cm, err := kubernetes.NewClusterManagerWithConfig(&rest.Config{Host: server.URL}, "prod")
	require.NoError(t, err)
	t.Cleanup(func() { _ = cm.Stop() })
	clientPool := kubernetes.NewClientPool(log)
	t.Cleanup(clientPool.Stop)
	ws := NewWatchService(nil, printers.NewRegistry(printers.NewFallbackExtractor(true)), cm, clientPool, 30*time.Second, log)

	gvr := schema.GroupVersionResource{Group: "example.com", Version: "v1", Resource: "widgets"}
	require.NotNil(t, ws.getCRDExtractorWithGVR(context.Background(), "prod", "widgets.example.com", gvr),
		"the CRD's printer columns must be read")
	require.EqualValues(t, 1, served.Load())

	stats := clientPool.GetStats()
	require.Zero(t, stats.DynamicClientsCreated+stats.DynamicClientsReused,
		"the background lookup must not take or leave a pooled client")
}
