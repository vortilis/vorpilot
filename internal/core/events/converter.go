package events

import (
	"google.golang.org/protobuf/types/known/timestamppb"
	corev1 "k8s.io/api/core/v1"

	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

// ConvertEventToProto converts a K8s Event to a protobuf EventEntry.
func ConvertEventToProto(event *corev1.Event) *scoutv1.EventEntry {
	if event == nil {
		return nil
	}

	entry := &scoutv1.EventEntry{
		Name:      event.Name,
		Namespace: event.Namespace,
		Uid:       string(event.UID),
		Type:      event.Type,
		Reason:    event.Reason,
		Message:   event.Message,
		Count:     event.Count,
	}

	// Timestamps
	// EventTime is preferred (v1.Event.EventTime)
	if !event.EventTime.IsZero() {
		entry.EventTime = timestamppb.New(event.EventTime.Time)
	} else if !event.LastTimestamp.IsZero() {
		entry.EventTime = timestamppb.New(event.LastTimestamp.Time)
	} else if !event.FirstTimestamp.IsZero() {
		entry.EventTime = timestamppb.New(event.FirstTimestamp.Time)
	}

	if !event.FirstTimestamp.IsZero() {
		entry.FirstTimestamp = timestamppb.New(event.FirstTimestamp.Time)
	}

	if !event.LastTimestamp.IsZero() {
		entry.LastTimestamp = timestamppb.New(event.LastTimestamp.Time)
	}

	// Source
	if event.Source.Component != "" || event.Source.Host != "" {
		entry.Source = &scoutv1.EventSource{
			Component: event.Source.Component,
			Host:      event.Source.Host,
		}
	}

	// InvolvedObject
	entry.InvolvedObject = convertObjectReferenceToProto(&event.InvolvedObject)

	// Related (optional)
	if event.Related != nil {
		entry.Related = convertObjectReferenceToProto(event.Related)
	}

	// Reporting
	entry.ReportingComponent = event.ReportingController
	if event.ReportingInstance != "" {
		entry.ReportingInstance = event.ReportingInstance
	}

	// Action (optional)
	if event.Action != "" {
		entry.Action = event.Action
	}

	return entry
}

// convertObjectReferenceToProto converts a K8s ObjectReference to a protobuf InvolvedObject.
func convertObjectReferenceToProto(ref *corev1.ObjectReference) *scoutv1.InvolvedObject {
	if ref == nil {
		return nil
	}

	return &scoutv1.InvolvedObject{
		Kind:            ref.Kind,
		Name:            ref.Name,
		Namespace:       ref.Namespace,
		Uid:             string(ref.UID),
		ApiVersion:      ref.APIVersion,
		ResourceVersion: ref.ResourceVersion,
		FieldPath:       ref.FieldPath,
	}
}
