// cloud_entries_test.go — the entries the wizard makes of a CLI's kubeconfig:
//   - renamed, pinned (a variable replaced, a flag set as a whole), marked on
//     all three entries, the CLI's current-context left behind;
//   - refused: two clusters, a foreign plugin, a plugin not in PATH, a path
//     into the app's or a temporary directory, a variable of the app, a secret
//     beside the plugin, a file named, a secret without consent, a plugin
//     protocol client-go no longer runs (v1alpha1);
//   - allowed: a secret with consent;
//   - default names, their limit and their uniqueness.
package backend

import (
	"errors"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/clientcmd"
	kyaml "sigs.k8s.io/kustomize/kyaml/yaml"
)

// awsLikeKubeconfig is shaped as aws eks update-kubeconfig writes one.
const awsLikeKubeconfig = `apiVersion: v1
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
        value: shell-profile
`

var testCluster = CloudCluster{
	Key: "aws:arn:aws:eks:eu-central-1:111111111111:cluster/main", Provider: "aws", Identity: "prod",
	Scope: "eu-central-1", Region: "eu-central-1", Name: "main", Account: "prod",
	ID: "arn:aws:eks:eu-central-1:111111111111:cluster/main",
}

func testRules() cloudEntryRules {
	return cloudEntryRules{
		plugins:       map[string]bool{"aws": true},
		forbiddenDirs: []string{"/app/dir", "/tmp/job"},
		lookPath:      func(name string) (string, error) { return "/usr/local/bin/" + name, nil },
	}
}

func TestPrepareCloudEntries(t *testing.T) {
	pin := cloudPin{Env: []string{"AWS_PROFILE=prod", "AWS_CONFIG_FILE=/home/u/aws.conf"}, Args: [][]string{{"--profile", "prod"}}}
	entries, err := prepareCloudEntries([]byte(awsLikeKubeconfig), testCluster, "aws-prod-eu-central-1-main", pin, testRules())
	if err != nil {
		t.Fatal(err)
	}
	name := "aws-prod-eu-central-1-main"
	config := entries.config
	if config.CurrentContext != "" {
		t.Errorf("current-context came along: %q", config.CurrentContext)
	}
	context := config.Contexts[name]
	if context == nil || context.Cluster != name || context.AuthInfo != name {
		t.Fatalf("context = %+v", context)
	}
	exec := config.AuthInfos[name].Exec
	env := map[string]string{}
	for _, v := range exec.Env {
		env[v.Name] = v.Value
	}
	if len(exec.Env) != 2 || env["AWS_PROFILE"] != "prod" || env["AWS_CONFIG_FILE"] != "/home/u/aws.conf" {
		t.Errorf("env = %+v", exec.Env)
	}
	args := strings.Join(exec.Args, " ")
	if !strings.HasSuffix(args, "--output json --profile prod") {
		t.Errorf("args = %q: --profile prod appended as a pair", args)
	}
	for kind, ext := range map[string]bool{
		"cluster": hasMarker(config.Clusters[name].Extensions),
		"user":    hasMarker(config.AuthInfos[name].Extensions),
		"context": hasMarker(context.Extensions),
	} {
		if !ext {
			t.Errorf("%s has no marker", kind)
		}
	}
	marker, _ := readCloudMarker(config.Clusters[name].Extensions)
	if marker.Cluster != testCluster.ID || marker.Identity != "prod" || marker.Version != cloudMarkerVersion {
		t.Errorf("marker = %+v", marker)
	}
}

func hasMarker(extensions map[string]runtime.Object) bool {
	_, ok := readCloudMarker(extensions)
	return ok
}

