// Package operations - workload_suspend.go: SUSPEND and RESUME of Deployments,
// StatefulSets and ReplicaSets (DaemonSets: workload_suspend_daemonset.go).
//
// SUSPEND scales a workload to 0 and records its replica count in the
// vortilis.com/original-replicas annotation, in one merge patch with the
// object's resourceVersion as precondition; RESUME scales it back to the
// recorded count and removes the annotation. The key is shared with namespace
// Suspend: a key on an object means it was suspended here, whoever did it.
// Nothing is read ahead of the operation — each target is read and written
// when its turn comes, through runBulk (bulk_runner.go): a few at a time on the
// operation's own request rate, a cancel starting nothing more.
package operations

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/util/retry"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// Annotation and selector keys of suspend/resume, the same strings as the
// frontend's constants/annotations.ts (workload_suspend_test.go checks it).
const (
	// AnnotationOriginalReplicas records the replica count SUSPEND took away.
	AnnotationOriginalReplicas = "vortilis.com/original-replicas"
	// AnnotationOriginalNodeSelector records a suspended DaemonSet's node
	// selector (JSON) without the never-match key.
	AnnotationOriginalNodeSelector = "vortilis.com/original-node-selector"
	// AnnotationSuspended is the never-match key in a suspended DaemonSet's
	// node selector, and the mark on a suspended CronJob and namespace.
	AnnotationSuspended = "vortilis.com/suspended"
	// AnnotationSuspendedAt is a mark earlier versions also put on workloads;
	// RESUME removes it.
	AnnotationSuspendedAt = "vortilis.com/suspended-at"
	// AnnotationHPAManifest held an HPA earlier versions deleted on suspend.
	// It is not restored any more (an HPA does not scale a target at 0); RESUME
	// leaves it in place and says so.
	AnnotationHPAManifest = "vortilis.com/hpa-manifest"
	// neverMatchValue is the never-match key's value: no node carries it.
	neverMatchValue = "never-match"
)

// Notes of a SUCCESS that did not do the obvious thing.
const (
	noteAlreadyAtZero     = "already at 0"
	noteZeroRecorded      = "already at 0; 0 recorded"
	noteCountNotRecorded  = "count not recorded"
	noteAlreadyRunning    = "already running"
	noteNothingRecorded   = "nothing recorded; left at 0"
	noteDefaultUsed       = "nothing recorded; started with %d"
	noteHPANotRestored    = "HPA not restored: manifest in " + AnnotationHPAManifest
	noteAlreadySuspended  = "already suspended"
	noteNotSuspended      = "not suspended"
	noteSelectorNotStored = "selector not recorded"
)

// workloadOutcome is what a SUSPEND or RESUME did to one workload: its
// replicas now, the replicas it was taken to (RESUME's differs per workload),
// the kind of change and a note for the row.
type workloadOutcome struct {
	replicas, target int32
	change           pbv1.WorkloadStatusUpdate_Change
	note             string
}

