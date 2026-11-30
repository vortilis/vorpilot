// workloads_test.go - the Desktop's conversion of workload actions to proto
// and of their status updates back: SUSPEND/RESUME and their params, and the
// note and change of a SUCCESS.
package backend

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

func TestBuildWorkloadProtoRequest_SuspendAndResume(t *testing.T) {
	b := &ScoutBackend{}

	req, err := b.buildWorkloadProtoRequest(WorkloadActionRequest{
		ClusterID: "c", Namespace: "ns", WorkloadType: "DAEMONSET", Action: "SUSPEND", Names: []string{"collector"},
		SuspendParams: &SuspendParams{RequireRecord: true},
	})
	require.NoError(t, err)
	assert.Equal(t, scoutv1.WorkloadActionType_SUSPEND, req.Action)
	assert.True(t, req.GetSuspend().GetRequireRecord())

	req, err = b.buildWorkloadProtoRequest(WorkloadActionRequest{
		ClusterID: "c", Namespace: "ns", WorkloadType: "DEPLOYMENT", Action: "RESUME", Names: []string{"web"},
		ResumeParams: &ResumeParams{DefaultReplicas: proto.Int32(2)},
	})
	require.NoError(t, err)
	assert.Equal(t, scoutv1.WorkloadActionType_RESUME, req.Action)
	require.NotNil(t, req.GetResume().DefaultReplicas)
	assert.Equal(t, int32(2), req.GetResume().GetDefaultReplicas())

	// No default: none goes out (a workload with nothing recorded is left).
	req, err = b.buildWorkloadProtoRequest(WorkloadActionRequest{
		ClusterID: "c", Namespace: "ns", WorkloadType: "DEPLOYMENT", Action: "RESUME", Names: []string{"web"},
		ResumeParams: &ResumeParams{},
	})
	require.NoError(t, err)
	assert.Nil(t, req.GetResume().DefaultReplicas)
}

func TestWorkloadStatusFromProto_NoteAndChangeOfASuccess(t *testing.T) {
	status := workloadStatusFromProto(&scoutv1.WorkloadStatusUpdate{
		WorkloadName: "web", Status: scoutv1.WorkloadStatusUpdate_SUCCESS,
		Note: "already at 0", Change: scoutv1.WorkloadStatusUpdate_CHANGE_NONE,
	})
	assert.Equal(t, "SUCCESS", status.Status)
	assert.Equal(t, "already at 0", status.Note)
	assert.Equal(t, "NONE", status.Change)

	failed := workloadStatusFromProto(&scoutv1.WorkloadStatusUpdate{
		WorkloadName: "web", Status: scoutv1.WorkloadStatusUpdate_FAILED, ErrorMessage: "boom",
	})
	assert.Equal(t, "boom", failed.ErrorMessage)
	assert.Empty(t, failed.Change)
}
