// cloud_aws_test.go — the AWS provider over a scripted aws (synthetic
// profiles, regions and clusters, shaped as the AWS CLI 2.31 prints them):
//   - tools: version 2 ready, version 1 found but not ready, missing;
//   - profiles: each `configure get` asked only when the ones before leave it
//     open; SSO by session, by start URL and through source_profile signs in
//     in the browser, in its session's group; the rest signs in outside; the
//     default from the shell; a profile that cannot be read left out with a
//     note, a cancel ending the list;
//   - notes on keys exported without a profile, aws-vault's among them;
//   - --profile, --region (the fallback for a profile without one) and JSON
//     output on every call that reaches AWS; the sign-in check keeps the
//     profile's partition and account;
//   - the first calls of one SSO session (sign-in check, region list) take
//     turns, other profiles do not wait;
//   - regions: listed in the profile's region, or the profile's partition's
//     when EC2 refuses the list (not when the profile itself fails); the
//     region the shell or the app's environment would use is the default;
//   - clusters: described, ready or not, private; a description that failed
//     keeps its cluster, not ready, under the id its ARN will have, and the
//     list incomplete; one gone meanwhile is left out; a sign-in fails it;
//     its CA as listed;
//   - whether a cluster is still there: not found only on EKS's word, asked
//     in its region; another account or region asks nothing;
//   - update-kubeconfig: arguments, KUBECONFIG, names refused before any call;
//   - sign-in: the profile's own SSO, or its source's; a profile without SSO
//     is refused before any call;
//   - the pin: --profile=P, and the configuration files when not the default;
//   - an update-kubeconfig entry pinned and checked as the wizard writes it;
//   - error classes on the CLI's messages, an aws login session that is over
//     among them (signed in again in a terminal, by its profile).
package backend

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"k8s.io/client-go/util/homedir"
)

// unset is how `aws configure get` answers a key the profile does not set.
var unset = cloudResult{ExitCode: 1}

// awsArgs are args as an aws call for profile in region gets them.
func awsArgs(profile, region string, args ...string) []string {
	return append(args, "--profile="+profile, "--region="+region, "--output=json")
}

// onProfile scripts `aws configure get` of profile: settings answer, any other key is unset.
func onProfile(s *cliScript, profile string, settings map[string]string) {
	for _, key := range []string{"region", "sso_session", "sso_start_url", "source_profile"} {
		answer := unset
		if value, set := settings[key]; set {
			answer = ok(value + "\n")
		}
		s.on([]string{"configure", "get", key, "--profile=" + profile}, answer)
	}
}

// configGets counts the `configure get` runs of each profile.
func configGets(calls []cloudCall) map[string]int {
	counts := map[string]int{}
	for _, c := range calls {
		if len(c.Args) == 4 && c.Args[0] == "configure" && c.Args[1] == "get" {
			counts[strings.TrimPrefix(c.Args[3], "--profile=")]++
		}
	}
	return counts
}

func noEnv(string) string { return "" }

func TestAWS_Info(t *testing.T) {
	for name, tc := range map[string]struct {
		result       cloudResult
		err          error
		found, ready bool
		version      string
		warning      bool
	}{
		"version 2": {result: ok("aws-cli/2.31.1 Python/3.13.7 Darwin/24.6.0 exe/arm64\n"), found: true, ready: true, version: "2.31.1"},
		"version 1": {result: cloudResult{Stderr: "aws-cli/1.18.69 Python/2.7.18 Linux/5.4 botocore/1.16.19\n"}, found: true, version: "1.18.69", warning: true},
		"missing":   {err: errCloudNotInstalled},
	} {
		t.Run(name, func(t *testing.T) {
			call := func(_ context.Context, c cloudCall) (cloudResult, error) {
				if c.Tool != awsTool || strings.Join(c.Args, " ") != "--version" {
					t.Errorf("call = %+v", c)
				}
				return tc.result, tc.err
			}
			info := newAWSCloud().info(context.Background(), call)
			tool := info.Tools[0]
			if tool.Found != tc.found || info.Ready != tc.ready || tool.Version != tc.version || (tool.Warning != "") != tc.warning || tool.Hint == "" {
				t.Fatalf("info = %+v", info)
			}
		})
	}
}

// awsTestProfiles scripts a CLI with profiles of every kind.
func awsTestProfiles(t *testing.T) *cliScript {
	s := newCLIScript(t)
	s.on([]string{"configure", "list-profiles"}, ok("corp-admin\ncorp-dev\nlegacy\ndeploy\nua\nchain\ndefault\n"))
	onProfile(s, "corp-admin", map[string]string{"region": "eu-central-1", "sso_session": "corp"})
	onProfile(s, "corp-dev", map[string]string{"sso_session": "corp"})
	onProfile(s, "legacy", map[string]string{"sso_start_url": "https://legacy.awsapps.com/start"})
	onProfile(s, "deploy", map[string]string{"source_profile": "corp-admin"})
	onProfile(s, "ua", map[string]string{"region": "not a region"})
	onProfile(s, "chain", map[string]string{"source_profile": "ua"})
	onProfile(s, "default", map[string]string{"region": "us-east-1"})
	return s
}

func TestAWS_Identities(t *testing.T) {
	s := awsTestProfiles(t)
	a := newAWSCloud()
	a.getenv = noEnv
	listed, err := a.identities(context.Background(), s.call, map[string]string{"AWS_PROFILE": "corp-dev"})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, id := range listed.Identities {
		mark := ""
		if id.Default {
			mark = "*"
		}
		got = append(got, id.Kind+":"+id.ID+mark+"["+id.SignInGroup+"]")
	}
	want := []string{
		"user:corp-admin[SSO session corp]", "user:corp-dev*[SSO session corp]", "user:deploy[SSO session corp]",
		"user:legacy[SSO https://legacy.awsapps.com/start]",
		"service:chain[]", "service:default[]", "service:ua[]",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("identities = %q,\nwant %q", got, want)
	}
	if listed.Notes != nil {
		t.Errorf("notes = %q with no keys exported", listed.Notes)
	}
	wantCalls := map[string]int{"corp-admin": 2, "corp-dev": 2, "legacy": 3, "deploy": 4, "ua": 4, "chain": 4, "default": 4}
	if counts := configGets(s.calls); !reflect.DeepEqual(counts, wantCalls) {
		t.Errorf("configure get runs = %v, want %v: a key is asked only when the ones before leave it open", counts, wantCalls)
	}
	if a.known["ua"].region != "" {
		t.Errorf("a region that is not one is dropped: %q", a.known["ua"].region)
	}
	for _, shell := range []map[string]string{nil, {"AWS_PROFILE": "gone"}} {
		again, _ := a.identities(context.Background(), s.call, shell)
		for _, id := range again.Identities {
			if id.Default != (id.ID == "default") {
				t.Errorf("shell %v: %s default = %v; the profile named default is the fallback", shell, id.ID, id.Default)
			}
		}
	}
}

