// cloud_names_test.go — the wizard's name template: the default gives the
// names it always gave; text around and between the parts; the account part
// by any of its spellings; an empty part leaves no doubled or dangling
// separator; the limit; and what is refused ({name} missing, an unknown part,
// braces not paired, characters a name should not hold), with its class.
package backend

import (
	"strings"
	"testing"
)

func TestCloudNameTemplate(t *testing.T) {
	c := CloudCluster{
		Provider: "gcp", Account: "Demo Project", Region: "europe-west1", Name: "Main_Cluster", Identity: "ann@example.com",
	}
	for template, want := range map[string]string{
		"":                                     "gcp-demo-project-europe-west1-main-cluster",
		"{provider}-{project}-{region}-{name}": "gcp-demo-project-europe-west1-main-cluster",
		"work-{provider}-{project}-{name}-dev": "work-gcp-demo-project-main-cluster-dev",
		"{name}.{region}":                      "main-cluster.europe-west1",
		"{account}_{name}":                     "demo-project_main-cluster",
		"{profile}-{subscription}-{name}":      "demo-project-demo-project-main-cluster",
		"{name}-{identity}":                    "main-cluster-ann-example-com",
		"Team-{name}":                          "Team-main-cluster",
		"{provider}--{name}":                   "gcp-main-cluster",
	} {
		parsed, err := parseCloudNameTemplate(template)
		if err != nil {
			t.Errorf("%q: %v", template, err)
			continue
		}
		if got := parsed.name(c); got != want {
			t.Errorf("%q gives %q, want %q", template, got, want)
		}
	}
}

func TestCloudNameTemplate_EmptyPart(t *testing.T) {
	parsed, err := parseCloudNameTemplate("x-{region}-{name}-{region}")
	if err != nil {
		t.Fatal(err)
	}
	if got := parsed.name(CloudCluster{Name: "main"}); got != "x-main" {
		t.Fatalf("without a region: %q", got)
	}
	if got := parsed.name(CloudCluster{Name: "***"}); got != "x" {
		t.Fatalf("with nothing but text: %q", got)
	}
	only, _ := parseCloudNameTemplate("{name}")
	if got := only.name(CloudCluster{Name: "***"}); got != "cluster" {
		t.Fatalf("with nothing at all: %q", got)
	}
	long, _ := parseCloudNameTemplate("{name}_")
	if got := long.name(CloudCluster{Name: strings.Repeat("c", 300)}); len(got) > maxEntryNameLength {
		t.Fatalf("a long name: %d characters", len(got))
	}
}

func TestCloudNameTemplate_Refused(t *testing.T) {
	for template, want := range map[string]string{
		"{provider}-{region}":          "needs {name}",
		"{name}-{zone}":                "{zone} is not a part",
		"{name":                        "not closed",
		"name}-{name}":                 "without its {",
		"{name} x":                     `not ' '`,
		"{name}/x":                     `not '/'`,
		"{name}-" + string(rune(0xe9)): "not '" + string(rune(0xe9)) + "'",
	} {
		_, err := parseCloudNameTemplate(template)
		class, message := classifyError(err)
		if class != cloudClassTemplate || !strings.Contains(message, want) {
			t.Errorf("%q: %s %q, want %q", template, class, message, want)
		}
	}
}