// executeSuspendResume runs SUSPEND or RESUME over the request's workloads.
func (wh *WorkloadHandler) executeSuspendResume(
	req *pbv1.WorkloadActionRequest,
	stream pbv1.ActionService_ExecuteWorkloadActionServer,
) error {
	ctx := stream.Context()
	startTime := time.Now()
	suspend := req.Action == pbv1.WorkloadActionType_SUSPEND
	operation := "resume"
	if suspend {
		operation = "suspend"
	}

	gvr, err := wh.getWorkloadGVR(req.WorkloadType)
	if err != nil {
		return status.Errorf(codes.InvalidArgument, "invalid workload type: %v", err)
	}
	// The operation's own clients and request rate; the typed clientset
	// reaches the scale subresource for a SUSPEND without permission to annotate.
	dynamicClient, clientset, release, err := wh.bulkClients(ctx, req.ClusterId)
	if err != nil {
		return err
	}
	defer release()

	names, err := wh.getTargetWorkloads(ctx, dynamicClient, req.Namespace, gvr, req)
	if err != nil {
		return targetWorkloadsError(err, req.ClusterId)
	}
	if len(names) == 0 {
		return status.Error(codes.NotFound, "no workloads matched selector")
	}

	target := workloadTarget{
		dynamic: dynamicClient.Resource(gvr).Namespace(req.Namespace), clientset: clientset,
		namespace: req.Namespace, workloadType: req.WorkloadType,
	}
	apply := func(ctx context.Context, name string) (workloadOutcome, error) {
		switch {
		case req.WorkloadType == pbv1.WorkloadType_DAEMONSET && suspend:
			return target.suspendDaemonSet(ctx, name)
		case req.WorkloadType == pbv1.WorkloadType_DAEMONSET:
			return target.resumeDaemonSet(ctx, name)
		case suspend:
			return target.suspendReplicas(ctx, name, req.GetSuspend().GetRequireRecord())
		default:
			return target.resumeReplicas(ctx, name, req.GetResume())
		}
	}

	metricsRecorder := wh.newMetricsRecorder(req, operation)
	result := wh.runWorkloadMutations(ctx, stream, req.ClusterId, names, metricsRecorder, workloadMutation{
		applyOutcome:   apply,
		failureMessage: "Failed to " + operation + " workload",
		failureMetric:  operation + "_failed",
		successLog: func(name string, replicas int32) {
			wh.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
				"workload_name": name, "current_replicas": replicas, "operation": operation,
			}).Info("Workload " + operation + " done")
		},
	})
	if err := bulkInterrupted(ctx, wh.logger, req.ClusterId, operation, len(names),
		result.notStarted, result.stopped); err != nil {
		return err
	}
	return wh.finishSimpleWorkloadMutation(stream, startTime, len(names), result.successful, result.failed,
		result.failedTargets, metricsRecorder, strings.ToUpper(operation)+" operation completed")
}

// workloadTarget is where one operation's workloads live and the clients
// that reach them.
type workloadTarget struct {
	dynamic      dynamic.ResourceInterface
	clientset    kubernetes.Interface
	namespace    string
	workloadType pbv1.WorkloadType
}

// withConflictRetry runs one read-and-write of a target again on a fresh
// read when the write met a newer version (409), with growing pauses
// (retry.DefaultBackoff: 4 attempts, about 310 ms of pauses in all). A
// controller rolling the workload out — just created, scaled, restarted —
// updates its status several times a second, so back-to-back attempts can
// all meet a newer version. The pauses do not watch ctx: a cancel fails the
// next read at once, after at most one pause. The last attempt's error is
// returned, a conflict included.
func withConflictRetry(run func() (workloadOutcome, error)) (workloadOutcome, error) {
	var outcome workloadOutcome
	err := retry.RetryOnConflict(retry.DefaultBackoff, func() error {
		var err error
		outcome, err = run()
		return err
	})
	return outcome, err
}

// suspendReplicas suspends a Deployment, StatefulSet or ReplicaSet.
func (t workloadTarget) suspendReplicas(ctx context.Context, name string, requireRecord bool) (workloadOutcome, error) {
	return withConflictRetry(func() (workloadOutcome, error) {
		obj, err := t.dynamic.Get(ctx, name, metav1.GetOptions{})
		if isAuthorizationDenial(err) && !requireRecord {
			// Allowed the scale subresource only: read and write the count there.
			return t.suspendThroughScale(ctx, name)
		}
		if err != nil {
			return workloadOutcome{}, fmt.Errorf("failed to get workload: %w", err)
		}
		if err := refuseManagedReplicaSet(obj, "suspend"); err != nil {
			return workloadOutcome{}, err
		}
		replicas := specReplicas(obj)
		_, recorded := obj.GetAnnotations()[AnnotationOriginalReplicas]
		if replicas == 0 && recorded {
			return workloadOutcome{change: pbv1.WorkloadStatusUpdate_CHANGE_NONE, note: noteAlreadyAtZero}, nil
		}

		// Record the count (0 for a workload already at 0, so RESUME brings
		// it back to 0 rather than to a default) and scale to 0, atomically.
		patch := map[string]any{
			"metadata": map[string]any{
				"resourceVersion": obj.GetResourceVersion(),
				"annotations":     map[string]any{AnnotationOriginalReplicas: strconv.FormatInt(replicas, 10)},
			},
		}
		if replicas > 0 {
			patch["spec"] = map[string]any{"replicas": 0}
		}
		if _, err := t.mergePatch(ctx, name, patch); err != nil {
			if isAuthorizationDenial(err) && !requireRecord {
				return t.suspendThroughScale(ctx, name)
			}
			return workloadOutcome{}, fmt.Errorf("failed to suspend workload: %w", err)
		}
		if replicas == 0 {
			return workloadOutcome{change: pbv1.WorkloadStatusUpdate_CHANGE_NONE, note: noteZeroRecorded}, nil
		}
		return workloadOutcome{change: pbv1.WorkloadStatusUpdate_CHANGE_APPLIED}, nil
	})
}

