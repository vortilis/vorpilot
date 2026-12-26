// query_test.go — decoding of query answers, the size limit, and the
// classification of failures (internal functions; the proxy call itself is
// covered by the httptest round trip below).
package metricsstore

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	"vortilis.com/vorpilot/internal/config"
)

func TestDecodeVector_PrometheusAndVictoriaMetrics(t *testing.T) {
	prometheus := `{"status":"success","data":{"resultType":"vector","result":[` +
		`{"metric":{"node":"a"},"value":[1793662571.04,"0.5"]},` +
		`{"metric":{"node":"b"},"value":[1793662571.04,"NaN"]}]}}`
	victoria := `{"status":"success","data":{"resultType":"vector","result":[` +
		`{"metric":{"instance":"10.0.0.1:9100"},"value":[1793662571,"42"]}]},"stats":{"seriesFetched": "1"}}`
	got, err := decodeVector(strings.NewReader(prometheus), 1<<20)
	if err != nil || len(got) != 1 || got[0].Labels["node"] != "a" || got[0].Value != 0.5 {
		t.Fatalf("prometheus: got %+v, %v (NaN must be dropped)", got, err)
	}
	got, err = decodeVector(strings.NewReader(victoria), 1<<20)
	if err != nil || len(got) != 1 || got[0].Value != 42 {
		t.Fatalf("victoria: got %+v, %v", got, err)
	}
}

func TestDecodeVector_ErrorsAndLimit(t *testing.T) {
	cases := map[string]string{
		"store error":  `{"status":"error","errorType":"bad_data","error":"parse error"}`,
		"not a vector": `{"status":"success","data":{"resultType":"matrix","result":[]}}`,
		"garbage":      `<html>`,
	}
	for name, body := range cases {
		if _, err := decodeVector(strings.NewReader(body), 1<<20); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
	body := `{"status":"success","data":{"resultType":"vector","result":[]}}`
	if _, err := decodeVector(strings.NewReader(body), int64(len(body))); err != nil {
		t.Fatalf("a body of exactly the limit must decode: %v", err)
	}
	_, err := decodeVector(strings.NewReader(body), int64(len(body)-5))
	if err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Fatalf("a body over the limit must fail as too large, got %v", err)
	}
}

func TestClassifyQueryError(t *testing.T) {
	resource := schema.GroupResource{Resource: "services"}
	cases := []struct {
		err    error
		reason string
		code   int
	}{
		{apierrors.NewForbidden(resource, "prometheus", errors.New("rbac")), ReasonForbidden, 403},
		{apierrors.NewUnauthorized("expired"), ReasonForbidden, 401},
		{apierrors.NewNotFound(resource, "nope"), ReasonNotFound, 404},
		{apierrors.NewServiceUnavailable("no endpoints available for service"), ReasonUnavailable, 503},
		{apierrors.NewBadRequest("parse error"), ReasonError, 400},
		{errors.New("dial tcp: i/o timeout"), ReasonUnavailable, 0},
	}
	for _, c := range cases {
		var queryErr *QueryError
		if !errors.As(classifyQueryError(c.err), &queryErr) || queryErr.Reason != c.reason || queryErr.Code != c.code {
			t.Errorf("%v: got %+v, want %s/%d", c.err, queryErr, c.reason, c.code)
		}
	}
	// A 401 through the proxy is a refusal of the store: the same
	// reason as a 403, never anything the cluster sign-in is told about.
}

