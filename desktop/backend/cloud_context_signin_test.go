// cloud_context_signin_test.go - a context's sign-in through its cloud's CLI:
// which plugins sign in so (aws eks get-token, the GKE plugin without
// application default credentials), the identity (the wizard's marker, then
// --profile / --account, then AWS_PROFILE, else the CLI's default), the
// entry's configuration variables of its own cloud pinned on the CLI's runs
// under their own, in the app's environment as Scout runs the plugin; the
// context and user in effect when files override them; a context that does
// not sign in so refused, as is one while another sign-in runs; the
// contexts the sign-in serves (those acting as the same identity) answered;
// and the identity's state (how it signs in, whether its session holds)
// kept a minute per identity and forgotten by a sign-in.
package backend

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"

	k8sruntime "k8s.io/apimachinery/pkg/runtime"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
)

func TestExecCloudProvider(t *testing.T) {
	cases := []struct {
		command string
		args    []string
		want    string
	}{
		{"aws", []string{"--region", "eu-west-3", "eks", "get-token", "--cluster-name", "c1"}, awsProvider},
		{"/usr/local/bin/AWS.exe", []string{"eks", "get-token"}, awsProvider},
		{"aws", []string{"--profile", "eks", "eks", "get-token"}, awsProvider},
		{"aws", []string{"sts", "get-caller-identity"}, ""},
		{"aws-iam-authenticator", []string{"token", "-i", "c1"}, ""},
		{"gke-gcloud-auth-plugin", nil, gcpProvider},
		{"gke-gcloud-auth-plugin", []string{"--use_application_default_credentials"}, ""},
		{"gke-gcloud-auth-plugin", []string{"--use_application_default_credentials=True"}, ""},
		{"gke-gcloud-auth-plugin", []string{"--use_application_default_credentials=false"}, gcpProvider},
		{"kubelogin", []string{"get-token"}, ""},
	}
	for _, c := range cases {
		if got := execCloudProvider(&clientcmdapi.ExecConfig{Command: c.command, Args: c.args}); got != c.want {
			t.Errorf("%s %v: got %q, want %q", c.command, c.args, got, c.want)
		}
	}
	if got := execCloudProvider(nil); got != "" {
		t.Errorf("no plugin: got %q", got)
	}
}

func awsUser(args []string, env ...clientcmdapi.ExecEnvVar) *clientcmdapi.AuthInfo {
	return &clientcmdapi.AuthInfo{Exec: &clientcmdapi.ExecConfig{
		Command: "aws", Args: append([]string{"eks", "get-token", "--cluster-name", "c1"}, args...), Env: env,
	}}
}

func TestCloudSignInTargetOfIdentity(t *testing.T) {
	marked := awsUser([]string{"--profile=flag"})
	marked.Extensions = map[string]k8sruntime.Object{cloudMarkerName: &k8sruntime.Unknown{
		Raw: []byte(`{"version":1,"provider":"aws","identity":"marked","cluster":"arn:c1"}`),
	}}
	gke := &clientcmdapi.AuthInfo{Exec: &clientcmdapi.ExecConfig{Command: "gke-gcloud-auth-plugin", Args: []string{"--account", "ann@example.com"}}}
	cases := []struct {
		name string
		user *clientcmdapi.AuthInfo
		want string
	}{
		{"the marker first", marked, "marked"},
		{"--profile=P", awsUser([]string{"--profile=flag"}, clientcmdapi.ExecEnvVar{Name: "AWS_PROFILE", Value: "env"}), "flag"},
		{"--profile P", awsUser([]string{"--profile", "spaced"}), "spaced"},
		{"AWS_PROFILE without a flag", awsUser(nil, clientcmdapi.ExecEnvVar{Name: "AWS_PROFILE", Value: "env"}), "env"},
		{"none: the CLI's default", awsUser(nil), ""},
		{"GKE --account", gke, "ann@example.com"},
	}
	for _, c := range cases {
		target, ok := cloudSignInTargetOf(c.user)
		if !ok || target.identity != c.want {
			t.Errorf("%s: got %q (%v), want %q", c.name, target.identity, ok, c.want)
		}
	}
	if _, ok := cloudSignInTargetOf(&clientcmdapi.AuthInfo{Token: "t"}); ok {
		t.Error("a token user signs in through a cloud's CLI")
	}
}

