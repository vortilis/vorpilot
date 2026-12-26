// actions_test.go covers the Wails-bridge mappers of ActionService
// (actions.go): the apply mode string → proto enum, where an empty string stays
// SSA and an unknown one is an error rather than a silent SSA,
// the per-field validation causes passed to the frontend, and the optional keys
// of a document's apply result, present only when set; and that every argument of
// ApplyManifest reaches Scout.
package backend

import (
	"context"
	"reflect"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"

	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

// applyRecorder is Scout's ActionService keeping the request of ApplyManifest.
type applyRecorder struct {
	scoutv1.ActionServiceClient
	got *scoutv1.ApplyManifestRequest
}

func (c *applyRecorder) ApplyManifest(_ context.Context, req *scoutv1.ApplyManifestRequest, _ ...grpc.CallOption) (*scoutv1.ApplyManifestResponse, error) {
	c.got = req
	return &scoutv1.ApplyManifestResponse{}, nil
}

func TestApplyManifest_PassesEveryArgument(t *testing.T) {
	client := &applyRecorder{}
	b := &ScoutBackend{actionClient: client}
	confirmed := []ConfirmedPreview{{DocumentIndex: 2, Digest: "d"}}
	if _, err := b.ApplyManifest("c", "m", true, true, "UPDATE", true, true, confirmed); err != nil {
		t.Fatal(err)
	}
	want := &scoutv1.ApplyManifestRequest{
		ClusterId: "c", Manifest: "m", DryRun: true, Force: true,
		Mode: scoutv1.ApplyMode_UPDATE, FromExport: true,
		RemoveMissing: true, Confirmed: []*scoutv1.ConfirmedPreview{{DocumentIndex: 2, Digest: "d"}},
	}
	if !proto.Equal(client.got, want) {
		t.Errorf("sent %v, want %v", client.got, want)
	}
}

// debugRecorder is Scout's ActionService keeping the request of
// AddDebugContainer; it adds the container with the Baseline profile.
type debugRecorder struct {
	scoutv1.ActionServiceClient
	got *scoutv1.AddDebugContainerRequest
}

func (c *debugRecorder) AddDebugContainer(_ context.Context, req *scoutv1.AddDebugContainerRequest, _ ...grpc.CallOption) (*scoutv1.AddDebugContainerResponse, error) {
	c.got = req
	return &scoutv1.AddDebugContainerResponse{ContainerName: "debugger-a", PodUid: "u", AppliedProfile: scoutv1.DebugProfile_DEBUG_PROFILE_BASELINE}, nil
}

func TestAddDebugContainer_PassesEveryArgument(t *testing.T) {
	for name, profile := range debugProfiles {
		client := &debugRecorder{}
		b := &ScoutBackend{actionClient: client}
		answer, err := b.AddDebugContainer("c", "n", "p", "busybox", "app", name, 3600)
		if err != nil {
			t.Fatal(err)
		}
		want := &scoutv1.AddDebugContainerRequest{
			ClusterId: "c", Namespace: "n", PodName: "p", Image: "busybox", TargetContainer: "app",
			Profile: profile, LifetimeSeconds: 3600,
		}
		if !proto.Equal(client.got, want) {
			t.Errorf("sent %v, want %v", client.got, want)
		}
		wantAnswer := map[string]interface{}{"containerName": "debugger-a", "podUid": "u", "appliedProfile": "baseline"}
		if !reflect.DeepEqual(answer, wantAnswer) {
			t.Errorf("answered %v, want %v", answer, wantAnswer)
		}
	}
	if len(debugProfiles) != len(scoutv1.DebugProfile_name) {
		t.Errorf("%d profiles have a name for the frontend, Scout knows %d", len(debugProfiles), len(scoutv1.DebugProfile_name))
	}

	client := &debugRecorder{}
	b := &ScoutBackend{actionClient: client}
	if _, err := b.AddDebugContainer("c", "n", "p", "busybox", "", "privileged", 3600); err == nil || client.got != nil {
		t.Errorf("an unknown profile was sent as %v (error %v)", client.got, err)
	}
}

func TestMapApplyResult_OptionalKeysOnlyWhenSet(t *testing.T) {
	bare := mapApplyResult(&scoutv1.ResourceApplyResult{Kind: "Pod", Name: "p"})
	for _, key := range []string{"reason", "fieldErrors", "warnings", "warningsOmitted", "preview"} {
		if _, ok := bare[key]; ok {
			t.Errorf("%s present on a result that has none", key)
		}
	}

	full := mapApplyResult(&scoutv1.ResourceApplyResult{
		Kind: "Pod", Name: "p", Reason: "Invalid",
		FieldErrors:     []*scoutv1.FieldCause{{Field: "spec"}},
		Warnings:        []string{"would violate PodSecurity"},
		WarningsOmitted: 2,
	})
	if full["reason"] != "Invalid" {
		t.Errorf("reason = %v", full["reason"])
	}
	if _, ok := full["fieldErrors"]; !ok {
		t.Error("fieldErrors missing")
	}
	if !reflect.DeepEqual(full["warnings"], []string{"would violate PodSecurity"}) {
		t.Errorf("warnings = %v", full["warnings"])
	}
	if full["warningsOmitted"] != int32(2) {
		t.Errorf("warningsOmitted = %v", full["warningsOmitted"])
	}
}

func TestMapDeployPreview(t *testing.T) {
	bare := mapDeployPreview(&scoutv1.DeployPreview{Digest: "d"})
	for _, key := range []string{"removedFields", "overriddenFields"} {
		if !reflect.DeepEqual(bare[key], []string{}) {
			t.Errorf("%s = %#v, want an empty list and not null", key, bare[key])
		}
	}
	if _, ok := bare["replicas"]; ok {
		t.Error("replicas present though they do not change")
	}
	full := mapDeployPreview(&scoutv1.DeployPreview{
		Digest: "d", RemovedFields: []string{"a"}, RemovedOmitted: 3,
		ChangedLists:     []*scoutv1.ListChange{{Path: "rules", From: 2, To: 1}},
		Replicas:         &scoutv1.ReplicasChange{From: 3, To: 1},
		KeptFields:       []*scoutv1.KeptFields{{Manager: "hpa", Count: 1, Paths: []string{"b"}}},
		OverriddenFields: []string{"c"}, OverriddenOmitted: 4,
	})
	want := map[string]interface{}{
		"digest": "d", "removedFields": []string{"a"}, "removedOmitted": int32(3),
		"changedLists":     []map[string]interface{}{{"path": "rules", "from": int32(2), "to": int32(1)}},
		"replicas":         map[string]interface{}{"from": int64(3), "to": int64(1)},
		"keptFields":       []map[string]interface{}{{"manager": "hpa", "count": int32(1), "paths": []string{"b"}}},
		"overriddenFields": []string{"c"}, "overriddenOmitted": int32(4),
	}
	if !reflect.DeepEqual(full, want) {
		t.Errorf("got %v\nwant %v", full, want)
	}
}

func TestMapApplyMode(t *testing.T) {
	for _, tt := range []struct {
		in   string
		want scoutv1.ApplyMode
	}{
		{"", scoutv1.ApplyMode_SERVER_SIDE_APPLY},
		{"SERVER_SIDE_APPLY", scoutv1.ApplyMode_SERVER_SIDE_APPLY},
		{"UPDATE", scoutv1.ApplyMode_UPDATE},
		{"CREATE", scoutv1.ApplyMode_CREATE},
	} {
		got, err := mapApplyMode(tt.in)
		if err != nil || got != tt.want {
			t.Errorf("mapApplyMode(%q) = %v, %v; want %v", tt.in, got, err, tt.want)
		}
	}
	if _, err := mapApplyMode("create"); err == nil {
		t.Error("an unknown mode must be an error, not SSA")
	}
}

func TestMapFieldErrors(t *testing.T) {
	if got := mapFieldErrors(nil); got != nil {
		t.Errorf("no causes → nil, got %v", got)
	}
	got := mapFieldErrors([]*scoutv1.FieldCause{{
		Field: "spec.containers[0].image", Message: "Required value", Type: "FieldValueRequired",
	}})
	if len(got) != 1 || got[0]["field"] != "spec.containers[0].image" ||
		got[0]["message"] != "Required value" || got[0]["type"] != "FieldValueRequired" {
		t.Errorf("unexpected mapping: %v", got)
	}
}
