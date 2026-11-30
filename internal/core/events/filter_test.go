package events

import (
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

func TestBuildResourceFieldSelector(t *testing.T) {
	tests := []struct {
		name    string
		req     *scoutv1.ResourceEventsRequest
		want    string
		wantErr bool
	}{
		{
			name: "basic pod selector",
			req: &scoutv1.ResourceEventsRequest{
				Kind: "Pod",
				Name: "test-pod",
			},
			want:    "involvedObject.kind=Pod,involvedObject.name=test-pod",
			wantErr: false,
		},
		{
			name: "pod selector with type",
			req: &scoutv1.ResourceEventsRequest{
				Kind: "Pod",
				Name: "test-pod",
				Type: "Warning",
			},
			want:    "involvedObject.kind=Pod,involvedObject.name=test-pod,type=Warning",
			wantErr: false,
		},
		{
			name: "only kind",
			req: &scoutv1.ResourceEventsRequest{
				Kind: "Node",
			},
			want:    "involvedObject.kind=Node",
			wantErr: false,
		},
		{
			name: "missing kind",
			req: &scoutv1.ResourceEventsRequest{
				Name: "test-pod",
			},
			wantErr: true,
		},
		{
			name: "invalid type",
			req: &scoutv1.ResourceEventsRequest{
				Kind: "Pod",
				Type: "Invalid",
			},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := BuildResourceFieldSelector(tt.req)
			if (err != nil) != tt.wantErr {
				t.Errorf("BuildResourceFieldSelector() error = %v, wantErr %v", err, tt.wantErr)
				return
			}
			if !tt.wantErr && got != tt.want {
				t.Errorf("BuildResourceFieldSelector() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestValidateEventType(t *testing.T) {
	tests := []struct {
		name      string
		eventType string
		wantErr   bool
	}{
		{"empty type", "", false},
		{"normal type", EventTypeNormal, false},
		{"warning type", EventTypeWarning, false},
		{"invalid type", "Invalid", true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateEventType(tt.eventType)
			if (err != nil) != tt.wantErr {
				t.Errorf("ValidateEventType() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestClientSideEventFilter_ShouldIncludeEvent(t *testing.T) {
	now := time.Now()
	past := now.Add(-1 * time.Hour)
	future := now.Add(1 * time.Hour)

	tests := []struct {
		name   string
		filter *ClientSideEventFilter
		event  *corev1.Event
		want   bool
	}{
		{
			name:   "no filter - include all",
			filter: &ClientSideEventFilter{},
			event: &corev1.Event{
				Reason: "Started",
				InvolvedObject: corev1.ObjectReference{
					Kind: "Pod",
					Name: "test-pod",
				},
			},
			want: true,
		},
		{
			name: "reason filter - match",
			filter: &ClientSideEventFilter{
				Reasons: map[string]bool{"Started": true},
			},
			event: &corev1.Event{
				Reason: "Started",
			},
			want: true,
		},
		{
			name: "reason filter - no match",
			filter: &ClientSideEventFilter{
				Reasons: map[string]bool{"Started": true},
			},
			event: &corev1.Event{
				Reason: "Failed",
			},
			want: false,
		},
		{
			name: "kind filter - match",
			filter: &ClientSideEventFilter{
				Kinds: map[string]bool{"Pod": true},
			},
			event: &corev1.Event{
				InvolvedObject: corev1.ObjectReference{
					Kind: "Pod",
				},
			},
			want: true,
		},
		{
			name: "kind filter - no match",
			filter: &ClientSideEventFilter{
				Kinds: map[string]bool{"Pod": true},
			},
			event: &corev1.Event{
				InvolvedObject: corev1.ObjectReference{
					Kind: "Service",
				},
			},
			want: false,
		},
		{
			name: "exclude kinds - excluded",
			filter: &ClientSideEventFilter{
				ExcludeKinds: map[string]bool{"Lease": true},
			},
			event: &corev1.Event{
				InvolvedObject: corev1.ObjectReference{
					Kind: "Lease",
				},
			},
			want: false,
		},
		{
			name: "resource names filter - match",
			filter: &ClientSideEventFilter{
				ResourceNames: map[string]bool{"test-pod": true},
			},
			event: &corev1.Event{
				InvolvedObject: corev1.ObjectReference{
					Name: "test-pod",
				},
			},
			want: true,
		},
		{
			name: "time filter - within range",
			filter: &ClientSideEventFilter{
				SinceTime: &past,
				UntilTime: &future,
			},
			event: &corev1.Event{
				LastTimestamp: metav1.NewTime(now),
			},
			want: true,
		},
		{
			name: "time filter - before range",
			filter: &ClientSideEventFilter{
				SinceTime: &now,
			},
			event: &corev1.Event{
				LastTimestamp: metav1.NewTime(past),
			},
			want: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.filter.ShouldIncludeEvent(tt.event); got != tt.want {
				t.Errorf("ShouldIncludeEvent() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestValidateResourceEventsRequest(t *testing.T) {
	tests := []struct {
		name    string
		req     *scoutv1.ResourceEventsRequest
		wantErr bool
	}{
		{
			name: "valid namespace-scoped",
			req: &scoutv1.ResourceEventsRequest{
				ClusterId: "test-cluster",
				Namespace: "default",
				Kind:      "Pod",
			},
			wantErr: false,
		},
		{
			name: "valid cluster-scoped",
			req: &scoutv1.ResourceEventsRequest{
				ClusterId: "test-cluster",
				Namespace: "",
				Kind:      "Node",
			},
			wantErr: false,
		},
		{
			name: "missing cluster_id",
			req: &scoutv1.ResourceEventsRequest{
				Namespace: "default",
				Kind:      "Pod",
			},
			wantErr: true,
		},
		{
			name: "missing kind",
			req: &scoutv1.ResourceEventsRequest{
				ClusterId: "test-cluster",
				Namespace: "default",
			},
			wantErr: true,
		},
		{
			name: "namespace-scoped without namespace",
			req: &scoutv1.ResourceEventsRequest{
				ClusterId: "test-cluster",
				Kind:      "Pod",
			},
			wantErr: true,
		},
		{
			name: "cluster-scoped with namespace",
			req: &scoutv1.ResourceEventsRequest{
				ClusterId: "test-cluster",
				Namespace: "default",
				Kind:      "Node",
			},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateResourceEventsRequest(tt.req)
			if (err != nil) != tt.wantErr {
				t.Errorf("ValidateResourceEventsRequest() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestValidateControllerEventsRequest(t *testing.T) {
	tests := []struct {
		name    string
		req     *scoutv1.ControllerEventsRequest
		wantErr bool
	}{
		{
			name: "valid deployment request",
			req: &scoutv1.ControllerEventsRequest{
				ClusterId:         "test-cluster",
				Namespace:         "default",
				ControllerKind:    "Deployment",
				ControllerName:    "nginx",
				IncludeController: true,
			},
			wantErr: false,
		},
		{
			name: "valid with pods only",
			req: &scoutv1.ControllerEventsRequest{
				ClusterId:      "test-cluster",
				Namespace:      "default",
				ControllerKind: "StatefulSet",
				ControllerName: "postgres",
				IncludePods:    true,
			},
			wantErr: false,
		},
		{
			name: "missing cluster_id",
			req: &scoutv1.ControllerEventsRequest{
				Namespace:      "default",
				ControllerKind: "Deployment",
				ControllerName: "nginx",
			},
			wantErr: true,
		},
		{
			name: "unsupported controller kind",
			req: &scoutv1.ControllerEventsRequest{
				ClusterId:         "test-cluster",
				Namespace:         "default",
				ControllerKind:    "InvalidKind",
				ControllerName:    "test",
				IncludeController: true,
			},
			wantErr: true,
		},
		{
			name: "both includes false",
			req: &scoutv1.ControllerEventsRequest{
				ClusterId:         "test-cluster",
				Namespace:         "default",
				ControllerKind:    "Deployment",
				ControllerName:    "nginx",
				IncludeController: false,
				IncludePods:       false,
			},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateControllerEventsRequest(tt.req)
			if (err != nil) != tt.wantErr {
				t.Errorf("ValidateControllerEventsRequest() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}