func TestCloudSignInTargetOfEnv(t *testing.T) {
	user := awsUser(nil,
		clientcmdapi.ExecEnvVar{Name: "AWS_SHARED_CREDENTIALS_FILE", Value: "/c/credentials"},
		clientcmdapi.ExecEnvVar{Name: "AWS_PROFILE", Value: "p"},
		clientcmdapi.ExecEnvVar{Name: "AWS_REGION", Value: "eu-west-3"},
		clientcmdapi.ExecEnvVar{Name: "AWS_CONFIG_FILE", Value: "/c/config"},
	)
	user.Exec.Env = append(user.Exec.Env, clientcmdapi.ExecEnvVar{Name: "CLOUDSDK_CONFIG", Value: "/g"})
	target, _ := cloudSignInTargetOf(user)
	want := []string{"AWS_CONFIG_FILE=/c/config", "AWS_SHARED_CREDENTIALS_FILE=/c/credentials"}
	if !reflect.DeepEqual(target.env, want) {
		t.Errorf("env = %v, want %v (only the entry's own cloud's)", target.env, want)
	}
	gke := &clientcmdapi.AuthInfo{Exec: &clientcmdapi.ExecConfig{Command: "gke-gcloud-auth-plugin", Env: []clientcmdapi.ExecEnvVar{
		{Name: "CLOUDSDK_CORE_ACCOUNT", Value: "ann@example.com"}, {Name: "CLOUDSDK_CONFIG", Value: "/g"},
	}}}
	target, _ = cloudSignInTargetOf(gke)
	if want := []string{"CLOUDSDK_CONFIG=/g", "CLOUDSDK_CORE_ACCOUNT=ann@example.com"}; !reflect.DeepEqual(target.env, want) {
		t.Errorf("GKE env = %v, want %v", target.env, want)
	}
}

func TestWithPluginEnvRunsInTheAppsEnvironment(t *testing.T) {
	var got cloudCall
	record := func(_ context.Context, c cloudCall) (cloudResult, error) {
		got = c
		return cloudResult{}, nil
	}
	call := withPluginEnv(record, []string{"CLOUDSDK_CONFIG=/g"})
	_, _ = call(context.Background(), cloudCall{Env: []string{"CLOUDSDK_CORE_DISABLE_PROMPTS=1"}})
	if want := []string{"CLOUDSDK_CONFIG=/g", "CLOUDSDK_CORE_DISABLE_PROMPTS=1"}; !reflect.DeepEqual(got.Env, want) || !got.AppEnv {
		t.Errorf("call = %+v, want env %v in the app's environment", got, want)
	}
	// The runner then starts from the app's environment, not the shell's locations.
	r := &cloudRunner{
		baseEnv: func(context.Context) []string { return []string{"AWS_CONFIG_FILE=/shell"} },
		appEnv:  func() []string { return []string{"HOME=/h"} },
	}
	if env := r.envOf(context.Background(), cloudCall{AppEnv: true}); !reflect.DeepEqual(env, []string{"HOME=/h"}) {
		t.Errorf("app env = %v", env)
	}
	if env := r.envOf(context.Background(), cloudCall{}); !reflect.DeepEqual(env, []string{"AWS_CONFIG_FILE=/shell"}) {
		t.Errorf("wizard env = %v", env)
	}
}

// signInFake signs in at once, recording whom.
type signInFake struct {
	*fakeCloud
	mu        sync.Mutex
	got       []string
	err       error
	kindReads int
}

