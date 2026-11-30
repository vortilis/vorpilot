// Package operations - workload_finish_test.go: a restart, set image or set
// env whose every target failed ends its stream OK after a summary that says
// so, as scale, delete and label do — no error after the summary for one
// transport to read as a failure and the other as a result.
package operations

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

func TestFinishSimpleWorkloadMutation_AllFailedIsASummaryNotAnError(t *testing.T) {
	wh := createTestWorkloadHandler(t)
	recorder := wh.newMetricsRecorder(&pbv1.WorkloadActionRequest{}, "restart")
	for name, finish := range map[string]func(*mockWorkloadActionStream) error{
		"restart": func(s *mockWorkloadActionStream) error {
			return wh.finishRestart(s, time.Now(), 2, 0, 2, []string{"a", "b"}, recorder)
		},
		"set image": func(s *mockWorkloadActionStream) error {
			return wh.finishSetImage(s, time.Now(), 2, 0, 2, []string{"a", "b"}, recorder)
		},
		"set env": func(s *mockWorkloadActionStream) error {
			return wh.finishSimpleWorkloadMutation(s, time.Now(), 2, 0, 2, []string{"a", "b"}, recorder, "SET_ENV operation completed")
		},
	} {
		t.Run(name, func(t *testing.T) {
			stream := &mockWorkloadActionStream{}
			require.NoError(t, finish(stream))
			require.Len(t, stream.updates, 1)
			summary := stream.updates[0].GetSummary()
			require.NotNil(t, summary)
			assert.Equal(t, int32(2), summary.Failed)
			assert.Zero(t, summary.Successful)
			assert.Equal(t, []string{"a", "b"}, summary.FailedTargets)
		})
	}
}