func TestAWS_IdentitiesFailure(t *testing.T) {
	s := newCLIScript(t)
	s.on([]string{"configure", "list-profiles"}, fail("\nUnable to parse config file: /home/u/.aws/config\n"))
	if _, err := newAWSCloud().identities(context.Background(), s.call, nil); err == nil {
		t.Fatal("a configuration the CLI cannot read lists nothing")
	}
	cancelled := func(context.Context, cloudCall) (cloudResult, error) { return cloudResult{}, errCloudCancelled }
	s2 := newCLIScript(t)
	s2.on([]string{"configure", "list-profiles"}, ok("a\n"))
	call := func(ctx context.Context, c cloudCall) (cloudResult, error) {
		if c.Args[0] == "configure" && c.Args[1] == "get" {
			return cancelled(ctx, c)
		}
		return s2.call(ctx, c)
	}
	if _, err := newAWSCloud().identities(context.Background(), call, nil); !errors.Is(err, errCloudCancelled) {
		t.Fatalf("err = %v: a cancelled read of a profile ends the list", err)
	}
}

func TestAWS_IdentitiesLeaveOutAProfileTheyCannotRead(t *testing.T) {
	s := newCLIScript(t)
	s.on([]string{"configure", "list-profiles"}, ok("good\nR&D\n"))
	onProfile(s, "good", map[string]string{"sso_session": "corp"})
	// The runner refuses an argument cmd.exe would act on before running anything.
	call := func(ctx context.Context, c cloudCall) (cloudResult, error) {
		if err := checkCloudArgs(c.Args); err != nil {
			return cloudResult{}, err
		}
		return s.call(ctx, c)
	}
	a := newAWSCloud()
	a.getenv = noEnv
	listed, err := a.identities(context.Background(), call, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(listed.Identities) != 1 || listed.Identities[0].ID != "good" {
		t.Fatalf("identities = %+v", listed.Identities)
	}
	if len(listed.Notes) != 1 || !strings.Contains(listed.Notes[0], "Profile R&D is left out") {
		t.Fatalf("notes = %q", listed.Notes)
	}
}

func TestAWS_EnvironmentNotes(t *testing.T) {
	env := func(values map[string]string) func(string) string {
		return func(name string) string { return values[name] }
	}
	for name, tc := range map[string]struct {
		shell  map[string]string
		getenv func(string) string
		want   []string
	}{
		"nothing":           {getenv: noEnv},
		"keys in the shell": {shell: map[string]string{"AWS_ACCESS_KEY_ID": cloudShellPresent}, getenv: noEnv, want: []string{"aws configure --profile"}},
		"a session token":   {shell: map[string]string{"AWS_SESSION_TOKEN": cloudShellPresent}, getenv: noEnv, want: []string{"aws configure --profile"}},
		"keys in the app":   {getenv: env(map[string]string{"AWS_ACCESS_KEY_ID": "AKIAIOSFODNN7EXAMPLE"}), want: []string{"aws configure --profile"}},
		"aws-vault": {
			shell:  map[string]string{"AWS_ACCESS_KEY_ID": cloudShellPresent, "AWS_VAULT": "work"},
			getenv: noEnv, want: []string{"aws-vault (profile work)", "credential_process = aws-vault export --format=json work"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			notes := awsEnvironmentNotes(tc.shell, tc.getenv)
			if len(tc.want) == 0 {
				if notes != nil {
					t.Fatalf("notes = %q", notes)
				}
				return
			}
			if len(notes) != 1 {
				t.Fatalf("notes = %q", notes)
			}
			for _, want := range tc.want {
				if !strings.Contains(notes[0], want) {
					t.Errorf("note %q lacks %q", notes[0], want)
				}
			}
			if strings.Contains(notes[0], "AKIA") {
				t.Errorf("note %q quotes a key", notes[0])
			}
		})
	}
}

func TestAWS_CheckSignIn(t *testing.T) {
	for name, tc := range map[string]struct {
		profile, region string
		result          cloudResult
		class           string
		account         awsAccount // kept for the profile
	}{
		"signed in": {
			profile: "corp-admin", region: "eu-central-1",
			account: awsAccount{partition: "aws", id: "111111111111", principal: "arn:aws:iam::111111111111:role/Admin", principalKind: "role"},
			result:  ok(`{"UserId": "AROAEXAMPLE:ann", "Account": "111111111111", "Arn": "arn:aws:sts::111111111111:assumed-role/Admin/ann"}`),
		},
		"no region: us-east-1": {profile: "corp-dev", region: "us-east-1", result: ok(`{}`)},
		"SSO over":             {profile: "corp-dev", region: "us-east-1", result: fail("\nError when retrieving token from sso: Token has expired and refresh failed\n"), class: cloudClassSignIn},
		"keys not valid": {
			profile: "default", region: "us-east-1", class: cloudClassFailed,
			result: fail("\nAn error occurred (InvalidClientTokenId) when calling the GetCallerIdentity operation: The security token included in the request is invalid.\n"),
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := awsTestProfiles(t)
			s.on(awsArgs(tc.profile, tc.region, "sts", "get-caller-identity"), tc.result)
			a := newAWSCloud()
			a.getenv = noEnv
			if _, err := a.identities(context.Background(), s.call, nil); err != nil {
				t.Fatal(err)
			}
			class, _ := classifyError(a.checkSignIn(context.Background(), s.call, tc.profile))
			if class != tc.class {
				t.Fatalf("class = %q, want %q", class, tc.class)
			}
			if a.accounts[tc.profile] != tc.account {
				t.Errorf("account = %+v, want %+v", a.accounts[tc.profile], tc.account)
			}
		})
	}
}

