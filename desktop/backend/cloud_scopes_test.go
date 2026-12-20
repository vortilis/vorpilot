// cloud_scopes_test.go — a discovery listing all of an identity's scopes,
// over a fake cloud (no CLI):
//   - listed after the check, with the chosen ones, each once; a failed list
//     of scopes adds nothing until it runs again, one refused with an API off
//     fails too; a failed check skips it;
//   - cancelled while it runs, or as its scopes came, the job still ends and
//     a retry lists each scope once;
//   - the request's rules.
package backend

import (
	"context"
	"reflect"
	"testing"
)

// unitScopes are the snapshot's units of identity and stage: scope -> state.
func unitScopes(t *testing.T, snapshot CloudJobSnapshot, identity, stage string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, u := range snapshot.Units {
		if u.Identity != identity || u.Stage != stage {
			continue
		}
		if _, twice := out[u.Scope]; twice {
			t.Fatalf("%s %s %q has two units", identity, stage, u.Scope)
		}
		out[u.Scope] = u.State
	}
	return out
}

// TestCloudService_AllScopes: an identity with AllScopes lists every scope
// its CLI lists after the check, and the chosen ones too, each once; a
// failed list of scopes adds nothing and adds them when run again; one
// refused because an API is off fails too (it is no scope skipped); a failed
// check skips it.
func TestCloudService_AllScopes(t *testing.T) {
	var calls int
	fake := &fakeCloud{
		signInErr: map[string]error{"b": &cloudError{Class: cloudClassSignIn, Message: "sign in"}},
		list:      listFake,
		scopeList: func(_ context.Context, identity string) ([]CloudScope, error) {
			if identity == "d" {
				return nil, &cloudError{Class: cloudClassAPIDisabled, Message: "the API is not enabled in the identity's project"}
			}
			if identity == "c" {
				calls++
				if calls == 1 {
					return nil, &cloudError{Class: cloudClassFailed, Message: "no list"}
				}
			}
			return []CloudScope{{ID: "r1"}, {ID: "r2"}, {ID: "r3"}}, nil
		},
	}
	s, _ := newTestCloudService(t, fake)
	id, err := s.startDiscovery(CloudDiscoveryRequest{Provider: "fake", Identities: []CloudDiscoveryIdentity{
		{Identity: "a", AllScopes: true, Scopes: []string{"r2", "typed"}},
		{Identity: "b", AllScopes: true},
		{Identity: "c", AllScopes: true},
		{Identity: "d", AllScopes: true},
	}})
	if err != nil {
		t.Fatal(err)
	}
	snapshot := waitJob(t, s, id)
	done := cloudUnitDone
	if got := unitScopes(t, snapshot, "a", cloudStageClusters); !reflect.DeepEqual(got, map[string]string{"r1": done, "r2": done, "r3": done, "typed": done}) {
		t.Fatalf("a's lists = %v", got)
	}
	if got := unitScopes(t, snapshot, "a", cloudStageScopes); !reflect.DeepEqual(got, map[string]string{"": done}) {
		t.Fatalf("a's list of scopes = %v", got)
	}
	if got := unitScopes(t, snapshot, "b", cloudStageScopes); !reflect.DeepEqual(got, map[string]string{"": cloudUnitSkipped}) {
		t.Fatalf("b's list of scopes = %v, want skipped after the failed check", got)
	}
	if got := unitScopes(t, snapshot, "c", cloudStageClusters); len(got) != 0 {
		t.Fatalf("c's lists after a failed list of scopes = %v", got)
	}
	if got := unitScopes(t, snapshot, "d", cloudStageScopes); !reflect.DeepEqual(got, map[string]string{"": cloudUnitFailed}) {
		t.Fatalf("d's list of scopes refused with the API off = %v, want failed, so its reason shows and it can run again", got)
	}

	var failed string
	for _, u := range snapshot.Units {
		if u.Identity == "c" && u.Stage == cloudStageScopes {
			failed = u.ID
		}
	}
	if err := s.retry(id, []string{failed}); err != nil {
		t.Fatal(err)
	}
	snapshot = waitJob(t, s, id)
	if got := unitScopes(t, snapshot, "c", cloudStageClusters); !reflect.DeepEqual(got, map[string]string{"r1": done, "r2": done, "r3": done}) {
		t.Fatalf("c's lists after the retry = %v", got)
	}
}