// suspendThroughScale scales a workload to 0 through the scale subresource,
// for a caller allowed that but not to change the object: the count is not
// recorded, so RESUME will need a default for it.
func (t workloadTarget) suspendThroughScale(ctx context.Context, name string) (workloadOutcome, error) {
	scale, err := getScale(ctx, t.clientset, t.namespace, t.workloadType, name)
	if err != nil {
		return workloadOutcome{}, fmt.Errorf("failed to get scale: %w", err)
	}
	if scale.Spec.Replicas == 0 {
		return workloadOutcome{change: pbv1.WorkloadStatusUpdate_CHANGE_NONE, note: noteAlreadyAtZero}, nil
	}
	scale.Spec.Replicas = 0
	if _, err := updateScale(ctx, t.clientset, t.namespace, t.workloadType, name, scale); err != nil {
		return workloadOutcome{}, fmt.Errorf("failed to update scale: %w", err)
	}
	return workloadOutcome{change: pbv1.WorkloadStatusUpdate_CHANGE_UNRECORDED, note: noteCountNotRecorded}, nil
}

// resumeReplicas resumes a Deployment, StatefulSet or ReplicaSet: back to the
// recorded count; with none recorded, a workload at 0 gets params' default (none
// given: it is left as it is) and a running one is left as it is.
func (t workloadTarget) resumeReplicas(ctx context.Context, name string, params *pbv1.ResumeParams) (workloadOutcome, error) {
	return withConflictRetry(func() (workloadOutcome, error) {
		obj, err := t.dynamic.Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return workloadOutcome{}, fmt.Errorf("failed to get workload: %w", err)
		}
		if err := refuseManagedReplicaSet(obj, "resume"); err != nil {
			return workloadOutcome{}, err
		}
		annotations := obj.GetAnnotations()
		clear := staleSuspendMarks(annotations)
		raw, recorded := annotations[AnnotationOriginalReplicas]
		if recorded {
			clear[AnnotationOriginalReplicas] = nil
		}
		want, outcome, err := planResume(specReplicas(obj), raw, recorded, params)
		if err != nil {
			return workloadOutcome{}, err
		}
		if _, ok := annotations[AnnotationHPAManifest]; ok {
			outcome.note = joinNotes(outcome.note, noteHPANotRestored)
		}

		scaleUp := outcome.change == pbv1.WorkloadStatusUpdate_CHANGE_APPLIED && want > 0
		if !scaleUp && len(clear) == 0 {
			return outcome, nil
		}
		patch := map[string]any{"metadata": map[string]any{"resourceVersion": obj.GetResourceVersion()}}
		if len(clear) > 0 {
			patch["metadata"].(map[string]any)["annotations"] = clear
		}
		if scaleUp {
			patch["spec"] = map[string]any{"replicas": want}
		}
		if _, err := t.mergePatch(ctx, name, patch); err != nil {
			return workloadOutcome{}, fmt.Errorf("failed to resume workload: %w", err)
		}
		return outcome, nil
	})
}