func TestPrepareCloudEntries_Refusals(t *testing.T) {
	cases := map[string]struct {
		kubeconfig string
		rules      func(*cloudEntryRules)
		pin        cloudPin
	}{
		"two clusters":   {kubeconfig: strings.Replace(awsLikeKubeconfig, "contexts:", "- cluster: {server: https://x}\n  name: second\ncontexts:", 1)},
		"foreign plugin": {kubeconfig: strings.Replace(awsLikeKubeconfig, "command: aws", "command: sh", 1)},
		"plugin not in PATH": {rules: func(r *cloudEntryRules) {
			r.lookPath = func(string) (string, error) { return "", errors.New("not found") }
		}},
		"plugin in a temporary directory":   {kubeconfig: strings.Replace(awsLikeKubeconfig, "command: aws", "command: /tmp/job/aws", 1)},
		"argument into the app's directory": {pin: cloudPin{Args: [][]string{{"--cache=/app/dir/cache"}}}},
		"variable of the app":               {pin: cloudPin{Env: []string{"VORPILOT_HELPER=1"}}},
		"token beside the plugin":           {kubeconfig: strings.Replace(awsLikeKubeconfig, "    exec:", "    token: abc\n    exec:", 1)},
		"a file named":                      {kubeconfig: strings.Replace(awsLikeKubeconfig, "certificate-authority-data: Y2E=", "certificate-authority: /etc/ca.pem", 1)},
		"secret without consent":            {kubeconfig: staticKubeconfig()},
		"plugin protocol client-go dropped": {kubeconfig: strings.Replace(awsLikeKubeconfig, "k8s.io/v1beta1", "k8s.io/v1alpha1", 1)},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			kubeconfig := tc.kubeconfig
			if kubeconfig == "" {
				kubeconfig = awsLikeKubeconfig
			}
			rules := testRules()
			if tc.rules != nil {
				tc.rules(&rules)
			}
			_, err := prepareCloudEntries([]byte(kubeconfig), testCluster, "n", tc.pin, rules)
			var refusal *cloudError
			if !errors.As(err, &refusal) {
				t.Fatalf("err = %v, want a refusal", err)
			}
		})
	}
}

// staticKubeconfig is awsLikeKubeconfig with a client key instead of exec.
func staticKubeconfig() string {
	head, _, _ := strings.Cut(awsLikeKubeconfig, "    exec:")
	return head + "    client-certificate-data: Y2VydA==\n    client-key-data: a2V5\n"
}

func TestPrepareCloudEntries_SecretWithConsent(t *testing.T) {
	rules := testRules()
	rules.allowStatic = true
	entries, err := prepareCloudEntries([]byte(staticKubeconfig()), testCluster, "n", cloudPin{}, rules)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries.config.AuthInfos["n"].ClientKeyData) == 0 {
		t.Fatal("the key was lost")
	}
}

// The entries load as client-go reads them once written.
func TestPrepareCloudEntries_LoadsBack(t *testing.T) {
	entries, err := prepareCloudEntries([]byte(awsLikeKubeconfig), testCluster, "n", cloudPin{}, testRules())
	if err != nil {
		t.Fatal(err)
	}
	doc, err := parseKubeconfigDocument([]byte(minimalKubeconfig))
	if err != nil {
		t.Fatal(err)
	}
	for _, kind := range cloudEntryKinds {
		doc.appendEntry(kind, entries.nodes[kind])
	}
	out, err := doc.bytes()
	if err != nil {
		t.Fatal(err)
	}
	config, err := clientcmd.Load(out)
	if err != nil || config.Clusters["n"] == nil || !hasMarker(config.Clusters["n"].Extensions) {
		t.Fatalf("written entries load as %+v, %v", config, err)
	}
}

