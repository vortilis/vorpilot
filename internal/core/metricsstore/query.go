// query.go — instant and range queries against a store through the API
// server's service proxy, the decoding of the Prometheus HTTP API answer
// (which VictoriaMetrics, Thanos, Mimir and Cortex share) and the
// classification of failures into the stable reason codes of types.go.
//
// The answer is decoded as a stream through a reader that fails past
// MaxResponseBytes: a store that answers with more than expected (a query
// matching far more series than designed) costs at most that much, and is
// reported, not buffered.
package metricsstore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/kubernetes"

	"vortilis.com/vorpilot/internal/config"
)

// Sample is one element of an instant vector.
type Sample struct {
	Labels map[string]string
	Value  float64
}

// RangeSeries is one series of a range query: its labels and its points.
type RangeSeries struct {
	Labels map[string]string
	Points []Point
}

// Point is one value of a range series at a Unix time in seconds.
type Point struct {
	T float64
	V float64
}

// Range is the evaluation range of a range query; End is inclusive.
type Range struct {
	Start, End time.Time
	Step       time.Duration
}

// Querier runs queries against a store: instant ones for Cluster Dashboard,
// range ones for the usage history.
type Querier interface {
	Query(ctx context.Context, ep Endpoint, expr string) ([]Sample, error)
	QueryRange(ctx context.Context, ep Endpoint, expr string, r Range) ([]RangeSeries, error)
}

// QueryError is a failed query, classified.
type QueryError struct {
	// Reason is one of the Reason* codes (never ReasonDisabled).
	Reason string
	// Code is the HTTP status when there was one, else 0.
	Code    int
	Message string
	// FromStore: the store itself answered with this failure (its body went
	// through the proxy as is), as opposed to the API server's own refusal
	// (no service, no endpoints, cannot reach it, RBAC) or no answer at all.
	// A store that answers is alive; for the history this tells "the query
	// was too heavy" from "the store is gone". Also set
	// for an answer past MaxResponseBytes.
	FromStore bool
	// Oversized: the answer was past MaxResponseBytes.
	Oversized bool
	// TimedOut: the store's 503 / 504 came when the timeout Scout gave it ran
	// out — it gave up on this query. The same codes earlier mean the store is
	// busy or starting (a concurrency limit, a WAL replay), not that the query
	// is too heavy. Bodies cannot tell: client-go keeps the
	// text only of text/plain answers.
	TimedOut bool
	// Err is the client-go error, for diagnostics.
	Err error
}

func (e *QueryError) Unwrap() error { return e.Err }

func (e *QueryError) Error() string {
	if e.Code != 0 {
		return fmt.Sprintf("%s (HTTP %d): %s", e.Reason, e.Code, e.Message)
	}
	return fmt.Sprintf("%s: %s", e.Reason, e.Message)
}

// proxyQuerier queries through the service proxy of one cluster's API server.
type proxyQuerier struct {
	client       kubernetes.Interface
	timeout      time.Duration // instant queries
	rangeTimeout time.Duration // range queries
	margin       time.Duration // the store's own timeout is ours minus this
	maxBytes     int64
	// lookback: a sample older than this says nothing about now.
	lookback time.Duration
}

// prometheusLookback is Prometheus' own default.
const prometheusLookback = 5 * time.Minute

func newProxyQuerier(client kubernetes.Interface, cfg config.MetricsStoreConfig) *proxyQuerier {
	return &proxyQuerier{
		client: client, timeout: cfg.QueryTimeout, rangeTimeout: cfg.History.Timeout,
		margin: cfg.QueryTimeoutMargin, maxBytes: int64(cfg.MaxResponseBytes),
		lookback: max(prometheusLookback, cfg.RateWindow),
	}
}

// Query runs expr at the store's current time.
func (q *proxyQuerier) Query(ctx context.Context, ep Endpoint, expr string) ([]Sample, error) {
	stream, cancel, err := q.get(ctx, ep, "/api/v1/query", map[string]string{"query": expr}, q.timeout)
	if err != nil {
		return nil, err
	}
	defer cancel()
	defer func() { _ = stream.Close() }() // the answer is already decoded or refused
	return decodeVector(stream, q.maxBytes)
}