func TestAWS_CheckSignInReadsAProfileNotListed(t *testing.T) {
	s := newCLIScript(t)
	onProfile(s, "late", map[string]string{"region": "eu-west-1"})
	s.on(awsArgs("late", "eu-west-1", "sts", "get-caller-identity"), ok(`{}`))
	if err := newAWSCloud().checkSignIn(context.Background(), s.call, "late"); err != nil {
		t.Fatal(err)
	}
}

func TestAWS_FirstCallsOfOneSessionTakeTurns(t *testing.T) {
	a := newAWSCloud()
	a.known = map[string]awsKnownProfile{
		"a": {awsProfile: awsProfile{name: "a", ssoSession: "corp"}, signInGroup: "SSO session corp"},
		"b": {awsProfile: awsProfile{name: "b", ssoSession: "corp"}, signInGroup: "SSO session corp"},
		"c": {awsProfile: awsProfile{name: "c"}},
	}
	other := make(chan struct{})
	var mu sync.Mutex
	running, most := 0, 0
	answer := func(c cloudCall) cloudResult {
		if c.Args[0] == "ec2" {
			return ok(`["us-east-1"]`)
		}
		return ok(`{}`)
	}
	call := func(ctx context.Context, c cloudCall) (cloudResult, error) {
		if strings.Contains(strings.Join(c.Args, " "), "--profile=c") {
			close(other)
			return answer(c), nil
		}
		mu.Lock()
		running++
		most = max(most, running)
		mu.Unlock()
		defer func() {
			mu.Lock()
			running--
			mu.Unlock()
		}()
		select {
		case <-other: // c ran while the session's turn was taken
		case <-ctx.Done():
			return cloudResult{}, errCloudCancelled
		}
		time.Sleep(10 * time.Millisecond)
		return answer(c), nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	errs := make([]error, 3)
	// a checks its sign-in and b lists its regions: both are first calls of the session.
	for i, run := range []func() error{
		func() error { return a.checkSignIn(ctx, call, "a") },
		func() error { _, err := a.scopes(ctx, call, "b", nil); return err },
		func() error { return a.checkSignIn(ctx, call, "c") },
	} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = run()
		}()
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			t.Fatalf("err = %v: a profile outside the session waited for it", err)
		}
	}
	if most != 1 {
		t.Fatalf("%d first calls of one session ran at once", most)
	}
}

func TestAWS_Scopes(t *testing.T) {
	regions := `["eu-central-1", "us-east-1", "ap-southeast-6", "xx-new-9", "not a region"]`
	denied := fail("\nAn error occurred (UnauthorizedOperation) when calling the DescribeRegions operation: You are not authorized to perform this operation.\n")
	for name, tc := range map[string]struct {
		profile string
		shell   map[string]string
		env     map[string]string // the app's own
		region  string            // the call's: the profile's, else us-east-1
		result  cloudResult
		want    []string // ids, the default starred
		class   string
	}{
		"the profile's region": {
			profile: "eu", region: "eu-central-1", result: ok(regions),
			want: []string{"ap-southeast-6", "eu-central-1*", "us-east-1", "xx-new-9"},
		},
		"AWS_REGION marks the default, the call keeps the profile's": {
			profile: "eu", shell: map[string]string{"AWS_REGION": "us-east-1", "AWS_DEFAULT_REGION": "eu-central-1"},
			region: "eu-central-1", result: ok(regions), want: []string{"ap-southeast-6", "eu-central-1", "us-east-1*", "xx-new-9"},
		},
		"AWS_DEFAULT_REGION next": {
			profile: "none", shell: map[string]string{"AWS_DEFAULT_REGION": "eu-west-3"},
			region: "us-east-1", result: ok(`["eu-west-3", "us-east-1"]`), want: []string{"eu-west-3*", "us-east-1"},
		},
		"a default the account has not enabled is neither added nor chosen": {
			profile: "none", shell: map[string]string{"AWS_DEFAULT_REGION": "eu-south-1"},
			region: "us-east-1", result: ok(`["us-east-1"]`), want: []string{"us-east-1"},
		},
		"the app's AWS_REGION without a shell": {
			profile: "none", env: map[string]string{"AWS_REGION": "eu-west-2"},
			region: "us-east-1", result: ok(`["eu-west-2", "us-east-1"]`), want: []string{"eu-west-2*", "us-east-1"},
		},
		"may not list: the profile's partition": {
			profile: "china", shell: map[string]string{"AWS_REGION": "us-east-1"}, region: "cn-north-1", result: denied,
			want: []string{"cn-north-1", "cn-northwest-1", "us-east-1*"},
		},
		"may not list, a partition without a table: the default only": {
			profile: "sovereign", region: "eusc-de-east-1", result: denied, want: []string{"eusc-de-east-1*"},
		},
		"a role that cannot be assumed is no built-in list": {
			profile: "eu", region: "eu-central-1", class: cloudClassAccessDenied,
			result: fail("\nAn error occurred (AccessDenied) when calling the AssumeRole operation: User: arn:aws:iam::111111111111:user/x is not authorized to perform: sts:AssumeRole\n"),
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newCLIScript(t)
			s.on(awsArgs(tc.profile, tc.region, "ec2", "describe-regions", "--query=Regions[].RegionName"), tc.result)
			a := newAWSCloud()
			a.getenv = func(name string) string { return tc.env[name] }
			for name, region := range map[string]string{"eu": "eu-central-1", "none": "", "china": "cn-north-1", "sovereign": "eusc-de-east-1"} {
				a.known[name] = awsKnownProfile{awsProfile: awsProfile{name: name, region: region}}
			}
			scopes, err := a.scopes(context.Background(), s.call, tc.profile, tc.shell)
			if class, _ := classifyError(err); class != tc.class {
				t.Fatalf("class = %q, want %q (%v)", class, tc.class, err)
			}
			var got []string
			for _, sc := range scopes {
				id := sc.ID
				if sc.Default {
					id += "*"
				}
				got = append(got, id)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("scopes = %q, want %q", got, tc.want)
			}
			if s.calls[0].Kind != cloudCallScopes {
				t.Error("the region list runs with the scopes' time")
			}
		})
	}
}

