// clusters_test.go — coverage for the buildClusterInfo pure helper, its catalog
// fields and enum normalisation, plus buildValidationProgress.
//
// What this file tests:
//   - buildClusterInfo maps the Scout cluster reason enum onto the
//     frontend ClusterInfo.Reason string, so the typed sign-in-expired signal
//     reaches the Wails (Desktop) leg.
//   - Both near-duplicate proto messages — *scoutv1.ClusterInfo (ListClusters
//     snapshot) and *scoutv1.Cluster (WatchClusters stream) — satisfy the
//     clusterProtoView accessor interface and flow through the SAME helper,
//     locking parity from a single source.
//   - id / provider / phase are carried on both paths; a remote record
//     (context = id = the provider's key, name ≠ context) keeps its key in Context; the
//     enums land on the same values grpcWeb-mappers-core.ts produces
//     (UNSPECIFIED and unknown provider → DIRECT, unknown status → UNKNOWN,
//     unknown phase / reason → UNSPECIFIED); the JSON keys match the
//     types-core.ts ClusterInfo fields.
//   - buildValidationProgress copies every ValidationProgress field, Skipped
//     included. The struct is assembled field by field, so a field that
//     exists in the proto but is not copied here silently never reaches the
//     frontend.
//
// Why a pure-helper test (not TestWatchClusters / TestListClusters): those
// methods emit through runtime.EventsEmit inside a goroutine and return nothing,
// so they can't be asserted without a fake stream client + Wails context (the
// existing unit layer deliberately avoids that, see observability_test.go). The
// helper is the testable seam — no Scout mock, no wailsCtx needed.
package backend

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"
	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

// remoteID is a remote cluster's key as an extension's provider would give it.
const remoteID = "remote-3f2a9c1e-7b4d-4e8a-9c2f-1d5e6a7b8c9d"

// TestBuildClusterInfo_FromClusterInfo covers the ListClusters snapshot path:
// the helper accepts *scoutv1.ClusterInfo and maps NEEDS_AUTH + all 7 other fields.
func TestBuildClusterInfo_FromClusterInfo(t *testing.T) {
	in := &scoutv1.ClusterInfo{
		Name:         "c1",
		Server:       "https://c1.example:6443",
		Context:      "ctx-c1",
		Namespace:    "default",
		Status:       scoutv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY,
		Version:      "v1.29.0",
		ErrorMessage: "exec credential plugin: token expired",
		Reason:       scoutv1.ClusterStatusReason_CLUSTER_STATUS_REASON_NEEDS_AUTH,
	}

	got := buildClusterInfo(in)

	if got.Reason != "CLUSTER_STATUS_REASON_NEEDS_AUTH" {
		t.Fatalf("Reason = %q, want CLUSTER_STATUS_REASON_NEEDS_AUTH", got.Reason)
	}
	if got.Name != "c1" {
		t.Errorf("Name = %q, want c1", got.Name)
	}
	if got.Server != "https://c1.example:6443" {
		t.Errorf("Server = %q, want https://c1.example:6443", got.Server)
	}
	if got.Context != "ctx-c1" {
		t.Errorf("Context = %q, want ctx-c1", got.Context)
	}
	if got.Namespace != "default" {
		t.Errorf("Namespace = %q, want default", got.Namespace)
	}
	if got.Status != "CLUSTER_STATUS_UNHEALTHY" {
		t.Errorf("Status = %q, want CLUSTER_STATUS_UNHEALTHY", got.Status)
	}
	if got.Version != "v1.29.0" {
		t.Errorf("Version = %q, want v1.29.0", got.Version)
	}
	if got.ErrorMessage != "exec credential plugin: token expired" {
		t.Errorf("ErrorMessage = %q, want exec credential plugin: token expired", got.ErrorMessage)
	}
}

// TestBuildClusterInfo_FromCluster covers the WatchClusters stream path: the
// helper accepts *scoutv1.Cluster (the distinct near-duplicate message) and maps
// the default/auto-clear reason (UNSPECIFIED) — locking parity from the same
// single source as the snapshot path above (the auto-clear base).
func TestBuildClusterInfo_FromCluster(t *testing.T) {
	in := &scoutv1.Cluster{
		Name:    "c2",
		Server:  "https://c2.example:6443",
		Context: "ctx-c2",
		Status:  scoutv1.ClusterStatus_CLUSTER_STATUS_HEALTHY,
		Reason:  scoutv1.ClusterStatusReason_CLUSTER_STATUS_REASON_UNSPECIFIED,
	}

	got := buildClusterInfo(in)

	if got.Reason != "CLUSTER_STATUS_REASON_UNSPECIFIED" {
		t.Fatalf("Reason = %q, want CLUSTER_STATUS_REASON_UNSPECIFIED", got.Reason)
	}
	if got.Name != "c2" {
		t.Errorf("Name = %q, want c2", got.Name)
	}
	if got.Status != "CLUSTER_STATUS_HEALTHY" {
		t.Errorf("Status = %q, want CLUSTER_STATUS_HEALTHY", got.Status)
	}
}

