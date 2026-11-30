package events

import (
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestConvertEventToProto(t *testing.T) {
	now := metav1.Now()
	nowMicro := metav1.NowMicro()

	tests := []struct {
		name  string
		event *corev1.Event
		want  struct {
			hasEntry        bool
			name            string
			eventType       string
			reason          string
			hasInvolvedObj  bool
			involvedObjKind string
		}
	}{
		{
			name:  "nil event",
			event: nil,
			want: struct {
				hasEntry        bool
				name            string
				eventType       string
				reason          string
				hasInvolvedObj  bool
				involvedObjKind string
			}{hasEntry: false},
		},
		{
			name: "basic pod event",
			event: &corev1.Event{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-event",
					Namespace: "default",
					UID:       "123-456",
				},
				Type:           EventTypeNormal,
				Reason:         "Started",
				Message:        "Container started",
				Count:          1,
				FirstTimestamp: now,
				LastTimestamp:  now,
				EventTime:      nowMicro,
				InvolvedObject: corev1.ObjectReference{
					Kind:      "Pod",
					Name:      "test-pod",
					Namespace: "default",
					UID:       "pod-123",
				},
			},
			want: struct {
				hasEntry        bool
				name            string
				eventType       string
				reason          string
				hasInvolvedObj  bool
				involvedObjKind string
			}{
				hasEntry:        true,
				name:            "test-event",
				eventType:       EventTypeNormal,
				reason:          "Started",
				hasInvolvedObj:  true,
				involvedObjKind: "Pod",
			},
		},
		{
			name: "warning event",
			event: &corev1.Event{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "warning-event",
					Namespace: "default",
				},
				Type:    EventTypeWarning,
				Reason:  "Failed",
				Message: "Container failed",
				InvolvedObject: corev1.ObjectReference{
					Kind: "Pod",
					Name: "failed-pod",
				},
			},
			want: struct {
				hasEntry        bool
				name            string
				eventType       string
				reason          string
				hasInvolvedObj  bool
				involvedObjKind string
			}{
				hasEntry:        true,
				name:            "warning-event",
				eventType:       EventTypeWarning,
				reason:          "Failed",
				hasInvolvedObj:  true,
				involvedObjKind: "Pod",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			entry := ConvertEventToProto(tt.event)

			if !tt.want.hasEntry {
				if entry != nil {
					t.Errorf("expected nil entry, got %v", entry)
				}
				return
			}

			if entry == nil {
				t.Fatal("expected non-nil entry")
			}

			if entry.Name != tt.want.name {
				t.Errorf("Name = %v, want %v", entry.Name, tt.want.name)
			}

			if entry.Type != tt.want.eventType {
				t.Errorf("Type = %v, want %v", entry.Type, tt.want.eventType)
			}

			if entry.Reason != tt.want.reason {
				t.Errorf("Reason = %v, want %v", entry.Reason, tt.want.reason)
			}

			if tt.want.hasInvolvedObj {
				if entry.InvolvedObject == nil {
					t.Error("expected InvolvedObject, got nil")
				} else if entry.InvolvedObject.Kind != tt.want.involvedObjKind {
					t.Errorf("InvolvedObject.Kind = %v, want %v",
						entry.InvolvedObject.Kind, tt.want.involvedObjKind)
				}
			}
		})
	}
}

func TestGetEventTimestamp(t *testing.T) {
	now := time.Now()
	nowTime := metav1.NewTime(now)
	nowMicro := metav1.NewMicroTime(now)

	tests := []struct {
		name  string
		event *corev1.Event
		want  *time.Time
	}{
		{
			name: "event with EventTime",
			event: &corev1.Event{
				EventTime: nowMicro,
			},
			want: &now,
		},
		{
			name: "event with LastTimestamp",
			event: &corev1.Event{
				LastTimestamp: nowTime,
			},
			want: &now,
		},
		{
			name: "event with FirstTimestamp",
			event: &corev1.Event{
				FirstTimestamp: nowTime,
			},
			want: &now,
		},
		{
			name:  "event with no timestamps",
			event: &corev1.Event{},
			want:  nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := GetEventTimestamp(tt.event)

			if tt.want == nil {
				if got != nil {
					t.Errorf("expected nil timestamp, got %v", got)
				}
				return
			}

			if got == nil {
				t.Fatal("expected non-nil timestamp")
			}

			// Compare times with tolerance for microseconds
			diff := got.Sub(*tt.want)
			if diff < 0 {
				diff = -diff
			}
			if diff > time.Second {
				t.Errorf("timestamp diff too large: got %v, want %v, diff %v",
					got.Time, *tt.want, diff)
			}
		})
	}
}