// A flag is set as a whole: its value replaced in either form, or the pair
// appended — even when its value appears elsewhere (a cluster named as the
// profile).
func TestSetFlagGroup(t *testing.T) {
	for _, tc := range []struct {
		args  []string
		group []string
		want  string
	}{
		{[]string{"eks", "get-token", "--cluster-name", "prod"}, []string{"--profile", "prod"}, "eks get-token --cluster-name prod --profile prod"},
		{[]string{"--region", "eu-central-1", "eks"}, []string{"--region", "us-east-1"}, "--region us-east-1 eks"},
		{[]string{"--region=eu-central-1", "eks"}, []string{"--region", "us-east-1"}, "--region us-east-1 eks"},
		{[]string{"x", "--account=b@c"}, []string{"--account=a@c"}, "x --account=a@c"},
		{[]string{"--account", "b@c", "x"}, []string{"--account=a@c"}, "--account=a@c x"},
		{[]string{"--account"}, []string{"--account=a@c"}, "--account=a@c"},
	} {
		args := &kyaml.Node{Kind: kyaml.SequenceNode}
		for _, a := range tc.args {
			args.Content = append(args.Content, &kyaml.Node{Kind: kyaml.ScalarNode, Value: a})
		}
		setFlagGroup(args, tc.group)
		var got []string
		for _, n := range args.Content {
			got = append(got, n.Value)
		}
		if strings.Join(got, " ") != tc.want {
			t.Errorf("%q + %q = %q, want %q", tc.args, tc.group, got, tc.want)
		}
	}
}

// defaultEntryName is a cluster's name by the default template.
func defaultEntryName(provider, account, region, name string) string {
	template, _ := parseCloudNameTemplate("")
	return template.name(CloudCluster{Provider: provider, Account: account, Region: region, Name: name})
}

func TestCloudEntryName(t *testing.T) {
	if got := defaultEntryName("aws", "Prod Team", "eu-central-1", "My_Cluster"); got != "aws-prod-team-eu-central-1-my-cluster" {
		t.Errorf("name = %q", got)
	}
	if got := defaultEntryName("", "", "", "***"); got != "cluster" {
		t.Errorf("empty name = %q", got)
	}
	long := defaultEntryName("gcp", strings.Repeat("p", 200), "europe-west1", strings.Repeat("c", 100))
	if len(long) > maxEntryNameLength || strings.HasSuffix(long, "-") {
		t.Errorf("long name: %d characters, %q at the end", len(long), long[len(long)-1:])
	}
	taken := map[string]bool{"a": true, "a-2": true}
	if got := uniqueCloudName("a", func(n string) bool { return taken[n] }); got != "a-3" {
		t.Errorf("unique = %q", got)
	}
	full := strings.Repeat("x", maxEntryNameLength)
	if got := uniqueCloudName(full, func(n string) bool { return n == full }); len(got) > maxEntryNameLength || !strings.HasSuffix(got, "-2") {
		t.Errorf("unique of a full-length name = %q (%d)", got, len(got))
	}
}

func TestPathMentions(t *testing.T) {
	dir := filepath.FromSlash("/app/dir")
	for value, want := range map[string]bool{
		"/app/dir":           true,
		"/app/dir/x":         true,
		"--cache=/app/dir/x": true,
		"/app/directory":     false,
		"https://app/dir":    false,
		"--cache=/elsewhere": false,
		"":                   false,
	} {
		if got := pathMentions(value, dir); got != want {
			t.Errorf("pathMentions(%q) = %v", value, got)
		}
	}
}

func TestVersionedPath(t *testing.T) {
	if goruntime.GOOS == "windows" {
		t.Skip("the paths here have no drive, so are not absolute there")
	}
	for command, want := range map[string]bool{
		"/opt/homebrew/Caskroom/gcloud-cli/550.0.0/google-cloud-sdk/bin/gke-gcloud-auth-plugin": true,
		"/usr/local/Cellar/awscli/2.15.0_1/bin/aws":                                             true,
		"/opt/tools/v1.2/bin/kubelogin":                                                         true,
		"/Users/me/google-cloud-sdk/bin/gke-gcloud-auth-plugin":                                 false,
		"/opt/homebrew/bin/gke-gcloud-auth-plugin":                                              false,
		"/opt/python3.12/bin/aws":                                                               false,
		"gke-gcloud-auth-plugin":                                                                false,
		"/opt/2.15.0":                                                                           false,
	} {
		if got := versionedPath(filepath.FromSlash(command)); got != want {
			t.Errorf("versionedPath(%q) = %v", command, got)
		}
	}
}