// TestBuildClusterInfo_LastCheck covers lastCheck on both proto messages: unix ms
// when set, omitted (0, and absent from JSON) when unset or the zero instant —
// the same rule as grpcWeb-mappers-core.ts optionalTimestampMillis.
func TestBuildClusterInfo_LastCheck(t *testing.T) {
	checked := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	views := map[string]clusterProtoView{
		"snapshot": &scoutv1.ClusterInfo{Context: remoteID, LastCheck: timestamppb.New(checked)},
		"stream":   &scoutv1.Cluster{Context: remoteID, LastCheck: timestamppb.New(checked)},
	}
	for path, view := range views {
		if got := buildClusterInfo(view).LastCheck; got != checked.UnixMilli() {
			t.Errorf("%s: LastCheck = %d, want %d", path, got, checked.UnixMilli())
		}
	}
	for name, view := range map[string]clusterProtoView{
		"unset":        &scoutv1.Cluster{Context: remoteID},
		"zero instant": &scoutv1.Cluster{Context: remoteID, LastCheck: timestamppb.New(time.Unix(0, 0))},
	} {
		info := buildClusterInfo(view)
		if info.LastCheck != 0 {
			t.Errorf("%s: LastCheck = %d, want 0", name, info.LastCheck)
		}
		encoded, err := json.Marshal(info)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(encoded), "lastCheck") {
			t.Errorf("%s: lastCheck is not omitted: %s", name, encoded)
		}
	}
}

// TestBuildClusterInfo_TunnelReplicas pins the partial loss on both
// proto messages, the same way grpcWeb-mappers-core.ts mapTunnelReplicas does:
// absent, no expected replica and a full set are all omitted.
func TestBuildClusterInfo_TunnelReplicas(t *testing.T) {
	views := map[string]clusterProtoView{
		"snapshot": &scoutv1.ClusterInfo{Context: remoteID, TunnelReplicas: &scoutv1.TunnelReplicas{Expected: 3, Connected: 2}},
		"stream":   &scoutv1.Cluster{Context: remoteID, TunnelReplicas: &scoutv1.TunnelReplicas{Expected: 3, Connected: 2}},
	}
	for path, view := range views {
		if got := buildClusterInfo(view).TunnelReplicas; got == nil || *got != (TunnelReplicas{Expected: 3, Connected: 2}) {
			t.Errorf("%s: TunnelReplicas = %+v", path, got)
		}
	}
	none := buildClusterInfo(&scoutv1.Cluster{Context: remoteID, TunnelReplicas: &scoutv1.TunnelReplicas{Expected: 3}})
	if none.TunnelReplicas == nil || *none.TunnelReplicas != (TunnelReplicas{Expected: 3}) {
		t.Errorf("no tunnel on any replica = %+v", none.TunnelReplicas)
	}
	for name, view := range map[string]clusterProtoView{
		"unset":       &scoutv1.Cluster{Context: remoteID},
		"no replica":  &scoutv1.Cluster{Context: remoteID, TunnelReplicas: &scoutv1.TunnelReplicas{}},
		"full set":    &scoutv1.Cluster{Context: remoteID, TunnelReplicas: &scoutv1.TunnelReplicas{Expected: 3, Connected: 3}},
		"above count": &scoutv1.Cluster{Context: remoteID, TunnelReplicas: &scoutv1.TunnelReplicas{Expected: 2, Connected: 5}},
	} {
		encoded, err := json.Marshal(buildClusterInfo(view))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(encoded), "tunnelReplicas") {
			t.Errorf("%s: tunnelReplicas is not omitted: %s", name, encoded)
		}
	}
}

