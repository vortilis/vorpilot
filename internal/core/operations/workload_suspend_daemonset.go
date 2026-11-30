// Package operations - workload_suspend_daemonset.go: SUSPEND and RESUME of a
// DaemonSet, which has no replica count to set.
//
// SUSPEND adds the never-match key vortilis.com/suspended to the pod template's
// node selector, so the DaemonSet's pods leave every node, and records the
// selector it had in vortilis.com/original-node-selector; RESUME puts that
// selector back and removes the key. The keys are those namespace Suspend
// uses: either Resume brings back a DaemonSet the other suspended. A
// DaemonSet counts as suspended when its selector carries the key — an
// annotation can outlive a selector GitOps put back.
package operations

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

// podNodeSelector is a DaemonSet's spec.template.spec.nodeSelector.
func podNodeSelector(obj *unstructured.Unstructured) map[string]string {
	selector, _, _ := unstructured.NestedStringMap(obj.Object, "spec", "template", "spec", "nodeSelector")
	return selector
}

// restoredSelector is the node selector part of RESUME's merge patch: the
// recorded selector's keys set again (a merge patch keeps the others) and the
// never-match key removed (null deletes it). Nothing recorded: only the key
// removed.
func restoredSelector(raw string, recorded bool) (map[string]any, error) {
	restore := map[string]any{AnnotationSuspended: nil}
	if !recorded {
		return restore, nil
	}
	original := map[string]string{}
	if err := json.Unmarshal([]byte(raw), &original); err != nil {
		return nil, fmt.Errorf("invalid recorded node selector in %s: %w", AnnotationOriginalNodeSelector, err)
	}
	for key, value := range original {
		if key != AnnotationSuspended {
			restore[key] = value
		}
	}
	return restore, nil
}

// suspendDaemonSet moves a DaemonSet's pods off every node.
func (t workloadTarget) suspendDaemonSet(ctx context.Context, name string) (workloadOutcome, error) {
	return withConflictRetry(func() (workloadOutcome, error) {
		obj, err := t.dynamic.Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return workloadOutcome{}, fmt.Errorf("failed to get workload: %w", err)
		}
		selector := podNodeSelector(obj)
		if selector[AnnotationSuspended] == neverMatchValue {
			return workloadOutcome{change: pbv1.WorkloadStatusUpdate_CHANGE_NONE, note: noteAlreadySuspended}, nil
		}
		// The selector to restore never holds the key itself.
		original := maps.Clone(selector)
		if original == nil {
			original = map[string]string{}
		}
		delete(original, AnnotationSuspended)
		recorded, err := json.Marshal(original)
		if err != nil {
			return workloadOutcome{}, fmt.Errorf("failed to encode node selector: %w", err)
		}
		patch := map[string]any{
			"metadata": map[string]any{
				"resourceVersion": obj.GetResourceVersion(),
				"annotations":     map[string]any{AnnotationOriginalNodeSelector: string(recorded)},
			},
			"spec": map[string]any{"template": map[string]any{"spec": map[string]any{
				"nodeSelector": map[string]any{AnnotationSuspended: neverMatchValue},
			}}},
		}
		if _, err := t.mergePatch(ctx, name, patch); err != nil {
			return workloadOutcome{}, fmt.Errorf("failed to suspend workload: %w", err)
		}
		return workloadOutcome{change: pbv1.WorkloadStatusUpdate_CHANGE_APPLIED}, nil
	})
}

// resumeDaemonSet brings a suspended DaemonSet's pods back: its recorded
// selector, or with none recorded just without the never-match key.
func (t workloadTarget) resumeDaemonSet(ctx context.Context, name string) (workloadOutcome, error) {
	return withConflictRetry(func() (workloadOutcome, error) {
		obj, err := t.dynamic.Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return workloadOutcome{}, fmt.Errorf("failed to get workload: %w", err)
		}
		annotations := obj.GetAnnotations()
		clear := staleSuspendMarks(annotations)
		raw, recorded := annotations[AnnotationOriginalNodeSelector]
		if recorded {
			clear[AnnotationOriginalNodeSelector] = nil
		}
		patch := map[string]any{"metadata": map[string]any{"resourceVersion": obj.GetResourceVersion()}}
		if len(clear) > 0 {
			patch["metadata"].(map[string]any)["annotations"] = clear
		}

		outcome := workloadOutcome{change: pbv1.WorkloadStatusUpdate_CHANGE_APPLIED}
		suspended := podNodeSelector(obj)[AnnotationSuspended] == neverMatchValue
		switch {
		case !suspended && len(clear) == 0:
			return workloadOutcome{change: pbv1.WorkloadStatusUpdate_CHANGE_NONE, note: noteNotSuspended}, nil
		case !suspended:
			// Not suspended: only leftovers to clear
			outcome = workloadOutcome{change: pbv1.WorkloadStatusUpdate_CHANGE_NONE, note: noteNotSuspended}
		default:
			restore, err := restoredSelector(raw, recorded)
			if err != nil {
				return workloadOutcome{}, err
			}
			if !recorded {
				outcome.note = noteSelectorNotStored
			}
			patch["spec"] = map[string]any{"template": map[string]any{"spec": map[string]any{"nodeSelector": restore}}}
		}
		if _, err := t.mergePatch(ctx, name, patch); err != nil {
			return workloadOutcome{}, fmt.Errorf("failed to resume workload: %w", err)
		}
		return outcome, nil
	})
}
