// podnames_test.go — the pod name patterns against names generated the way
// Kubernetes generates them (the rules are restated here literally from the
// API server and the controllers, see podnames.go), around every cut.
package metricsstore

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// k8sGenerated is the API server's SimpleNameGenerator with a fixed suffix.
func k8sGenerated(base string) string {
	if len(base) > maxGeneratedNameLength {
		base = base[:maxGeneratedNameLength]
	}
	return base + "x7b2q"
}

// k8sIndexedPrefix is the job controller's podGenerateNameWithIndex.
func k8sIndexedPrefix(job string, index int) string {
	appendIndex := "-" + strconv.Itoa(index) + "-"
	prefix := job + appendIndex
	if len(prefix) > maxGeneratedNameLength {
		prefix = job[:maxGeneratedNameLength-len(appendIndex)] + appendIndex
	}
	return prefix
}

func anchored(t *testing.T, pattern string) *regexp.Regexp {
	t.Helper()
	return regexp.MustCompile("^(?:" + pattern + ")$")
}

func name(n int) string {
	return strings.Repeat("a", n-1) + "z"
}

func TestControllerPods_AroundTheCut(t *testing.T) {
	for n := 50; n <= 70; n++ {
		owner := name(n)
		re := anchored(t, controllerPods(owner))
		if pod := k8sGenerated(owner + "-"); !re.MatchString(pod) {
			t.Errorf("length %d: %q does not match %q", n, pod, re)
		}
	}
	re := anchored(t, controllerPods("web"))
	for _, other := range []string{"web-admin-x7b2q", "web-abcde", "web-x7b2", "webx-x7b2q"} {
		if re.MatchString(other) {
			t.Errorf("%q must not match the pods of web", other)
		}
	}
	if !anchored(t, controllerPods("api.v2")).MatchString("api.v2-x7b2q") || anchored(t, controllerPods("api.v2")).MatchString("apiXv2-x7b2q") {
		t.Error("a dot in a name must be literal")
	}
}

func TestCronJobPods_EveryNameLength(t *testing.T) {
	const minute = 29362045 // 2025-10
	for n := 40; n <= 52; n++ {
		cronJob := name(n)
		job := fmt.Sprintf("%s-%d", cronJob, minute)
		re := anchored(t, cronJobPods(cronJob, indexDigitsFor(1000)))
		if pod := k8sGenerated(job + "-"); !re.MatchString(pod) {
			t.Errorf("length %d: run pod %q does not match", n, pod)
		}
		for _, index := range []int{0, 7, 42, 123, 999} {
			if pod := k8sGenerated(k8sIndexedPrefix(job, index)); !re.MatchString(pod) {
				t.Errorf("length %d index %d: indexed run pod %q does not match", n, index, pod)
			}
		}
	}
	// A Job created by hand under another name is not a run.
	if anchored(t, cronJobPods("backup", 1)).MatchString("backup-manual-x7b2q") {
		t.Error("a hand-made Job must not match")
	}
}

func TestJobPods_Indexed(t *testing.T) {
	for n := 50; n <= 63; n++ {
		job := name(n)
		re := anchored(t, jobPods(literal(job), true, indexDigitsFor(10000)))
		for _, index := range []int{0, 7, 42, 123, 9999} {
			if pod := k8sGenerated(k8sIndexedPrefix(job, index)); !re.MatchString(pod) {
				t.Errorf("length %d index %d: %q does not match", n, index, pod)
			}
		}
		if pod := k8sGenerated(k8sIndexedPrefix(job, 12345)); re.MatchString(pod) {
			t.Errorf("an index past the completions must not match: %q", pod)
		}
	}
	re := anchored(t, jobPods(literal("migrate"), false, 0))
	if !re.MatchString("migrate-x7b2q") || re.MatchString("migrate-0-x7b2q") {
		t.Error("a non-indexed Job matches its pods only")
	}
	// Before Kubernetes 1.28 an indexed Job's pods had no index in their names.
	if !anchored(t, jobPods(literal("train"), true, 2)).MatchString("train-x7b2q") {
		t.Error("an indexed Job also matches the pod names of older clusters")
	}
}

// TestGeneratedAmong_SuffixOnce: many prefixes, one suffix, and
// the cut of each prefix stays its own.
func TestGeneratedAmong_SuffixOnce(t *testing.T) {
	long := name(60)
	pattern := generatedAmong([]nameTemplate{controllerPrefix("web-aaa"), controllerPrefix(long)})
	if strings.Count(pattern, generatedSuffix) != 1 {
		t.Fatalf("the suffix is written once: %s", pattern)
	}
	re := anchored(t, pattern)
	if !re.MatchString("web-aaa-x7b2q") || !re.MatchString(k8sGenerated(long+"-")) || re.MatchString("web-bbb-x7b2q") {
		t.Fatalf("pattern %s", pattern)
	}
}

func TestStatefulSetAndExactPods(t *testing.T) {
	re := anchored(t, statefulSetPods("db"))
	if !re.MatchString("db-0") || !re.MatchString("db-12") || re.MatchString("db-x") || re.MatchString("db-replica-0") {
		t.Error("statefulset pods")
	}
	if !anchored(t, exactPod("a.b")).MatchString("a.b") || anchored(t, exactPod("a.b")).MatchString("axb") {
		t.Error("exact pod")
	}
}

func TestIndexDigitsFor(t *testing.T) {
	cases := map[int32]int{0: 1, 1: 1, 10: 1, 11: 2, 100: 2, 101: 3, 1 << 30: maxIndexDigits}
	for completions, want := range cases {
		if got := indexDigitsFor(completions); got != want {
			t.Errorf("completions %d: got %d, want %d", completions, got, want)
		}
	}
}