// A profile whose region the account has not enabled (an opt-in region): its
// sign-in check and region list go to the partition's main region, the check
// passes with a notice, and the region is not offered as the default.
func TestAWS_ProfileRegionNotEnabled(t *testing.T) {
	refused := fail("\nAn error occurred (InvalidClientTokenId) when calling the GetCallerIdentity operation: The security token included in the request is invalid\n")
	authFailure := fail("\nAn error occurred (AuthFailure) when calling the DescribeRegions operation: AWS was not able to validate the provided access credentials\n")
	newMilan := func() *awsCloud {
		a := newAWSCloud()
		a.getenv = noEnv
		a.known["milan"] = awsKnownProfile{awsProfile: awsProfile{name: "milan", region: "eu-south-1"}}
		return a
	}

	s := newCLIScript(t)
	s.on(awsArgs("milan", "eu-south-1", "sts", "get-caller-identity"), refused)
	s.on(awsArgs("milan", "us-east-1", "sts", "get-caller-identity"), ok(`{"Arn": "arn:aws:sts::808584092928:assumed-role/AWSReservedSSO_AdministratorAccess_x/ann"}`))
	s.on(awsArgs("milan", "eu-south-1", "ec2", "describe-regions", "--query=Regions[].RegionName"), authFailure)
	s.on(awsArgs("milan", "us-east-1", "ec2", "describe-regions", "--query=Regions[].RegionName"), ok(`["eu-central-1", "us-east-1"]`))
	a := newMilan()
	var notice *cloudNotice
	if err := a.checkSignIn(context.Background(), s.call, "milan"); !errors.As(err, &notice) ||
		!strings.Contains(notice.Message, "eu-south-1 is not enabled") || !strings.Contains(notice.Message, "us-east-1") {
		t.Fatalf("err = %v: the check passes, with a notice naming both regions", err)
	}
	if a.accounts["milan"].id != "808584092928" {
		t.Errorf("account = %+v: kept from the main region's answer", a.accounts["milan"])
	}
	scopes, err := a.scopes(context.Background(), s.call, "milan", nil)
	if err != nil || len(scopes) != 2 || scopes[0].Default || scopes[1].Default {
		t.Fatalf("scopes = %+v, err = %v: listed from the main region, the profile's own region neither added nor chosen", scopes, err)
	}

	bad := newCLIScript(t)
	bad.on(awsArgs("milan", "eu-south-1", "sts", "get-caller-identity"), refused)
	bad.on(awsArgs("milan", "us-east-1", "sts", "get-caller-identity"), refused)
	if _, message := classifyError(newMilan().checkSignIn(context.Background(), bad.call, "milan")); !strings.Contains(message, "eu-south-1 or us-east-1: the keys are not valid") {
		t.Fatalf("message = %q: refused in the main region too, it is the keys", message)
	}

	main := newCLIScript(t)
	main.on(awsArgs("east", "us-east-1", "sts", "get-caller-identity"), refused)
	east := newAWSCloud()
	east.known["east"] = awsKnownProfile{awsProfile: awsProfile{name: "east", region: "us-east-1"}}
	if _, message := classifyError(east.checkSignIn(context.Background(), main.call, "east")); message != "the profile's keys are not valid" || len(main.calls) != 1 {
		t.Fatalf("message = %q after %d calls: the main region itself is not asked twice", message, len(main.calls))
	}
}

func TestAWS_ScopesNames(t *testing.T) {
	scopes := awsRegionScopes([]string{"eu-central-1", "xx-new-9"}, "")
	if scopes[0].Detail != "Europe (Frankfurt)" || scopes[1].Detail != "" || scopes[0].Default || scopes[1].Default {
		t.Fatalf("scopes = %+v: a known region named, a new one without a name, none default", scopes)
	}
}

func TestAWS_ScopesSignIn(t *testing.T) {
	s := awsTestProfiles(t)
	s.on(awsArgs("corp-dev", "us-east-1", "ec2", "describe-regions", "--query=Regions[].RegionName"),
		fail("\nThe SSO session associated with this profile has expired or is otherwise invalid. To refresh this SSO session run aws sso login with the corresponding profile.\n"))
	a := newAWSCloud()
	a.getenv = noEnv
	_, _ = a.identities(context.Background(), s.call, nil)
	_, err := a.scopes(context.Background(), s.call, "corp-dev", nil)
	if class, _ := classifyError(err); class != cloudClassSignIn {
		t.Fatalf("class = %q: an SSO sign-in that is over is not the built-in list", class)
	}
}

// eksDescribed is describe-cluster's answer as eksClusterQuery projects it.
const eksDescribed = `{"arn": "arn:aws:eks:eu-central-1:111111111111:cluster/%[1]s",
  "endpoint": "https://%[1]s.gr7.eu-central-1.eks.amazonaws.com", "status": "%[2]s", "version": "1.33", "public": %[3]s}`

func describedCluster(name, status, public string) cloudResult {
	return ok(fmt.Sprintf(eksDescribed, name, status, public))
}