// planResume decides RESUME for a workload at replicas: the count to scale it
// to (want) and the outcome. A recorded count wins; started meanwhile (by
// hand, by GitOps) it keeps what runs; with nothing recorded a workload at 0
// gets params' default, none given leaves it as it is.
func planResume(replicas int64, raw string, recorded bool, params *pbv1.ResumeParams) (int64, workloadOutcome, error) {
	running := workloadOutcome{replicas: int32(replicas), target: int32(replicas),
		change: pbv1.WorkloadStatusUpdate_CHANGE_NONE, note: noteAlreadyRunning}
	switch {
	case recorded:
		n, err := strconv.ParseInt(raw, 10, 32)
		if err != nil || n < 0 {
			return 0, workloadOutcome{}, fmt.Errorf("invalid recorded replicas %q in %s", raw, AnnotationOriginalReplicas)
		}
		if replicas > 0 {
			return 0, running, nil
		}
		return n, workloadOutcome{replicas: int32(n), target: int32(n), change: pbv1.WorkloadStatusUpdate_CHANGE_APPLIED}, nil
	case replicas > 0:
		return 0, running, nil
	case params == nil || params.DefaultReplicas == nil || params.GetDefaultReplicas() == 0:
		// No default, or a default of 0: nothing to change
		return 0, workloadOutcome{change: pbv1.WorkloadStatusUpdate_CHANGE_NONE, note: noteNothingRecorded}, nil
	default:
		want := params.GetDefaultReplicas()
		return int64(want), workloadOutcome{replicas: want, target: want,
			change: pbv1.WorkloadStatusUpdate_CHANGE_APPLIED, note: fmt.Sprintf(noteDefaultUsed, want)}, nil
	}
}

// mergePatch applies a JSON merge patch to one target.
func (t workloadTarget) mergePatch(ctx context.Context, name string, patch map[string]any) (*unstructured.Unstructured, error) {
	data, err := json.Marshal(patch)
	if err != nil {
		return nil, fmt.Errorf("failed to encode patch: %w", err)
	}
	return t.dynamic.Patch(ctx, name, types.MergePatchType, data, metav1.PatchOptions{FieldManager: ActionFieldManager})
}

// specReplicas is a workload's spec.replicas; absent means the API default, 1.
func specReplicas(obj *unstructured.Unstructured) int64 {
	replicas, found, err := unstructured.NestedInt64(obj.Object, "spec", "replicas")
	if err != nil || !found {
		return 1
	}
	return replicas
}

// staleSuspendMarks are the removals (nil values of a merge patch) of the marks
// earlier versions put on suspended workloads, for those still there.
func staleSuspendMarks(annotations map[string]string) map[string]any {
	clear := map[string]any{}
	for _, key := range []string{AnnotationSuspended, AnnotationSuspendedAt} {
		if _, ok := annotations[key]; ok {
			clear[key] = nil
		}
	}
	return clear
}

// refuseManagedReplicaSet fails a ReplicaSet its Deployment controls: the
// controller undoes its scale at once, and copies the Deployment's annotations
// onto it without ever removing them — a record there would outlive the
// suspension and bring back an old revision on a later RESUME. verb is the
// operation the message tells to run on the owner ("suspend", "resume").
func refuseManagedReplicaSet(obj *unstructured.Unstructured, verb string) error {
	if obj.GetKind() != "ReplicaSet" {
		return nil
	}
	if owner := metav1.GetControllerOfNoCopy(obj); owner != nil {
		return fmt.Errorf("managed by %s %s; %s the %s", owner.Kind, owner.Name, verb, owner.Kind)
	}
	return nil
}

// isAuthorizationDenial tells a refusal of the authorizer from other 403s,
// such as an admission webhook's denial, which a fallback must not work
// around. The authorizer's message has a fixed shape —
// `<resource> "<name>" is forbidden: User "<user>" cannot <verb> resource …` —
// and a webhook's starts with `admission webhook` (its text, which may say
// "cannot" too, follows).
func isAuthorizationDenial(err error) bool {
	if !apierrors.IsForbidden(err) {
		return false
	}
	msg := err.Error()
	return !strings.Contains(msg, "admission webhook") &&
		strings.Contains(msg, `is forbidden: User "`) && strings.Contains(msg, `" cannot `)
}

// joinNotes joins two row notes.
func joinNotes(a, b string) string {
	if a == "" {
		return b
	}
	return a + "; " + b
}