func (f *signInFake) signIn(_ context.Context, _ cloudCaller, identity string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.got = append(f.got, identity)
	return f.err
}

// signInKind counts its reads, else as fakeCloud's.
func (f *signInFake) signInKind(ctx context.Context, call cloudCaller, identity string) (string, error) {
	f.mu.Lock()
	f.kindReads++
	f.mu.Unlock()
	return f.fakeCloud.signInKind(ctx, call, identity)
}

const contextSignInKubeconfig = `apiVersion: v1
kind: Config
clusters:
- name: c
  cluster: {server: "https://c.example"}
contexts:
- name: ua-one
  context: {cluster: c, user: ua-one}
- name: ua-two
  context: {cluster: c, user: ua-two}
- name: other
  context: {cluster: c, user: other}
- name: plain
  context: {cluster: c, user: plain}
- name: gke
  context: {cluster: c, user: gke}
- name: keyed
  context: {cluster: c, user: keyed}
users:
- name: keyed
  user:
    exec: {apiVersion: client.authentication.k8s.io/v1beta1, command: aws, args: [eks, get-token, --cluster-name, four, --profile, keys-deploy]}
- name: ua-one
  user:
    exec: {apiVersion: client.authentication.k8s.io/v1beta1, command: aws, args: [eks, get-token, --cluster-name, one, --profile, ua]}
- name: ua-two
  user:
    exec:
      apiVersion: client.authentication.k8s.io/v1beta1
      command: aws
      args: [eks, get-token, --cluster-name, two]
      env: [{name: AWS_PROFILE, value: ua}]
- name: other
  user:
    exec: {apiVersion: client.authentication.k8s.io/v1beta1, command: aws, args: [eks, get-token, --cluster-name, three, --profile, team-b]}
- name: plain
  user: {token: abc}
- name: gke
  user:
    exec: {apiVersion: client.authentication.k8s.io/v1beta1, command: gke-gcloud-auth-plugin}
`

func contextSignInService(t *testing.T) (*cloudService, *signInFake, *signInFake) {
	t.Helper()
	aws, gcp := &signInFake{fakeCloud: &fakeCloud{}}, &signInFake{fakeCloud: &fakeCloud{}}
	s, file := newTestCloudServiceOf(t, map[string]cloudProvider{awsProvider: aws, gcpProvider: gcp})
	if err := os.WriteFile(file, []byte(contextSignInKubeconfig), 0o600); err != nil {
		t.Fatal(err)
	}
	return s, aws, gcp
}

func TestSignInContextServesTheSameIdentity(t *testing.T) {
	s, aws, _ := contextSignInService(t)
	served, err := s.signInContext("ua-two")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"ua-one", "ua-two"}; !reflect.DeepEqual(served, want) {
		t.Errorf("served %v, want %v", served, want)
	}
	if !reflect.DeepEqual(aws.got, []string{"ua"}) {
		t.Errorf("signed in %v, want [ua]", aws.got)
	}
}

func TestSignInContextWithoutAnIdentityTakesTheCLIsDefault(t *testing.T) {
	s, _, gcp := contextSignInService(t)
	served, err := s.signInContext("gke")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(served, []string{"gke"}) || !reflect.DeepEqual(gcp.got, []string{"a"}) {
		t.Errorf("served %v, signed in %v", served, gcp.got)
	}
}

func TestSignInContextRefusals(t *testing.T) {
	s, aws, _ := contextSignInService(t)
	for _, name := range []string{"plain", "missing"} {
		if _, err := s.signInContext(name); !errors.Is(err, errCloudNoContextSignIn) {
			t.Errorf("%s: got %v", name, err)
		}
	}
	aws.err = &cloudError{Class: cloudClassFailed, Message: "profile team-b does not sign in with SSO"}
	if served, err := s.signInContext("other"); err == nil || served != nil {
		t.Errorf("a failed sign-in served %v, %v", served, err)
	}
	aws.err = nil
	s.mu.Lock()
	s.signInCancel = func() {} // the wizard's sign-in runs
	s.mu.Unlock()
	if _, err := s.signInContext("ua-one"); !errors.Is(err, errCloudSignInActive) {
		t.Errorf("a second sign-in at once: %v", err)
	}
}

