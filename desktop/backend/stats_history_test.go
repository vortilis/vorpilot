// stats_history_test.go — the JS shape of GetUsageHistory: gaps as
// null, times in milliseconds, enums as strings, empty lists as [].
package backend

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

func TestConvertUsageHistoryResponse(t *testing.T) {
	limit, full := 2.0, int64(3600)
	resp := &scoutv1.GetUsageHistoryResponse{
		Source:      scoutv1.UsageSource_USAGE_SOURCE_STORE,
		Start:       timestamppb.New(time.Unix(1000, 0)),
		StepSeconds: 15,
		Points:      3,
		Series: []*scoutv1.UsageSeries{
			{Metric: scoutv1.UsageMetric_USAGE_METRIC_CPU, Values: []float64{1, 0, 3}, Gaps: []uint32{1}},
			{Metric: scoutv1.UsageMetric(99), Values: []float64{1}},
		},
		Restarts:       []*scoutv1.UsageRestart{{At: timestamppb.New(time.Unix(1015, 0)), Pod: "p", Container: "c", Oom: true}},
		RequestsSource: scoutv1.UsageRequestsSource_USAGE_REQUESTS_SOURCE_CURRENT,
		Current:        &scoutv1.UsageResources{Pods: 2, CpuRequests: 1, CpuLimits: &limit},
		FullInSeconds:  &full,
	}
	raw, err := json.Marshal(convertUsageHistoryResponse(resp))
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	for _, want := range []string{
		`"source":"store"`, `"startMs":1000000`, `"values":[1,null,3]`, `"metric":"cpu"`, `"atMs":1015000`,
		`"oom":true`, `"requestsSource":"current"`, `"cpuLimits":2`, `"fullInSeconds":3600`,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %s in %s", want, text)
		}
	}
	if strings.Contains(text, "memoryLimits") || strings.Contains(text, "podsKnownSinceMs") || strings.Count(text, `"metric"`) != 1 {
		t.Errorf("unset fields omitted, an unknown metric dropped: %s", text)
	}

	none, _ := json.Marshal(convertUsageHistoryResponse(&scoutv1.GetUsageHistoryResponse{Source: scoutv1.UsageSource_USAGE_SOURCE_NONE, Reason: "not_found"}))
	if !strings.Contains(string(none), `"series":[]`) || !strings.Contains(string(none), `"restarts":[]`) || !strings.Contains(string(none), `"source":"none"`) {
		t.Fatalf("empty lists must be [] and source none: %s", none)
	}
}

func TestGetUsageHistory_RefusesUnknownKindAndWindow(t *testing.T) {
	b := &ScoutBackend{}
	if _, err := b.GetUsageHistory(UsageHistoryRequest{ClusterID: "c", Kind: "Service", Window: "1h"}); err == nil {
		t.Error("a kind without a history must be refused before calling Scout")
	}
	if _, err := b.GetUsageHistory(UsageHistoryRequest{ClusterID: "c", Kind: "Pod", Window: "30d"}); err == nil {
		t.Error("an unknown window must be refused before calling Scout")
	}
}