// TestProxyQuerier_ServiceProxyPath checks the request a query makes: the
// service proxy path with the path prefix, the query and the store-side
// timeout.
func TestProxyQuerier_ServiceProxyPath(t *testing.T) {
	var gotPath, gotQuery, gotTimeout string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotQuery, gotTimeout = r.URL.Path, r.URL.Query().Get("query"), r.URL.Query().Get("timeout")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[{"metric":{},"value":[1,"7"]}]}}`))
	}))
	defer server.Close()
	querier := testProxyQuerier(t, server.URL)
	endpoint := Endpoint{Namespace: "monitoring", Service: "vmselect-main", Scheme: "http", Port: "http", PathPrefix: "/select/0/prometheus"}
	samples, err := querier.Query(context.Background(), endpoint, "count(up)")
	if err != nil || len(samples) != 1 || samples[0].Value != 7 {
		t.Fatalf("got %+v, %v", samples, err)
	}
	wantPath := "/api/v1/namespaces/monitoring/services/http:vmselect-main:http/proxy/select/0/prometheus/api/v1/query"
	// The store's own timeout is ours (10s) minus the margin (2s).
	if gotPath != wantPath || gotQuery != "count(up)" || gotTimeout != "8s" {
		t.Fatalf("request %q query=%q timeout=%q, want %q", gotPath, gotQuery, gotTimeout, wantPath)
	}
}

func testProxyQuerier(t *testing.T, host string) *proxyQuerier {
	t.Helper()
	client, err := kubernetes.NewForConfig(&rest.Config{Host: host})
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.MetricsStoreConfig{
		QueryTimeout: 10 * time.Second, QueryTimeoutMargin: 2 * time.Second, MaxResponseBytes: 1 << 20,
		History: config.MetricsHistoryConfig{Timeout: 30 * time.Second},
	}
	return newProxyQuerier(client, cfg)
}

// TestMarkTimedOut: the store's 503 / 504 counts as giving up on the query
// only when it came as the timeout Scout gave the store ran out.
func TestMarkTimedOut(t *testing.T) {
	cases := []struct {
		err     *QueryError
		elapsed time.Duration
		want    bool
	}{
		{&QueryError{Code: 503, FromStore: true}, 27 * time.Second, true},
		{&QueryError{Code: 504, FromStore: true}, 28 * time.Second, true},
		{&QueryError{Code: 503, FromStore: true}, 2 * time.Second, false}, // busy or starting
		{&QueryError{Code: 503}, 28 * time.Second, false},                 // the API server's own 503
		{&QueryError{Code: 422, FromStore: true}, 28 * time.Second, false},
	}
	q := testProxyQuerier(t, "http://unused")
	heavy := q.heavyAfter(28 * time.Second) // range: min(0.9 × 28s, the instant timeout 10s)
	if heavy != 10*time.Second {
		t.Fatalf("heavyAfter %s", heavy)
	}
	cases[0].elapsed, cases[1].elapsed = 12*time.Second, 25*time.Second // a store limit of its own at 12s still counts
	for _, c := range cases {
		markTimedOut(c.err, c.elapsed, heavy)
		if c.err.TimedOut != c.want {
			t.Errorf("%+v after %s: TimedOut %v, want %v", c.err, c.elapsed, c.err.TimedOut, c.want)
		}
	}
	if q.heavyAfter(8*time.Second) != time.Duration(float64(8*time.Second)*storeTimeoutShare) {
		t.Fatal("an instant query: 90% of the store's timeout")
	}
}

// TestProxyQuerier_Range checks a range query's parameters and its matrix.
func TestProxyQuerier_Range(t *testing.T) {
	var got url.Values
	var gotPath string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, got = r.URL.Path, r.URL.Query()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"matrix","result":[` +
			`{"metric":{"resource":"cpu"},"values":[[1000,"1"],[1015,"NaN"],[1030,"3"]]}]}}`))
	}))
	defer server.Close()
	endpoint := Endpoint{Namespace: "monitoring", Service: "prometheus", Scheme: "http", Port: "9090"}
	start := time.Unix(1000, 0)
	series, err := testProxyQuerier(t, server.URL).QueryRange(context.Background(), endpoint, "up",
		Range{Start: start, End: start.Add(30 * time.Second), Step: 15 * time.Second})
	if err != nil || len(series) != 1 || len(series[0].Points) != 2 || series[0].Points[1] != (Point{T: 1030, V: 3}) {
		t.Fatalf("got %+v, %v (NaN must be a gap)", series, err)
	}
	if !strings.HasSuffix(gotPath, "/proxy/api/v1/query_range") || got.Get("start") != "1000" || got.Get("end") != "1030" ||
		got.Get("step") != "15" || got.Get("timeout") != "28s" || got.Has("max_lookback") {
		t.Fatalf("request %s %v", gotPath, got)
	}
	endpoint.Kind = KindVictoriaMetrics
	if _, err := testProxyQuerier(t, server.URL).QueryRange(context.Background(), endpoint, "up",
		Range{Start: start, End: start, Step: time.Second}); err != nil || got.Get("max_lookback") != "300s" {
		t.Fatalf("VictoriaMetrics: %v, %v", got, err)
	}
	// Never shorter than the rate window, or rare scrapes leave nothing in it.
	if q := newProxyQuerier(nil, config.MetricsStoreConfig{RateWindow: 20 * time.Minute}); q.lookback != 20*time.Minute {
		t.Fatalf("lookback %s", q.lookback)
	}
}

// TestProxyQuerier_StoreAnswerVersusProxyRefusal: a 503 the store itself sent
// (its JSON error body through the proxy) is FromStore; the API server's own
// 503 (a Status: no endpoints) and a transport failure are not.
func TestProxyQuerier_StoreAnswerVersusProxyRefusal(t *testing.T) {
	cases := map[string]struct {
		body      string
		fromStore bool
	}{
		"store gave up": {`{"status":"error","errorType":"timeout","error":"query timed out in expression evaluation"}`, true},
		"no endpoints": {`{"kind":"Status","apiVersion":"v1","status":"Failure",` +
			`"message":"no endpoints available for service \"prometheus\"","reason":"ServiceUnavailable","code":503}`, false},
	}
	for name, c := range cases {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(c.body))
		}))
		_, err := testProxyQuerier(t, server.URL).Query(context.Background(), Endpoint{Namespace: "m", Service: "prometheus", Scheme: "http", Port: "9090"}, "up")
		server.Close()
		var queryErr *QueryError
		if !errors.As(err, &queryErr) || queryErr.Code != 503 || queryErr.FromStore != c.fromStore {
			t.Errorf("%s: got %+v, want FromStore=%v", name, queryErr, c.fromStore)
		}
	}
	_, err := testProxyQuerier(t, "http://127.0.0.1:1").Query(context.Background(), Endpoint{Namespace: "m", Service: "p", Scheme: "http", Port: "1"}, "up")
	var queryErr *QueryError
	if !errors.As(err, &queryErr) || queryErr.FromStore {
		t.Fatalf("a transport failure is not the store's answer: %+v", queryErr)
	}
}