// TestBuildClusterInfo_CatalogRecords covers the catalog fields on both proto
// messages. Every fixture has name ≠ context, so a mapping that keyed on (or
// swapped) the two cannot pass; the remote fixture is the shape scout's catalog
// projection publishes (context = id = the provider's key, status UNKNOWN, no server).
func TestBuildClusterInfo_CatalogRecords(t *testing.T) {
	directWant := ClusterInfo{
		Name:     "prod",
		Server:   "https://prod.example:6443",
		Context:  "arn:aws:eks:eu-west-1:123456789012:cluster/prod",
		ID:       "arn:aws:eks:eu-west-1:123456789012:cluster/prod",
		Provider: "CLUSTER_PROVIDER_DIRECT",
		Phase:    "CLUSTER_PHASE_UNSPECIFIED",
		Status:   "CLUSTER_STATUS_HEALTHY",
		Reason:   "CLUSTER_STATUS_REASON_UNSPECIFIED",
	}
	remoteWant := ClusterInfo{
		Name:     "spoke",
		Context:  remoteID,
		ID:       remoteID,
		Provider: "CLUSTER_PROVIDER_REMOTE",
		Phase:    "CLUSTER_PHASE_ACTIVE",
		Status:   "CLUSTER_STATUS_UNKNOWN",
		Reason:   "CLUSTER_STATUS_REASON_UNSPECIFIED",
	}

	tests := []struct {
		name string
		in   clusterProtoView
		want ClusterInfo
	}{
		{
			name: "direct, snapshot",
			in: &scoutv1.ClusterInfo{
				Name: "prod", Server: directWant.Server, Context: directWant.Context, Id: directWant.ID,
				Provider: scoutv1.ClusterProvider_CLUSTER_PROVIDER_DIRECT,
				Status:   scoutv1.ClusterStatus_CLUSTER_STATUS_HEALTHY,
			},
			want: directWant,
		},
		{
			name: "direct, stream",
			in: &scoutv1.Cluster{
				Name: "prod", Server: directWant.Server, Context: directWant.Context, Id: directWant.ID,
				Provider: scoutv1.ClusterProvider_CLUSTER_PROVIDER_DIRECT,
				Status:   scoutv1.ClusterStatus_CLUSTER_STATUS_HEALTHY,
			},
			want: directWant,
		},
		{
			name: "remote, snapshot",
			in: &scoutv1.ClusterInfo{
				Name: "spoke", Context: remoteID, Id: remoteID,
				Provider: scoutv1.ClusterProvider_CLUSTER_PROVIDER_REMOTE,
				Phase:    scoutv1.ClusterPhase_CLUSTER_PHASE_ACTIVE,
				Status:   scoutv1.ClusterStatus_CLUSTER_STATUS_UNKNOWN,
			},
			want: remoteWant,
		},
		{
			name: "remote, stream",
			in: &scoutv1.Cluster{
				Name: "spoke", Context: remoteID, Id: remoteID,
				Provider: scoutv1.ClusterProvider_CLUSTER_PROVIDER_REMOTE,
				Phase:    scoutv1.ClusterPhase_CLUSTER_PHASE_ACTIVE,
				Status:   scoutv1.ClusterStatus_CLUSTER_STATUS_UNKNOWN,
			},
			want: remoteWant,
		},
		{
			// An older scout fills neither id nor provider: the record is
			// direct, and id stays empty rather than being guessed from context.
			name: "older scout — provider UNSPECIFIED → DIRECT",
			in: &scoutv1.ClusterInfo{
				Name: "prod", Server: directWant.Server, Context: directWant.Context,
				Status: scoutv1.ClusterStatus_CLUSTER_STATUS_HEALTHY,
			},
			want: func() ClusterInfo { w := directWant; w.ID = ""; return w }(),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := buildClusterInfo(tt.in); got != tt.want {
				t.Errorf("buildClusterInfo() =\n  %+v\nwant\n  %+v", got, tt.want)
			}
		})
	}
}

// TestBuildClusterInfo_UnknownEnumValues pins what a value newer than this
// client becomes on the Wails leg — the same literal grpcWeb-mappers-core.ts
// picks. Before the catalog fields Status went through .String() and an unknown value
// reached the store as "99", outside the ClusterStatus union.
func TestBuildClusterInfo_UnknownEnumValues(t *testing.T) {
	for _, in := range []clusterProtoView{
		&scoutv1.ClusterInfo{
			Name: "c", Context: "c",
			Status:   scoutv1.ClusterStatus(99),
			Reason:   scoutv1.ClusterStatusReason(99),
			Provider: scoutv1.ClusterProvider(99),
			Phase:    scoutv1.ClusterPhase(99),
		},
		&scoutv1.Cluster{
			Name: "c", Context: "c",
			Status:   scoutv1.ClusterStatus(99),
			Reason:   scoutv1.ClusterStatusReason(99),
			Provider: scoutv1.ClusterProvider(99),
			Phase:    scoutv1.ClusterPhase(99),
		},
	} {
		got := buildClusterInfo(in)
		if got.Status != "CLUSTER_STATUS_UNKNOWN" {
			t.Errorf("%T: Status = %q, want CLUSTER_STATUS_UNKNOWN", in, got.Status)
		}
		if got.Reason != "CLUSTER_STATUS_REASON_UNSPECIFIED" {
			t.Errorf("%T: Reason = %q, want CLUSTER_STATUS_REASON_UNSPECIFIED", in, got.Reason)
		}
		if got.Provider != "CLUSTER_PROVIDER_DIRECT" {
			t.Errorf("%T: Provider = %q, want CLUSTER_PROVIDER_DIRECT", in, got.Provider)
		}
		if got.Phase != "CLUSTER_PHASE_UNSPECIFIED" {
			t.Errorf("%T: Phase = %q, want CLUSTER_PHASE_UNSPECIFIED", in, got.Phase)
		}
	}
}