func TestAWS_Clusters(t *testing.T) {
	describe := func(name string) []string {
		return awsArgs("corp-admin", "eu-central-1", "eks", "describe-cluster", "--name="+name, eksClusterQuery)
	}
	s := newCLIScript(t)
	s.on(awsArgs("corp-admin", "eu-central-1", "eks", "list-clusters"), ok(`{"clusters": ["main", "inner", "fresh", "denied", "gone"]}`))
	s.on(describe("main"), describedCluster("main", "ACTIVE", "true"))
	s.on(describe("inner"), describedCluster("inner", "UPDATING", "false"))
	s.on(describe("fresh"), describedCluster("fresh", "CREATING", "true"))
	s.on(describe("denied"), fail("\nAn error occurred (AccessDeniedException) when calling the DescribeCluster operation: User: arn:aws:sts::111111111111:assumed-role/dev is not authorized to perform: eks:DescribeCluster\n"))
	s.on(describe("gone"), fail("\nAn error occurred (ResourceNotFoundException) when calling the DescribeCluster operation: No cluster found for name: gone.\n"))
	clusters, err := newAWSCloud().clusters(context.Background(), s.call, "corp-admin", "eu-central-1")
	if class, message := classifyError(err); class != cloudClassIncomplete || !strings.Contains(message, "1 of 4") || !strings.Contains(message, "eks:DescribeCluster") {
		t.Fatalf("err = %s %q: one description failed, the list is incomplete; one gone is left out", class, message)
	}
	if len(clusters) != 4 {
		t.Fatalf("%d clusters: one deleted between the list and its description is left out", len(clusters))
	}
	byName := map[string]CloudCluster{}
	for _, c := range clusters {
		byName[c.Name] = c
	}
	main := byName["main"]
	if main.ID != "arn:aws:eks:eu-central-1:111111111111:cluster/main" || main.Server != "https://main.gr7.eu-central-1.eks.amazonaws.com" ||
		main.Account != "corp-admin" || main.Scope != "eu-central-1" || main.Region != "eu-central-1" || main.Version != "1.33" ||
		main.NotReady || main.PrivateOnly || main.Provider != awsProvider {
		t.Errorf("main = %+v", main)
	}
	if inner := byName["inner"]; inner.NotReady || !inner.PrivateOnly {
		t.Errorf("inner = %+v: updating is ready, no public endpoint is private", inner)
	}
	if fresh := byName["fresh"]; !fresh.NotReady {
		t.Errorf("fresh = %+v: a cluster being made is not ready", fresh)
	}
	if denied := byName["denied"]; !denied.NotReady || denied.ID != "eks:eu-central-1:denied" || denied.Server != "" {
		t.Errorf("denied = %+v: kept, not ready, with an id of its own while the account is not known", denied)
	}
}

func TestAWS_ClusterDescribedLaterKeepsItsID(t *testing.T) {
	describe := awsArgs("corp-admin", "eu-central-1", "eks", "describe-cluster", "--name=main", eksClusterQuery)
	s := newCLIScript(t)
	s.on(awsArgs("corp-admin", "eu-central-1", "eks", "list-clusters"), ok(`{"clusters": ["main"]}`))
	s.on(describe, fail("\nAn error occurred (ThrottlingException) when calling the DescribeCluster operation: Rate exceeded\n"), describedCluster("main", "ACTIVE", "true"))
	a := newAWSCloud()
	a.accounts["corp-admin"] = awsAccount{partition: "aws", id: "111111111111"}
	first, err := a.clusters(context.Background(), s.call, "corp-admin", "eu-central-1")
	if class, _ := classifyError(err); class != cloudClassIncomplete || !first[0].NotReady {
		t.Fatalf("first = %+v, err = %v", first, err)
	}
	again, err := a.clusters(context.Background(), s.call, "corp-admin", "eu-central-1")
	if err != nil || again[0].NotReady {
		t.Fatalf("again = %+v, err = %v", again, err)
	}
	if first[0].ID != again[0].ID || again[0].ID != "arn:aws:eks:eu-central-1:111111111111:cluster/main" {
		t.Fatalf("ids %q then %q: a list run again replaces the row, never adds one", first[0].ID, again[0].ID)
	}
}

func TestDescribeErrors(t *testing.T) {
	failed := cloudFailure("boom")
	signIn := &cloudError{Class: cloudClassSignIn, Message: "sign in"}
	for name, tc := range map[string]struct {
		errs  []error
		class string
	}{
		"all described":         {errs: []error{nil, nil}},
		"one failed":            {errs: []error{failed, nil}, class: cloudClassIncomplete},
		"a cancel wins":         {errs: []error{failed, errCloudCancelled}, class: cloudClassCancelled},
		"a sign-in wins":        {errs: []error{failed, signIn, nil}, class: cloudClassSignIn},
		"nothing listed at all": {},
	} {
		if class, _ := classifyError(describeErrors(tc.errs)); class != tc.class {
			t.Errorf("%s: class = %q, want %q", name, class, tc.class)
		}
	}
}

func TestAWS_ClustersSignInFailsTheList(t *testing.T) {
	s := newCLIScript(t)
	s.on(awsArgs("p", "eu-west-1", "eks", "list-clusters"), ok(`{"clusters": ["a"]}`))
	s.on(awsArgs("p", "eu-west-1", "eks", "describe-cluster", "--name=a", eksClusterQuery), fail("\nError loading SSO Token: Token for corp does not exist\n"))
	if class := clustersClass(s.call, "p", "eu-west-1"); class != cloudClassSignIn {
		t.Fatalf("class = %q", class)
	}
}

// clustersClass is the class of the error of a region's list.
func clustersClass(call cloudCaller, profile, region string) string {
	_, err := newAWSCloud().clusters(context.Background(), call, profile, region)
	class, _ := classifyError(err)
	return class
}

func TestAWS_ClustersRefused(t *testing.T) {
	s := newCLIScript(t)
	s.on(awsArgs("p", "eu-west-1", "eks", "list-clusters"), ok(`{"clusters": ["-flag"]}`))
	clusters, err := newAWSCloud().clusters(context.Background(), s.call, "p", "eu-west-1")
	if class, _ := classifyError(err); class != cloudClassIncomplete || len(clusters) != 1 || !clusters[0].NotReady {
		t.Fatalf("clusters = %+v, err = %v: a name EKS would not give is listed, not ready, never described", clusters, err)
	}
	if _, err := newAWSCloud().clusters(context.Background(), s.call, "p", "--region=x"); err == nil || len(s.calls) != 1 {
		t.Fatal("a region that is not one is refused before any call")
	}
	disabled := newCLIScript(t)
	disabled.on(awsArgs("p", "me-south-1", "eks", "list-clusters"),
		fail("\nAn error occurred (UnrecognizedClientException) when calling the ListClusters operation: The security token included in the request is invalid\n"))
	if class := clustersClass(disabled.call, "p", "me-south-1"); class != cloudClassAPIDisabled {
		t.Fatalf("class = %q: an invalid token in a chosen region is a region not enabled", class)
	}
}

