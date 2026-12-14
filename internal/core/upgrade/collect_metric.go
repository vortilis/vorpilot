// collect_metric.go: apiserver_requested_deprecated_apis — the API server's
// own count of requests to deprecated versions, labelled with the release
// that removes each (the same lifecycle values apis.go reads). It is a gauge
// per API server instance since it started: the coverage note says so. It
// does not say who calls, so apiserver_request_total, read in the same pass,
// adds the verbs those requests used.
//
// /metrics is large (tens of MB on a busy server), so it is read as a stream,
// line by line, and never held: client_golang writes the families sorted by
// name, so the read stops at the first family after this one, and
// apiserver_request_total comes before it. Request_total is summed by
// resource, version and verb as it is read (any version: a CRD may deprecate
// any), so it costs the served resources times the verbs, not the series.
package upgrade

import (
	"bufio"
	"context"
	"errors"
	"io"
	"strconv"
	"strings"
)

const (
	deprecatedAPIsMetric = "apiserver_requested_deprecated_apis"
	requestTotalMetric   = "apiserver_request_total"
)

// requestKey names a resource at a version, as both metrics label it.
type requestKey struct{ group, version, resource, subresource string }

// metricsNote is the coverage note of the metric: what it can and cannot see.
const metricsNote = "Counted by one API server instance since it last started."

// errMetricsTooLarge: the limit came before the family.
var errMetricsTooLarge = errors.New("metrics larger than the check reads")

// collectRequests reads the metric's series.
func collectRequests(ctx context.Context, raw RawGetter, current Minor, opts Options) ([]DeprecatedRequest, Coverage) {
	if raw == nil {
		return nil, Coverage{State: CoverageNoData, Note: "No client to read the API server's metrics."}
	}
	body, err := raw(ctx, "/metrics", nil, "text/plain")
	if err != nil {
		return nil, coverageOf(err, "read the API server's metrics")
	}
	defer func() { _ = body.Close() }()
	requests, err := parseDeprecatedRequests(body, opts.MetricsByteLimit)
	switch {
	case errors.Is(err, errMetricsTooLarge):
		return nil, Coverage{State: CoverageNoData, Note: "The API server's metrics are larger than the check reads."}
	case err != nil:
		return nil, coverageOf(err, "read the API server's metrics")
	}
	kept := requests[:0]
	for _, request := range requests {
		if request.RemovedIn.IsZero() || current.Less(request.RemovedIn) {
			kept = append(kept, request)
		}
	}
	return kept, Coverage{State: CoverageChecked, Note: metricsNote}
}

// parseDeprecatedRequests reads the series of deprecatedAPIsMetric with a
// value other than 0 from the Prometheus text format, each with the verbs
// apiserver_request_total counted for it, reading at most limit bytes.
func parseDeprecatedRequests(body io.Reader, limit int64) ([]DeprecatedRequest, error) {
	reader := bufio.NewReaderSize(io.LimitReader(body, limit+1), 64<<10)
	var read int64
	var requests []DeprecatedRequest
	verbs := map[requestKey]map[string]int64{}
	for {
		line, err := reader.ReadString('\n')
		read += int64(len(line))
		if read > limit {
			return nil, errMetricsTooLarge
		}
		line = strings.TrimRight(line, "\r\n")
		if family, ok := commentFamily(line); ok && family > deprecatedAPIsMetric {
			break // sorted: the family is past (or absent: no request yet)
		}
		if request, ok := parseRequestSample(line); ok {
			requests = append(requests, request)
		} else {
			countRequestVerb(line, verbs)
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
	}
	for i := range requests {
		request := &requests[i]
		request.Verbs = verbs[requestKey{request.Group, request.Version, request.Resource, request.Subresource}]
	}
	return requests, nil
}

// countRequestVerb adds an apiserver_request_total series to verbs.
func countRequestVerb(line string, verbs map[requestKey]map[string]int64) {
	rest, ok := strings.CutPrefix(line, requestTotalMetric+"{")
	if !ok {
		return
	}
	labels, rest, ok := parseLabels(rest)
	if !ok || labels["version"] == "" || labels["verb"] == "" {
		return
	}
	valueText, _, _ := strings.Cut(strings.TrimSpace(rest), " ")
	value, err := strconv.ParseFloat(valueText, 64)
	if err != nil || value <= 0 {
		return
	}
	key := requestKey{labels["group"], labels["version"], labels["resource"], labels["subresource"]}
	if verbs[key] == nil {
		verbs[key] = map[string]int64{}
	}
	verbs[key][labels["verb"]] += int64(value)
}

// commentFamily reads the family of a "# HELP name …" or "# TYPE name …" line.
func commentFamily(line string) (string, bool) {
	for _, prefix := range []string{"# HELP ", "# TYPE "} {
		if rest, ok := strings.CutPrefix(line, prefix); ok {
			name, _, _ := strings.Cut(rest, " ")
			return name, true
		}
	}
	return "", false
}

// parseRequestSample reads one series line of the metric:
// name{group="…",removed_release="1.32",resource="…",subresource="",version="…"} 1
func parseRequestSample(line string) (DeprecatedRequest, bool) {
	rest, ok := strings.CutPrefix(line, deprecatedAPIsMetric+"{")
	if !ok {
		return DeprecatedRequest{}, false
	}
	labels, rest, ok := parseLabels(rest)
	if !ok {
		return DeprecatedRequest{}, false
	}
	valueText, _, _ := strings.Cut(strings.TrimSpace(rest), " ")
	value, err := strconv.ParseFloat(valueText, 64)
	if err != nil || value == 0 {
		return DeprecatedRequest{}, false
	}
	request := DeprecatedRequest{
		Group: labels["group"], Version: labels["version"],
		Resource: labels["resource"], Subresource: labels["subresource"],
	}
	if removed := labels["removed_release"]; removed != "" {
		request.RemovedIn, _ = ParseMinor(removed)
	}
	return request, request.Version != "" && request.Resource != ""
}

// parseLabels reads `k="v",…}` (the opening brace already read), returning
// the labels and what follows the closing brace.
func parseLabels(text string) (map[string]string, string, bool) {
	labels := map[string]string{}
	for {
		text = strings.TrimLeft(text, " ,")
		if strings.HasPrefix(text, "}") {
			return labels, text[1:], true
		}
		name, rest, ok := strings.Cut(text, "=")
		if !ok || !strings.HasPrefix(rest, `"`) {
			return nil, "", false
		}
		value, after, ok := readQuoted(rest[1:])
		if !ok {
			return nil, "", false
		}
		labels[strings.TrimSpace(name)] = value
		text = after
	}
}

// readQuoted reads a label value up to its closing quote, undoing the
// format's escapes (\\, \", \n).
func readQuoted(text string) (string, string, bool) {
	var value strings.Builder
	for i := 0; i < len(text); i++ {
		switch c := text[i]; c {
		case '"':
			return value.String(), text[i+1:], true
		case '\\':
			if i+1 >= len(text) {
				return "", "", false
			}
			i++
			switch text[i] {
			case 'n':
				value.WriteByte('\n')
			default:
				value.WriteByte(text[i])
			}
		default:
			value.WriteByte(c)
		}
	}
	return "", "", false
}