// QueryRange runs expr over r.
func (q *proxyQuerier) QueryRange(ctx context.Context, ep Endpoint, expr string, r Range) ([]RangeSeries, error) {
	params := map[string]string{
		"query": expr,
		"start": strconv.FormatInt(r.Start.Unix(), 10),
		"end":   strconv.FormatInt(r.End.Unix(), 10),
		"step":  strconv.FormatInt(int64(r.Step/time.Second), 10),
	}
	if ep.Kind == KindVictoriaMetrics {
		// Its increase() otherwise starts from the last sample before a gap in
		// scraping, however long: all of the gap's CPU lands on one point.
		params["max_lookback"] = promDuration(q.lookback)
	}
	stream, cancel, err := q.get(ctx, ep, "/api/v1/query_range", params, q.rangeTimeout)
	if err != nil {
		return nil, err
	}
	defer cancel()
	defer func() { _ = stream.Close() }()
	return decodeMatrix(stream, q.maxBytes)
}

// get opens one answer. timeout bounds the call; the store gets it minus the
// margin as the query's own, so it stops evaluating a query nobody waits for
// any more, and its refusal of a query too heavy for that time arrives before
// ours ends. cancel ends the call's context once the
// body is read.
func (q *proxyQuerier) get(ctx context.Context, ep Endpoint, path string, params map[string]string, timeout time.Duration) (io.ReadCloser, context.CancelFunc, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	storeTimeout := timeout - q.margin
	if storeTimeout < time.Second {
		storeTimeout = time.Second
	}
	params["timeout"] = strconv.FormatInt(int64(storeTimeout/time.Second), 10) + "s"
	started := time.Now()
	stream, err := q.client.CoreV1().Services(ep.Namespace).
		ProxyGet(ep.Scheme, ep.Service, ep.Port, ep.PathPrefix+path, params).
		Stream(ctx)
	if err != nil {
		cancel()
		classified := classifyQueryError(err)
		markTimedOut(classified, time.Since(started), q.heavyAfter(storeTimeout))
		return nil, nil, classified
	}
	return stream, cancel, nil
}

// storeTimeoutShare: a store refusal after this share of the timeout Scout
// gave it counts as the store giving up on the query (QueryError.TimedOut).
const storeTimeoutShare = 0.9

// heavyAfter is how long a query runs before a 503 / 504 of the store counts
// as the store giving up on it: most of the timeout Scout gave the store, or
// an instant query's whole timeout — a store with a shorter limit of its own
// (Prometheus --query.timeout) answers before the first, and a
// query that ran that long is heavy anyway.
func (q *proxyQuerier) heavyAfter(storeTimeout time.Duration) time.Duration {
	return min(time.Duration(float64(storeTimeout)*storeTimeoutShare), q.timeout)
}

func markTimedOut(err error, elapsed, heavyAfter time.Duration) {
	var queryErr *QueryError
	if errors.As(err, &queryErr) && queryErr.FromStore && (queryErr.Code == 503 || queryErr.Code == 504) &&
		elapsed >= heavyAfter {
		queryErr.TimedOut = true
	}
}

// classifyQueryError maps a client-go failure. Codes come from the API server
// (a Status: no service, no endpoints, RBAC) or from the store relayed by the
// proxy; for Cluster Dashboard both mean the same: forbidden — may not reach the
// store (401 included: a store wanting a tenant header or its own
// credentials); not found or unavailable — nothing usable there now. Only the
// history tells them apart, by FromStore: client-go decodes the API server's
// answer as a Status and wraps any other body as an unexpected server
// response. A query failure never speaks for the cluster's credential: an
// expired one fails the next detection's list calls, which do (detect.go).
func classifyQueryError(err error) error {
	var status apierrors.APIStatus
	if errors.As(err, &status) {
		code := int(status.Status().Code)
		reason := ReasonError
		switch code {
		case 401, 403:
			reason = ReasonForbidden
		case 404:
			reason = ReasonNotFound
		case 429, 502, 503, 504:
			reason = ReasonUnavailable
		}
		return &QueryError{
			Reason: reason, Code: code, Message: status.Status().Message,
			FromStore: apierrors.IsUnexpectedServerError(err), Err: err,
		}
	}
	// Transport, tunnel, timeout: the store or the cluster did not answer.
	return &QueryError{Reason: ReasonUnavailable, Message: err.Error(), Err: err}
}