// TestAWS_Exists: a cluster is not found only when EKS says so, asked in its
// region with its profile; a profile on another account, another region or
// an unknown account asks nothing and decides nothing.
func TestAWS_Exists(t *testing.T) {
	describe := func(name string) []string {
		return awsArgs("corp-admin", "eu-central-1", "eks", "describe-cluster", "--name="+name, "--query=cluster.arn")
	}
	arn := func(account, region, name string) string {
		return fmt.Sprintf("arn:aws:eks:%s:%s:cluster/%s", region, account, name)
	}
	s := newCLIScript(t)
	s.on(describe("main"), ok(`"arn:aws:eks:eu-central-1:111111111111:cluster/main"`))
	s.on(describe("gone"), fail("\nAn error occurred (ResourceNotFoundException) when calling the DescribeCluster operation: No cluster found for name: gone.\n"))
	s.on(describe("denied"), fail("\nAn error occurred (AccessDeniedException) when calling the DescribeCluster operation: not authorized\n"))
	// The profile gone from the CLI's configuration says nothing of the cluster.
	s.on(describe("unconfigured"), fail("\nThe config profile (corp-admin) could not be found\n"))
	a := newAWSCloud()
	a.accounts["corp-admin"] = awsAccount{partition: "aws", id: "111111111111"}
	ctx := context.Background()
	for _, tc := range []struct {
		name, identity, scope, id string
		found                     bool
		fails                     bool
	}{
		{"there", "corp-admin", "eu-central-1", arn("111111111111", "eu-central-1", "main"), true, false},
		{"gone", "corp-admin", "eu-central-1", arn("111111111111", "eu-central-1", "gone"), false, false},
		{"denied", "corp-admin", "eu-central-1", arn("111111111111", "eu-central-1", "denied"), false, true},
		{"profile gone", "corp-admin", "eu-central-1", arn("111111111111", "eu-central-1", "unconfigured"), false, true},
		{"another account", "corp-admin", "eu-central-1", arn("222222222222", "eu-central-1", "gone"), false, true},
		{"another region", "corp-admin", "us-east-1", arn("111111111111", "eu-central-1", "gone"), false, true},
		{"account unknown", "corp-dev", "eu-central-1", arn("111111111111", "eu-central-1", "gone"), false, true},
		{"not an ARN", "corp-admin", "eu-central-1", "eks:eu-central-1:gone", false, true},
	} {
		found, err := a.exists(ctx, s.call, tc.identity, tc.scope, tc.id)
		if found != tc.found || (err != nil) != tc.fails {
			t.Errorf("%s: found %v, err %v", tc.name, found, err)
		}
	}
	if len(s.calls) != 4 {
		t.Errorf("%d calls: only the four in the profile's account and region ask EKS", len(s.calls))
	}
}

func TestAWS_ClusterCA(t *testing.T) {
	pem := "-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----\n"
	listed := eksCluster{Status: "ACTIVE", Endpoint: "https://x", CA: base64.StdEncoding.EncodeToString([]byte(pem))}.cluster(CloudCluster{})
	if string(listed.CA) != pem {
		t.Fatalf("CA = %q", listed.CA)
	}
	if bad := (eksCluster{CA: "not base64!"}).cluster(CloudCluster{}); bad.CA != nil {
		t.Fatalf("a CA that does not decode = %q, want none", bad.CA)
	}
}

func TestAWS_Credentials(t *testing.T) {
	s := newCLIScript(t)
	s.on(awsArgs("corp-admin", "eu-central-1", "eks", "update-kubeconfig", "--name=main"), ok(""))
	cluster := CloudCluster{Identity: "corp-admin", Region: "eu-central-1", Name: "main"}
	if err := newAWSCloud().credentials(context.Background(), s.call, cluster, "/job/kubeconfig"); err != nil {
		t.Fatal(err)
	}
	if c := s.calls[0]; c.Kubeconfig != "/job/kubeconfig" || c.Kind != cloudCallCredentials || c.Tool != awsTool {
		t.Errorf("call = %+v", c)
	}
	for _, bad := range []CloudCluster{{Identity: "p", Region: "eu-central-1", Name: "-x"}, {Identity: "p", Region: "nowhere", Name: "main"}} {
		if err := newAWSCloud().credentials(context.Background(), s.call, bad, "/job/kubeconfig"); err == nil {
			t.Errorf("%+v was passed to aws", bad)
		}
	}
	if len(s.calls) != 1 {
		t.Errorf("%d calls: refused names reach no command", len(s.calls))
	}
}

// The app's AWS_PROFILE, as the plugin sees it; the shell's has no say.
func TestAWS_DefaultIdentity(t *testing.T) {
	a := newAWSCloud()
	for env, want := range map[string]string{"": "default", "app": "app"} {
		a.getenv = func(name string) string {
			if name == "AWS_PROFILE" {
				return env
			}
			return ""
		}
		if got, _ := a.defaultIdentity(context.Background(), nil); got != want {
			t.Errorf("env %q: got %q, want %q", env, got, want)
		}
	}
}

func TestAWS_SignIn(t *testing.T) {
	for name, tc := range map[string]struct {
		identity, runs string // runs: the profile signed in, "" for none
		result         cloudResult
		class          string
	}{
		"its own SSO":     {identity: "corp-dev", runs: "corp-dev", result: ok("Successfully logged into Start URL: https://corp.awsapps.com/start\n")},
		"its source's":    {identity: "deploy", runs: "corp-admin", result: ok("")},
		"keys":            {identity: "ua", class: cloudClassFailed},
		"a keys source":   {identity: "chain", class: cloudClassFailed},
		"sign-in refused": {identity: "legacy", runs: "legacy", result: fail("\nAn error occurred (AccessDeniedException) when calling the StartDeviceAuthorization operation: denied\n"), class: cloudClassAccessDenied},
	} {
		t.Run(name, func(t *testing.T) {
			s := awsTestProfiles(t)
			if tc.runs != "" {
				s.on([]string{"sso", "login", "--profile=" + tc.runs}, tc.result)
			}
			class, _ := classifyError(newAWSCloud().signIn(context.Background(), s.call, tc.identity))
			if class != tc.class {
				t.Fatalf("class = %q, want %q", class, tc.class)
			}
			for _, c := range s.calls {
				if c.Args[0] == "sso" && c.Kind != cloudCallSignIn {
					t.Errorf("the sign-in runs with the sign-in's time: %+v", c)
				}
			}
		})
	}
}

