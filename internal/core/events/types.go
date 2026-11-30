// Package events provides functionality for working with Kubernetes Events.
//
// Main components:
// - types.go: constants, types, helper functions
// - converter.go: conversion of a K8s Event → protobuf EventEntry
// - filter.go: building the K8s fieldSelector, validating filters
// - resource_watcher.go: WatchResourceEvents - events of one resource
// - controller_watcher.go: WatchControllerEvents - aggregation of controller and pod events
// - namespace_watcher.go: WatchNamespaceEvents - all namespace events, with filtering
//
// Events in Kubernetes are API objects that report changes happening in the
// cluster. Events do not inherit labels from the involvedObject; they support only
// fieldSelector filtering on a limited set of fields.
package events

import (
	"fmt"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Constants for working with Events

// EventType - K8s event types
const (
	EventTypeNormal  = "Normal"
	EventTypeWarning = "Warning"
)

// Controller kinds supported for aggregation
const (
	ControllerKindDeployment  = "Deployment"
	ControllerKindStatefulSet = "StatefulSet"
	ControllerKindDaemonSet   = "DaemonSet"
	ControllerKindReplicaSet  = "ReplicaSet"
	ControllerKindJob         = "Job"
	ControllerKindCronJob     = "CronJob"
)

// Cluster-scoped resource kinds (do not need a namespace)
var clusterScopedKinds = map[string]bool{
	"Node":                     true,
	"PersistentVolume":         true,
	"ClusterRole":              true,
	"ClusterRoleBinding":       true,
	"StorageClass":             true,
	"Namespace":                true,
	"CustomResourceDefinition": true,
}

// Controller kinds supported for aggregating pod events
var supportedControllerKinds = map[string]bool{
	ControllerKindDeployment:  true,
	ControllerKindStatefulSet: true,
	ControllerKindDaemonSet:   true,
	ControllerKindReplicaSet:  true,
	ControllerKindJob:         true,
	ControllerKindCronJob:     true,
}

// IsClusterScoped reports whether the resource is cluster-scoped.
func IsClusterScoped(kind string) bool {
	return clusterScopedKinds[kind]
}

// IsSupportedControllerKind reports whether the controller kind is supported for aggregation.
func IsSupportedControllerKind(kind string) bool {
	return supportedControllerKinds[kind]
}

// ValidateEventType checks that the event type is valid.
func ValidateEventType(eventType string) error {
	if eventType == "" {
		return nil // empty means all types
	}
	if eventType != EventTypeNormal && eventType != EventTypeWarning {
		return fmt.Errorf("invalid event type %q: must be %q, %q or empty",
			eventType, EventTypeNormal, EventTypeWarning)
	}
	return nil
}

// GetEventTimestamp returns the primary timestamp of an event.
// EventTime is preferred; if it is not set, LastTimestamp or FirstTimestamp is used.
func GetEventTimestamp(event *corev1.Event) *metav1.Time {
	// EventTime is a MicroTime and needs conversion to Time
	if !event.EventTime.IsZero() {
		t := metav1.NewTime(event.EventTime.Time)
		return &t
	}
	if !event.LastTimestamp.IsZero() {
		return &event.LastTimestamp
	}
	if !event.FirstTimestamp.IsZero() {
		return &event.FirstTimestamp
	}
	return nil
}

// EventStreamError represents an error in the event stream.
type EventStreamError struct {
	Message string
	Err     error
}

func (e *EventStreamError) Error() string {
	if e.Err != nil {
		return fmt.Sprintf("%s: %v", e.Message, e.Err)
	}
	return e.Message
}

func (e *EventStreamError) Unwrap() error {
	return e.Err
}
