// stats_history_test.go — GetUsageHistory's internal steps:
// argument checks, the caller's read of the object (what it keeps, a refusal
// passed on), and the rendering of a history and of the store's failures.
package service

import (
	"context"
	"errors"
	"math"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/core/metricsstore"
	"vortilis.com/vorpilot/internal/k8sstatus"
)

func TestValidateHistoryRequest(t *testing.T) {
	pod := pbv1.UsageTargetKind_USAGE_TARGET_KIND_POD
	node := pbv1.UsageTargetKind_USAGE_TARGET_KIND_NODE
	cases := map[string]struct {
		req *pbv1.GetUsageHistoryRequest
		ok  bool
	}{
		"pod":                   {&pbv1.GetUsageHistoryRequest{ClusterId: "c", Kind: pod, Namespace: "prod", Name: "web-0"}, true},
		"node":                  {&pbv1.GetUsageHistoryRequest{ClusterId: "c", Kind: node, Name: "ip-10-0-0-1.ec2.internal"}, true},
		"no cluster":            {&pbv1.GetUsageHistoryRequest{Kind: pod, Namespace: "prod", Name: "web-0"}, false},
		"no kind":               {&pbv1.GetUsageHistoryRequest{ClusterId: "c", Namespace: "prod", Name: "web-0"}, false},
		"bad window":            {&pbv1.GetUsageHistoryRequest{ClusterId: "c", Kind: pod, Namespace: "prod", Name: "web-0", Window: 99}, false},
		"regex in the name":     {&pbv1.GetUsageHistoryRequest{ClusterId: "c", Kind: pod, Namespace: "prod", Name: ".*"}, false},
		"no namespace":          {&pbv1.GetUsageHistoryRequest{ClusterId: "c", Kind: pod, Name: "web-0"}, false},
		"node with a namespace": {&pbv1.GetUsageHistoryRequest{ClusterId: "c", Kind: node, Namespace: "x", Name: "n"}, false},
		"namespace":             {&pbv1.GetUsageHistoryRequest{ClusterId: "c", Kind: pbv1.UsageTargetKind_USAGE_TARGET_KIND_NAMESPACE, Name: "team-a"}, true},
		"namespace twice":       {&pbv1.GetUsageHistoryRequest{ClusterId: "c", Kind: pbv1.UsageTargetKind_USAGE_TARGET_KIND_NAMESPACE, Name: "a", Namespace: "a"}, false},
		"dotted namespace":      {&pbv1.GetUsageHistoryRequest{ClusterId: "c", Kind: pbv1.UsageTargetKind_USAGE_TARGET_KIND_NAMESPACE, Name: "a.b"}, false},
		"cluster":               {&pbv1.GetUsageHistoryRequest{ClusterId: "c", Kind: pbv1.UsageTargetKind_USAGE_TARGET_KIND_CLUSTER}, true},
		"cluster with a name":   {&pbv1.GetUsageHistoryRequest{ClusterId: "c", Kind: pbv1.UsageTargetKind_USAGE_TARGET_KIND_CLUSTER, Name: "x"}, false},
	}
	for name, c := range cases {
		_, window, err := validateHistoryRequest(c.req)
		if c.ok != (err == nil) || (!c.ok && status.Code(err) != codes.InvalidArgument) {
			t.Errorf("%s: got %v", name, err)
		}
		if c.ok && window != time.Hour {
			t.Errorf("%s: an unspecified window is one hour, got %s", name, window)
		}
	}
}