func TestSignInStateOf(t *testing.T) {
	s, aws, _ := contextSignInService(t)
	aws.signInErr = map[string]error{
		"keys-deploy": &cloudError{Class: cloudClassSignIn, Message: "sign in again"},
		"team-b":      &cloudError{Class: cloudClassFailed, Message: "the network is down"},
	}
	for name, want := range map[string]CloudSignInState{
		"ua-one": {Kind: cloudSignInBrowser, Session: cloudSessionValid, Principal: "arn:aws:iam::123456789012:role/ua", PrincipalKind: "role"},
		"keyed":  {Kind: cloudSignInKeys, Session: cloudSessionExpired},
		"other":  {Kind: cloudSignInBrowser, Session: cloudSessionUnknown},
	} {
		if got, err := s.signInStateOf(name); err != nil || got != want {
			t.Errorf("%s: %+v, %v; want %+v", name, got, err, want)
		}
	}
	// ua-two acts as ua too: the state read for ua-one stands.
	if got, _ := s.signInStateOf("ua-two"); got.Session != cloudSessionValid || aws.kindReads != 3 {
		t.Errorf("ua-two: %+v after %d reads, want the one read for ua-one", got, aws.kindReads)
	}
	// A sign-in from here forgets it; so does time.
	if _, err := s.signInContext("ua-one"); err != nil {
		t.Fatal(err)
	}
	_, _ = s.signInStateOf("ua-two")
	if aws.kindReads != 4 {
		t.Errorf("a sign-in left the old state: %d reads", aws.kindReads)
	}
	s.now = func() time.Time { return time.Now().Add(cloudSignInStateTTL + time.Second) }
	_, _ = s.signInStateOf("ua-one")
	if aws.kindReads != 5 {
		t.Errorf("an old state is not read again: %d reads", aws.kindReads)
	}
	if _, err := s.signInStateOf("plain"); !errors.Is(err, errCloudNoContextSignIn) {
		t.Errorf("plain: %v", err)
	}
}

// A check that passed with a notice (an AWS profile's region not enabled) holds a session.
func TestCloudSession(t *testing.T) {
	for name, tc := range map[string]struct {
		err  error
		want string
	}{
		"passed":      {nil, cloudSessionValid},
		"a notice":    {awsMovedNotice("eu-south-1", "us-east-1"), cloudSessionValid},
		"sign in":     {&cloudError{Class: cloudClassSignIn, Message: "the profile has to sign in to AWS again"}, cloudSessionExpired},
		"the network": {&cloudError{Class: cloudClassFailed, Message: "could not connect"}, cloudSessionUnknown},
	} {
		if got := cloudSession(tc.err); got != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
}

// A file earlier in the list overrides the user: its definition signs in.
func TestSignInContextUsesTheUserInEffect(t *testing.T) {
	s, aws, _ := contextSignInService(t)
	first := s.editor.paths()[0]
	earlier := filepath.Join(t.TempDir(), "earlier")
	override := `apiVersion: v1
kind: Config
users:
- name: ua-two
  user:
    exec: {apiVersion: client.authentication.k8s.io/v1beta1, command: aws, args: [eks, get-token, --cluster-name, two, --profile, override]}
`
	if err := os.WriteFile(earlier, []byte(override), 0o600); err != nil {
		t.Fatal(err)
	}
	s.editor.paths = func() []string { return []string{earlier, first} }
	served, err := s.signInContext("ua-two")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(aws.got, []string{"override"}) || !reflect.DeepEqual(served, []string{"ua-two"}) {
		t.Errorf("signed in %v, served %v", aws.got, served)
	}
}