// TestClusterEnumMappers_CoverGeneratedValues walks every value the generated
// Go enums name and checks it against a table of deliberate decisions. When
// scout adds a value, the missing table entry fails this test: decide its
// frontend literal, extend the mapper, the union in types-core.ts and the
// matching switch in grpcWeb-mappers-core.ts together.
func TestClusterEnumMappers_CoverGeneratedValues(t *testing.T) {
	check := func(t *testing.T, names map[int32]string, want map[int32]string, mapper func(int32) string) {
		t.Helper()
		for v, name := range names {
			w, ok := want[v]
			if !ok {
				t.Errorf("generated value %s (%d) has no deliberate frontend mapping", name, v)
				continue
			}
			if got := mapper(v); got != w {
				t.Errorf("%s (%d) → %q, want %q", name, v, got, w)
			}
		}
	}

	t.Run("ClusterStatus", func(t *testing.T) {
		check(t, scoutv1.ClusterStatus_name, map[int32]string{
			0: "CLUSTER_STATUS_UNKNOWN",
			1: "CLUSTER_STATUS_HEALTHY",
			2: "CLUSTER_STATUS_UNHEALTHY",
			3: "CLUSTER_STATUS_UNVERIFIED",
			4: "CLUSTER_STATUS_DEGRADED", // remote clusters
		}, func(v int32) string { return clusterStatusString(scoutv1.ClusterStatus(v)) })
	})
	t.Run("ClusterStatusReason", func(t *testing.T) {
		check(t, scoutv1.ClusterStatusReason_name, map[int32]string{
			0: "CLUSTER_STATUS_REASON_UNSPECIFIED",
			1: "CLUSTER_STATUS_REASON_NEEDS_AUTH",
			// remote-cluster health
			2: "CLUSTER_STATUS_REASON_TUNNEL_UNAVAILABLE",
			3: "CLUSTER_STATUS_REASON_GATEWAY_UNAVAILABLE",
			4: "CLUSTER_STATUS_REASON_API_UNAVAILABLE",
			5: "CLUSTER_STATUS_REASON_AUTH_REJECTED",
			6: "CLUSTER_STATUS_REASON_RBAC_MISSING",
			7: "CLUSTER_STATUS_REASON_ACCESS_REVOKED",
			8: "CLUSTER_STATUS_REASON_ACCESS_UNAVAILABLE",
		}, func(v int32) string { return clusterStatusReasonString(scoutv1.ClusterStatusReason(v)) })
	})
	t.Run("ClusterProvider", func(t *testing.T) {
		check(t, scoutv1.ClusterProvider_name, map[int32]string{
			0: "CLUSTER_PROVIDER_DIRECT", // older scout
			1: "CLUSTER_PROVIDER_DIRECT",
			2: "CLUSTER_PROVIDER_REMOTE",
		}, func(v int32) string { return clusterProviderString(scoutv1.ClusterProvider(v)) })
	})
	t.Run("ClusterPhase", func(t *testing.T) {
		check(t, scoutv1.ClusterPhase_name, map[int32]string{
			0: "CLUSTER_PHASE_UNSPECIFIED",
			1: "CLUSTER_PHASE_PENDING",
			2: "CLUSTER_PHASE_ACTIVE",
			3: "CLUSTER_PHASE_REVOKED",
			4: "CLUSTER_PHASE_ERROR",
		}, func(v int32) string { return clusterPhaseString(scoutv1.ClusterPhase(v)) })
	})
}