// activeTestJob is the service's active job.
func activeTestJob(s *cloudService) *cloudJob {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.job
}

// TestCloudService_AllScopesCancel: an identity cancelled while its scopes
// are listed ends that list cancelled, with no cluster list added, and the
// job ends; run again, it adds the lists once. Cancelled just as the scopes
// came, the lists it added end cancelled and run on a retry.
func TestCloudService_AllScopesCancel(t *testing.T) {
	var s *cloudService
	listing := make(chan struct{})
	var calls int
	two := []CloudScope{{ID: "r1"}, {ID: "r3"}}
	fake := &fakeCloud{list: listFake, scopeList: func(ctx context.Context, identity string) ([]CloudScope, error) {
		calls++
		switch calls {
		case 1:
			close(listing)
			<-ctx.Done()
			return nil, ctx.Err()
		case 3:
			activeTestJob(s).cancelIdentity("fake", identity)
		}
		return two, nil
	}}
	s, _ = newTestCloudService(t, fake)
	start := func() string {
		id, err := s.startDiscovery(CloudDiscoveryRequest{Provider: "fake", Identities: []CloudDiscoveryIdentity{{Identity: "a", AllScopes: true}}})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	retryAll := func(id string, snapshot CloudJobSnapshot) CloudJobSnapshot {
		t.Helper()
		var ids []string
		for _, u := range snapshot.Units {
			if u.State == cloudUnitCancelled {
				ids = append(ids, u.ID)
			}
		}
		if err := s.retry(id, ids); err != nil {
			t.Fatal(err)
		}
		return waitJob(t, s, id)
	}
	done, cancelled := cloudUnitDone, cloudUnitCancelled

	id := start()
	<-listing
	activeTestJob(s).cancelIdentity("fake", "a")
	snapshot := waitJob(t, s, id)
	if got := unitScopes(t, snapshot, "a", cloudStageScopes); !reflect.DeepEqual(got, map[string]string{"": cancelled}) {
		t.Fatalf("the list of scopes cancelled while it ran = %v", got)
	}
	if got := unitScopes(t, snapshot, "a", cloudStageClusters); len(got) != 0 {
		t.Fatalf("lists added by a cancelled list of scopes: %v", got)
	}
	snapshot = retryAll(id, snapshot)
	if got := unitScopes(t, snapshot, "a", cloudStageClusters); !reflect.DeepEqual(got, map[string]string{"r1": done, "r3": done}) {
		t.Fatalf("lists after the retry = %v", got)
	}

	id = start()
	snapshot = waitJob(t, s, id)
	if got := unitScopes(t, snapshot, "a", cloudStageScopes); !reflect.DeepEqual(got, map[string]string{"": done}) {
		t.Fatalf("the list of scopes that came before the cancel = %v", got)
	}
	if got := unitScopes(t, snapshot, "a", cloudStageClusters); !reflect.DeepEqual(got, map[string]string{"r1": cancelled, "r3": cancelled}) {
		t.Fatalf("lists added as the identity was cancelled = %v", got)
	}
	snapshot = retryAll(id, snapshot)
	if got := unitScopes(t, snapshot, "a", cloudStageClusters); !reflect.DeepEqual(got, map[string]string{"r1": done, "r3": done}) {
		t.Fatalf("lists after the retry = %v", got)
	}
}

func TestCloudDiscoveryRequest_Valid(t *testing.T) {
	for _, tc := range []struct {
		name  string
		items []CloudDiscoveryIdentity
		want  bool
	}{
		{"scopes", []CloudDiscoveryIdentity{{Identity: "a", Scopes: []string{"r1"}}}, true},
		{"all scopes", []CloudDiscoveryIdentity{{Identity: "a", AllScopes: true}}, true},
		{"no identity", nil, false},
		{"no scope", []CloudDiscoveryIdentity{{Identity: "a"}}, false},
		{"no name", []CloudDiscoveryIdentity{{AllScopes: true}}, false},
		{"twice", []CloudDiscoveryIdentity{{Identity: "a", AllScopes: true}, {Identity: "a", Scopes: []string{"r1"}}}, false},
	} {
		if got := (CloudDiscoveryRequest{Provider: "fake", Identities: tc.items}).valid(); got != tc.want {
			t.Errorf("%s: valid = %v, want %v", tc.name, got, tc.want)
		}
	}
}