func TestReadHistoryTarget(t *testing.T) {
	indexed := batchv1.IndexedCompletion
	completions := int32(120)
	client := fake.NewSimpleClientset(
		&appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Namespace: "prod", Name: "web", UID: "d1"},
			Spec: appsv1.DeploymentSpec{Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "web"}}}},
		&batchv1.Job{ObjectMeta: metav1.ObjectMeta{Namespace: "prod", Name: "train", UID: "j1"},
			Spec: batchv1.JobSpec{CompletionMode: &indexed, Completions: &completions,
				Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"batch.kubernetes.io/controller-uid": "j1"}}}},
		&batchv1.CronJob{ObjectMeta: metav1.ObjectMeta{Namespace: "prod", Name: "backup", UID: "c1"},
			Status: batchv1.CronJobStatus{Active: []corev1.ObjectReference{{Name: "backup-29362045"}}}},
	)
	ctx := context.Background()
	deployment, err := readHistoryTarget(ctx, client, pbv1.UsageTargetKind_USAGE_TARGET_KIND_DEPLOYMENT, "prod", "web")
	if err != nil || deployment.UID != "d1" || deployment.Selector != "app=web" || deployment.Kind != metricsstore.TargetDeployment {
		t.Fatalf("deployment: %+v, %v", deployment, err)
	}
	job, _ := readHistoryTarget(ctx, client, pbv1.UsageTargetKind_USAGE_TARGET_KIND_JOB, "prod", "train")
	if !job.Indexed || job.Completions != 120 {
		t.Fatalf("job: %+v", job)
	}
	cronJob, _ := readHistoryTarget(ctx, client, pbv1.UsageTargetKind_USAGE_TARGET_KIND_CRON_JOB, "prod", "backup")
	if cronJob.Indexed || cronJob.Completions != 1 || len(cronJob.ActiveJobs) != 1 {
		t.Fatalf("cronjob: %+v", cronJob)
	}
	if _, err := readHistoryTarget(ctx, client, pbv1.UsageTargetKind_USAGE_TARGET_KIND_POD, "prod", "nope"); k8sstatus.Code(err, "c", codes.Internal) != codes.NotFound {
		t.Fatalf("an absent object is NotFound: %v", err)
	}

	refused := fake.NewSimpleClientset()
	refused.PrependReactor("get", "pods", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(corev1.Resource("pods"), "web-0", errors.New("rbac"))
	})
	if _, err := readHistoryTarget(ctx, refused, pbv1.UsageTargetKind_USAGE_TARGET_KIND_POD, "prod", "web-0"); k8sstatus.Code(err, "c", codes.Internal) != codes.PermissionDenied {
		t.Fatalf("an object the caller may not get is PermissionDenied: %v", err)
	}

	// A namespace: the gate is listing its pods.
	namespace, err := readHistoryTarget(ctx, client, pbv1.UsageTargetKind_USAGE_TARGET_KIND_NAMESPACE, "", "prod")
	if err != nil || namespace.Kind != metricsstore.TargetNamespace || namespace.Namespace != "prod" || namespace.Name != "prod" {
		t.Fatalf("namespace: %+v, %v", namespace, err)
	}
	noPods := fake.NewSimpleClientset()
	noPods.PrependReactor("list", "pods", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(corev1.Resource("pods"), "", errors.New("rbac"))
	})
	if _, err := readHistoryTarget(ctx, noPods, pbv1.UsageTargetKind_USAGE_TARGET_KIND_NAMESPACE, "", "prod"); k8sstatus.Code(err, "c", codes.Internal) != codes.PermissionDenied {
		t.Fatalf("a namespace whose pods the caller may not list is PermissionDenied: %v", err)
	}
}

func TestHistoryResponse(t *testing.T) {
	limit := 2.0
	history := &metricsstore.History{
		Status: metricsstore.StatusStore, Start: time.Unix(1000, 0), Step: 15 * time.Second, Points: 3,
		Series:         []metricsstore.Series{{Metric: metricsstore.MetricCPU, Values: []float64{1, math.NaN(), 3}}},
		RequestsSource: metricsstore.RequestsCurrent,
		Current:        &metricsstore.Resources{Pods: 2, CPURequests: 1, CPULimits: limit, HasCPULimits: true},
		FullIn:         time.Hour, HasForecast: true,
		Restarts: []metricsstore.RestartEvent{{At: time.Unix(1015, 0), Pod: "p", Container: "c", OOM: true}},
	}
	response := historyResponse(history)
	series := response.GetSeries()[0]
	if response.GetSource() != pbv1.UsageSource_USAGE_SOURCE_STORE || response.GetStepSeconds() != 15 ||
		series.GetMetric() != pbv1.UsageMetric_USAGE_METRIC_CPU || len(series.GetGaps()) != 1 || series.GetGaps()[0] != 1 ||
		series.GetValues()[1] != 0 || series.GetValues()[2] != 3 {
		t.Fatalf("series: %+v", response)
	}
	current := response.GetCurrent()
	if current.GetCpuLimits() != 2 || current.MemoryLimits != nil || response.GetFullInSeconds() != 3600 ||
		response.GetRequestsSource() != pbv1.UsageRequestsSource_USAGE_REQUESTS_SOURCE_CURRENT || !response.GetRestarts()[0].GetOom() {
		t.Fatalf("current / forecast / restarts: %+v", response)
	}
	if none := historyResponse(&metricsstore.History{Status: metricsstore.StatusNone, Reason: "not_found"}); none.GetSource() != pbv1.UsageSource_USAGE_SOURCE_NONE ||
		none.GetReason() != "not_found" || none.GetStart() != nil {
		t.Fatalf("none: %+v", none)
	}
}

func TestHistoryError(t *testing.T) {
	cases := []struct {
		err  error
		want codes.Code
	}{
		{metricsstore.ErrHistoryBusy, codes.Unavailable},
		{&metricsstore.HistoryUnavailableError{Err: errors.New("no endpoints")}, codes.Unavailable},
		{context.DeadlineExceeded, codes.DeadlineExceeded},
		{errors.New("boom"), codes.Internal},
	}
	for _, c := range cases {
		if got := status.Code(historyError(c.err)); got != c.want {
			t.Errorf("%v: got %s, want %s", c.err, got, c.want)
		}
	}
}