// TestClusterInfo_JSONShape pins the wire keys against the types-core.ts
// ClusterInfo fields — the Wails transport casts this JSON straight into that
// type, so a renamed tag would silently blank the field. Also pins that the
// zero value HEARTBEAT / VALIDATION_PROGRESS events carry grows no provider or
// phase keys (the gRPC-Web placeholder cluster has none either).
func TestClusterInfo_JSONShape(t *testing.T) {
	remote := buildClusterInfo(&scoutv1.Cluster{
		Name: "spoke", Context: remoteID, Id: remoteID,
		Provider: scoutv1.ClusterProvider_CLUSTER_PROVIDER_REMOTE,
		Phase:    scoutv1.ClusterPhase_CLUSTER_PHASE_PENDING,
	})
	raw, err := json.Marshal(remote)
	if err != nil {
		t.Fatalf("marshal remote: %v", err)
	}
	var gotRemote map[string]any
	if err := json.Unmarshal(raw, &gotRemote); err != nil {
		t.Fatalf("unmarshal remote: %v", err)
	}
	wantRemote := map[string]any{
		"name":     "spoke",
		"server":   "",
		"context":  remoteID,
		"id":       remoteID,
		"provider": "CLUSTER_PROVIDER_REMOTE",
		"phase":    "CLUSTER_PHASE_PENDING",
		"status":   "CLUSTER_STATUS_UNKNOWN",
		"reason":   "CLUSTER_STATUS_REASON_UNSPECIFIED",
	}
	if !reflect.DeepEqual(gotRemote, wantRemote) {
		t.Errorf("remote JSON =\n  %v\nwant\n  %v", gotRemote, wantRemote)
	}

	raw, err = json.Marshal(ClusterInfo{})
	if err != nil {
		t.Fatalf("marshal zero value: %v", err)
	}
	if got, want := string(raw), `{"name":"","server":"","context":"","status":""}`; got != want {
		t.Errorf("zero-value JSON = %s, want %s", got, want)
	}
}

// TestBuildValidationProgress covers the three shapes the frontend has to tell
// apart. The last two share done=0/total=0 and differ ONLY in
// Skipped: one is an empty kubeconfig (normal), the other is a pass that skipped
// every registered cluster (broken). Dropping Skipped in the mapping collapses
// them back into one indistinguishable event.
func TestBuildValidationProgress(t *testing.T) {
	tests := []struct {
		name string
		in   *scoutv1.ValidationProgress
		want ValidationProgress
	}{
		{
			name: "healthy pass in flight — nothing skipped",
			in: &scoutv1.ValidationProgress{
				Done:     34,
				Total:    58,
				Kind:     scoutv1.ValidationPassKind_VALIDATION_PASS_KIND_INITIAL,
				Finished: false,
				Skipped:  0,
			},
			want: ValidationProgress{
				Done:     34,
				Total:    58,
				Kind:     "VALIDATION_PASS_KIND_INITIAL",
				Finished: false,
				Skipped:  0,
			},
		},
		{
			name: "pass that skipped nine clusters — the denominator-shrink shape",
			in: &scoutv1.ValidationProgress{
				Done:     49,
				Total:    49,
				Kind:     scoutv1.ValidationPassKind_VALIDATION_PASS_KIND_FORCED,
				Finished: true,
				Skipped:  9,
			},
			want: ValidationProgress{
				Done:     49,
				Total:    49,
				Kind:     "VALIDATION_PASS_KIND_FORCED",
				Finished: true,
				Skipped:  9,
			},
		},
		{
			name: "pass that skipped EVERYTHING — total=0 but skipped>0",
			in: &scoutv1.ValidationProgress{
				Done:     0,
				Total:    0,
				Kind:     scoutv1.ValidationPassKind_VALIDATION_PASS_KIND_PERIODIC,
				Finished: true,
				Skipped:  58,
			},
			want: ValidationProgress{
				Done:     0,
				Total:    0,
				Kind:     "VALIDATION_PASS_KIND_PERIODIC",
				Finished: true,
				Skipped:  58,
			},
		},
		{
			name: "empty kubeconfig — total=0 AND skipped=0",
			in: &scoutv1.ValidationProgress{
				Done:     0,
				Total:    0,
				Kind:     scoutv1.ValidationPassKind_VALIDATION_PASS_KIND_PERIODIC,
				Finished: true,
				Skipped:  0,
			},
			want: ValidationProgress{
				Done:     0,
				Total:    0,
				Kind:     "VALIDATION_PASS_KIND_PERIODIC",
				Finished: true,
				Skipped:  0,
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := buildValidationProgress(tt.in)
			if got == nil {
				t.Fatal("buildValidationProgress returned nil for a non-nil payload")
			}
			if *got != tt.want {
				t.Errorf("buildValidationProgress() = %+v, want %+v", *got, tt.want)
			}
		})
	}
}