// SSO, its own or its source's, signs in in the browser; keys, own or a source's, do not.
func TestAWS_SignInKind(t *testing.T) {
	for identity, want := range map[string]string{
		"corp-dev": cloudSignInBrowser, "deploy": cloudSignInBrowser, "ua": cloudSignInKeys, "chain": cloudSignInKeys,
	} {
		s := awsTestProfiles(t)
		if got, err := newAWSCloud().signInKind(context.Background(), s.call, identity); err != nil || got != want {
			t.Errorf("%s: %q, %v; want %q", identity, got, err, want)
		}
		for _, c := range s.calls {
			if c.Args[0] == "sso" {
				t.Errorf("%s: the kind signed in: %+v", identity, c)
			}
		}
	}
}

// What EKS maps a caller as: an SSO session is its role, without the role's path or the session.
func TestAWSPrincipal(t *testing.T) {
	for caller, want := range map[string][2]string{
		"arn:aws:sts::210987654321:assumed-role/AWSReservedSSO_AdministratorAccess_0123456789abcdef/ann@example.com": {
			"arn:aws:iam::210987654321:role/AWSReservedSSO_AdministratorAccess_0123456789abcdef", "role",
		},
		"arn:aws-us-gov:sts::123456789012:assumed-role/deploy/session-1": {"arn:aws-us-gov:iam::123456789012:role/deploy", "role"},
		"arn:aws:iam::210987654321:user/deploy-user":                     {"arn:aws:iam::210987654321:user/deploy-user", "user"},
		"arn:aws:iam::210987654321:root":                                 {"", ""},
	} {
		if arn, kind := awsPrincipal(caller); arn != want[0] || kind != want[1] {
			t.Errorf("%s: %q %q, want %q %q", caller, arn, kind, want[0], want[1])
		}
	}
}

func TestAWS_Pin(t *testing.T) {
	home := homedir.HomeDir()
	for name, tc := range map[string]struct {
		env  []string
		want []string
	}{
		"defaults":           {env: []string{"AWS_CONFIG_FILE=" + filepath.Join(home, ".aws", "config")}},
		"defaults with ~":    {env: []string{"AWS_CONFIG_FILE=~/.aws/config", "AWS_SHARED_CREDENTIALS_FILE=~/.aws/credentials"}},
		"unset":              {},
		"files of their own": {env: []string{"AWS_CONFIG_FILE=/work/aws/config", "AWS_SHARED_CREDENTIALS_FILE=~/work/creds"}, want: []string{"AWS_CONFIG_FILE=/work/aws/config", "AWS_SHARED_CREDENTIALS_FILE=~/work/creds"}},
	} {
		t.Run(name, func(t *testing.T) {
			pin := newAWSCloud().pin(CloudCluster{Identity: "corp-admin"}, newEnvList(tc.env))
			if !reflect.DeepEqual(pin.Args, [][]string{{"--profile=corp-admin"}}) || !reflect.DeepEqual(pin.Env, tc.want) {
				t.Fatalf("pin = %+v", pin)
			}
		})
	}
}

// awsUpdateKubeconfig is what `aws eks update-kubeconfig --profile=corp-admin`
// writes for a cluster (awscli/customizations/eks/update_kubeconfig.py, 2.31).
const awsUpdateKubeconfig = `apiVersion: v1
clusters:
- cluster:
    certificate-authority-data: Y2E=
    server: https://ABC.gr7.eu-central-1.eks.amazonaws.com
  name: arn:aws:eks:eu-central-1:111111111111:cluster/main
contexts:
- context:
    cluster: arn:aws:eks:eu-central-1:111111111111:cluster/main
    user: arn:aws:eks:eu-central-1:111111111111:cluster/main
  name: arn:aws:eks:eu-central-1:111111111111:cluster/main
current-context: arn:aws:eks:eu-central-1:111111111111:cluster/main
kind: Config
preferences: {}
users:
- name: arn:aws:eks:eu-central-1:111111111111:cluster/main
  user:
    exec:
      apiVersion: client.authentication.k8s.io/v1beta1
      args:
      - --region
      - eu-central-1
      - eks
      - get-token
      - --cluster-name
      - main
      - --output
      - json
      command: aws
      env:
      - name: AWS_PROFILE
        value: corp-admin
`

func TestAWS_EntryPinnedAndChecked(t *testing.T) {
	cluster := CloudCluster{
		Key: "aws:x", Provider: awsProvider, Identity: "corp-admin", Scope: "eu-central-1", Region: "eu-central-1",
		Name: "main", Account: "corp-admin", ID: "arn:aws:eks:eu-central-1:111111111111:cluster/main",
	}
	a := newAWSCloud()
	pin := a.pin(cluster, newEnvList([]string{"AWS_CONFIG_FILE=/work/aws/config"}))
	rules := testRules()
	rules.plugins = map[string]bool{}
	for _, plugin := range a.plugins() {
		rules.plugins[plugin] = true
	}
	name := "aws-corp-admin-eu-central-1-main"
	entries, err := prepareCloudEntries([]byte(awsUpdateKubeconfig), cluster, name, pin, rules)
	if err != nil {
		t.Fatal(err)
	}
	exec := entries.config.AuthInfos[name].Exec
	wantArgs := []string{"--region", "eu-central-1", "eks", "get-token", "--cluster-name", "main", "--output", "json", "--profile=corp-admin"}
	if !reflect.DeepEqual(exec.Args, wantArgs) {
		t.Errorf("args = %q: --profile at the end, eks get-token together", exec.Args)
	}
	env := map[string]string{}
	for _, v := range exec.Env {
		env[v.Name] = v.Value
	}
	if len(env) != 2 || env["AWS_PROFILE"] != "corp-admin" || env["AWS_CONFIG_FILE"] != "/work/aws/config" {
		t.Errorf("env = %+v: the CLI's AWS_PROFILE kept, the configuration file pinned", exec.Env)
	}
	if exec.Command != "aws" || entries.config.Clusters[name].Server != "https://ABC.gr7.eu-central-1.eks.amazonaws.com" {
		t.Errorf("entry = %+v", exec)
	}
}