// promResponse is the Prometheus HTTP API envelope of a query: an instant
// vector (value) or a range matrix (values). VictoriaMetrics adds a "stats"
// object, which is ignored.
type promResponse struct {
	Status    string `json:"status"`
	ErrorType string `json:"errorType"`
	Error     string `json:"error"`
	Data      struct {
		ResultType string `json:"resultType"`
		Result     []struct {
			Metric map[string]string    `json:"metric"`
			Value  [2]json.RawMessage   `json:"value"`
			Values [][2]json.RawMessage `json:"values"`
		} `json:"result"`
	} `json:"data"`
}

// decodeResponse decodes an answer of the expected result type. A failure
// is the store's own: it answered, with too much or with an error.
func decodeResponse(body io.Reader, maxBytes int64, resultType string) (*promResponse, error) {
	limited := &limitedReader{reader: body, remaining: maxBytes}
	var response promResponse
	if err := json.NewDecoder(limited).Decode(&response); err != nil {
		if limited.exceeded {
			return nil, &QueryError{Reason: ReasonError, FromStore: true, Oversized: true, Message: fmt.Sprintf("answer larger than %d bytes", maxBytes)}
		}
		return nil, &QueryError{Reason: ReasonError, Message: "undecodable answer: " + err.Error()}
	}
	if response.Status != "success" {
		return nil, &QueryError{Reason: ReasonError, FromStore: true, Message: response.ErrorType + ": " + response.Error}
	}
	if response.Data.ResultType != resultType {
		return nil, &QueryError{Reason: ReasonError, Message: "answer is a " + response.Data.ResultType + ", not a " + resultType}
	}
	return &response, nil
}

// decodeVector decodes an instant-vector answer. Samples whose value is NaN
// or infinite are dropped: a division by a zero capacity is not usage.
func decodeVector(body io.Reader, maxBytes int64) ([]Sample, error) {
	response, err := decodeResponse(body, maxBytes, "vector")
	if err != nil {
		return nil, err
	}
	samples := make([]Sample, 0, len(response.Data.Result))
	for _, item := range response.Data.Result {
		if _, value, ok := decodePoint(item.Value); ok {
			samples = append(samples, Sample{Labels: item.Metric, Value: value})
		}
	}
	return samples, nil
}

// decodeMatrix decodes a range-matrix answer; NaN and infinite points are
// dropped like samples (a gap, not a value).
func decodeMatrix(body io.Reader, maxBytes int64) ([]RangeSeries, error) {
	response, err := decodeResponse(body, maxBytes, "matrix")
	if err != nil {
		return nil, err
	}
	series := make([]RangeSeries, 0, len(response.Data.Result))
	for _, item := range response.Data.Result {
		points := make([]Point, 0, len(item.Values))
		for _, raw := range item.Values {
			if t, value, ok := decodePoint(raw); ok {
				points = append(points, Point{T: t, V: value})
			}
		}
		series = append(series, RangeSeries{Labels: item.Metric, Points: points})
	}
	return series, nil
}

// decodePoint decodes one [time, "value"] pair.
func decodePoint(raw [2]json.RawMessage) (float64, float64, bool) {
	var t float64
	if err := json.Unmarshal(raw[0], &t); err != nil {
		return 0, 0, false
	}
	var text string
	if err := json.Unmarshal(raw[1], &text); err != nil {
		return 0, 0, false
	}
	value, err := strconv.ParseFloat(text, 64)
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) {
		return 0, 0, false
	}
	return t, value, true
}

// limitedReader returns an error once the body has more than remaining bytes.
// A body of exactly remaining bytes still ends with the reader's own EOF.
type limitedReader struct {
	reader    io.Reader
	remaining int64
	exceeded  bool
}

func (l *limitedReader) Read(p []byte) (int, error) {
	if l.remaining <= 0 {
		var probe [1]byte
		n, err := l.reader.Read(probe[:])
		if n > 0 {
			l.exceeded = true
			return 0, errors.New("answer too large")
		}
		return 0, err
	}
	if int64(len(p)) > l.remaining {
		p = p[:l.remaining]
	}
	n, err := l.reader.Read(p)
	l.remaining -= int64(n)
	return n, err
}