func TestClassifyAWS(t *testing.T) {
	for _, tc := range []struct {
		stderr  string
		stage   awsStage
		class   string
		message string // contained
	}{
		{"\nError when retrieving token from sso: Token has expired and refresh failed\n", awsStageAccount, cloudClassSignIn, "sign in"},
		{"\nError loading SSO Token: Token for corp does not exist\n", awsStageRegion, cloudClassSignIn, "sign in"},
		{"\nThe SSO session associated with this profile has expired or is otherwise invalid. To refresh this SSO session run aws sso login with the corresponding profile.\n", awsStageAccount, cloudClassSignIn, "sign in"},
		{"\nAn error occurred (ExpiredToken) when calling the GetCallerIdentity operation: The security token included in the request is expired\n", awsStageAccount, cloudClassSignIn, "expired"},
		{"\nAn error occurred (ExpiredTokenException) when calling the ListClusters operation: The security token included in the request is expired\n", awsStageRegion, cloudClassSignIn, "expired"},
		{"\nAn error occurred (AccessDeniedException) when calling the ListClusters operation: User: arn:aws:iam::111111111111:user/x is not authorized to perform: eks:ListClusters\n", awsStageRegion, cloudClassAccessDenied, "User: arn:aws:iam::111111111111:user/x is not authorized to perform: eks:ListClusters"},
		{"\nAn error occurred (AccessDenied) when calling the AssumeRole operation: denied\n", awsStageAccount, cloudClassAccessDenied, "denied"},
		{"\nAn error occurred (UnauthorizedOperation) when calling the DescribeRegions operation: You are not authorized to perform this operation.\n", awsStageAccount, cloudClassAccessDenied, "not authorized"},
		{"\nAn error occurred (UnrecognizedClientException) when calling the ListClusters operation: The security token included in the request is invalid\n", awsStageRegion, cloudClassAPIDisabled, "not enabled"},
		{"\nAn error occurred (UnrecognizedClientException) when calling the DescribeRegions operation: The security token included in the request is invalid\n", awsStageAccount, cloudClassFailed, "keys are not valid"},
		{"\nAn error occurred (InvalidClientTokenId) when calling the GetCallerIdentity operation: The security token included in the request is invalid.\n", awsStageAccount, cloudClassFailed, "keys are not valid"},
		{"\nAn error occurred (ResourceNotFoundException) when calling the DescribeCluster operation: No cluster found for name: gone.\n", awsStageRegion, cloudClassNotFound, "No cluster found for name: gone."},
		{"\nThe config profile (gone) could not be found\n", awsStageAccount, cloudClassNoIdentity, "not in the AWS CLI"},
		{"\nUnable to locate credentials. You can configure credentials by running \"aws configure\".\n", awsStageAccount, cloudClassFailed, "no credentials"},
		{"GetPassWarning: Can not control echo on the terminal.\nEnter MFA code for arn:aws:iam::111111111111:mfa/x: \n", awsStageAccount, cloudClassFailed, "MFA code"},
		{"\nCould not connect to the endpoint URL: \"https://eks.xx-new-9.amazonaws.com/clusters\"\n", awsStageRegion, cloudClassFailed, "Could not connect to the endpoint URL"},
		{"", awsStageAccount, cloudClassFailed, "aws failed"},
		{"\nYour session has expired or credentials have changed. Please reauthenticate using 'aws login'.\n", awsStageRegion, cloudClassSignIn, "in a terminal with aws login --profile corp"},
	} {
		class, message := classifyCloudError(classifyAWS(tc.stderr, awsCall{stage: tc.stage, profile: "corp"}))
		if class != tc.class || !strings.Contains(message, tc.message) {
			t.Errorf("classifyAWS(%q) = %s, %q; want %s, ~%q", tc.stderr, class, message, tc.class, tc.message)
		}
	}
	invalid := "\nAn error occurred (InvalidClientTokenId) when calling the GetCallerIdentity operation: The security token included in the request is invalid\n"
	for region, want := range map[string]string{
		"eusc-de-east-1": "AWS did not accept the profile's credentials in eusc-de-east-1: the region is not enabled for the account, or the keys are not valid",
		"us-east-1":      "the profile's keys are not valid",
		"cn-north-1":     "the profile's keys are not valid",
	} {
		if _, message := classifyCloudError(classifyAWS(invalid, awsCall{stage: awsStageAccount, region: region})); message != want {
			t.Errorf("in %s: %q, want %q", region, message, want)
		}
	}
}

func TestAWSRegions(t *testing.T) {
	for region, partition := range map[string]string{
		"cn-north-1": "aws-cn", "us-gov-west-1": "aws-us-gov", "eu-central-1": "aws", "": "aws",
		"eusc-de-east-1": "aws-eusc", "us-iso-east-1": "aws-iso", "us-isob-east-1": "aws-iso-b", "eu-isoe-west-1": "aws-iso-e", "us-isof-south-1": "aws-iso-f",
	} {
		if got := awsPartition(region); got != partition {
			t.Errorf("awsPartition(%q) = %q, want %q", region, got, partition)
		}
	}
	if regions := awsKnownRegions("us-isob-east-1"); len(regions) != 0 {
		t.Errorf("an isolated partition has no table here: %q", regions)
	}
	for _, id := range []string{"us-east-1", "us-gov-west-1", "cn-northwest-1", "eusc-de-east-1", "ap-southeast-7"} {
		if !awsRegionID.MatchString(id) {
			t.Errorf("%q is a region", id)
		}
	}
	for _, id := range []string{"", "us-east", "--region=x", "US-EAST-1", "eu-central-1 ", "a-b-1"} {
		if awsRegionID.MatchString(id) {
			t.Errorf("%q is not a region", id)
		}
	}
	for partition, regions := range awsPartitionRegions {
		for _, r := range regions {
			if !awsRegionID.MatchString(r.id) || awsPartition(r.id) != partition || r.name == "" {
				t.Errorf("%s in %s: id, partition or name wrong", r.id, partition)
			}
		}
	}
}
