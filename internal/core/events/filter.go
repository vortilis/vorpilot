package events

import (
	"fmt"
	"regexp"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"

	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

// BuildResourceFieldSelector builds a K8s fieldSelector for ResourceEventsRequest.
// It filters server-side through the involvedObject fields.
func BuildResourceFieldSelector(req *scoutv1.ResourceEventsRequest) (string, error) {
	if req.Kind == "" {
		return "", fmt.Errorf("kind is required")
	}

	var selectors []string

	// involvedObject.kind
	selectors = append(selectors, fmt.Sprintf("involvedObject.kind=%s", req.Kind))

	// involvedObject.name (optional)
	if req.Name != "" {
		selectors = append(selectors, fmt.Sprintf("involvedObject.name=%s", req.Name))
	}

	// involvedObject.uid (optional)
	if req.Uid != "" {
		selectors = append(selectors, fmt.Sprintf("involvedObject.uid=%s", req.Uid))
	}

	// type (optional, server-side)
	if req.Type != "" {
		if err := ValidateEventType(req.Type); err != nil {
			return "", err
		}
		selectors = append(selectors, fmt.Sprintf("type=%s", req.Type))
	}

	return strings.Join(selectors, ","), nil
}

// BuildControllerFieldSelector builds a fieldSelector for controller events.
func BuildControllerFieldSelector(controllerKind, controllerName string, eventType string) (string, error) {
	if controllerKind == "" {
		return "", fmt.Errorf("controller_kind is required")
	}
	if controllerName == "" {
		return "", fmt.Errorf("controller_name is required")
	}

	if !IsSupportedControllerKind(controllerKind) {
		return "", fmt.Errorf("unsupported controller kind %q", controllerKind)
	}

	var selectors []string

	// involvedObject of the controller
	selectors = append(selectors, fmt.Sprintf("involvedObject.kind=%s", controllerKind))
	selectors = append(selectors, fmt.Sprintf("involvedObject.name=%s", controllerName))

	// type (optional)
	if eventType != "" {
		if err := ValidateEventType(eventType); err != nil {
			return "", err
		}
		selectors = append(selectors, fmt.Sprintf("type=%s", eventType))
	}

	return strings.Join(selectors, ","), nil
}

// BuildPodFieldSelector builds a fieldSelector for pod events.
func BuildPodFieldSelector(podName string, eventType string) (string, error) {
	if podName == "" {
		return "", fmt.Errorf("pod_name is required")
	}

	var selectors []string

	selectors = append(selectors, "involvedObject.kind=Pod")
	selectors = append(selectors, fmt.Sprintf("involvedObject.name=%s", podName))

	if eventType != "" {
		if err := ValidateEventType(eventType); err != nil {
			return "", err
		}
		selectors = append(selectors, fmt.Sprintf("type=%s", eventType))
	}

	return strings.Join(selectors, ","), nil
}

// BuildNamespaceFieldSelector builds a fieldSelector for NamespaceEventsRequest.
// It supports only the type filter (server-side); the rest is client-side.
func BuildNamespaceFieldSelector(filter *scoutv1.NamespaceEventFilter) (string, error) {
	if filter == nil {
		return "", nil // no filter = all events
	}

	var selectors []string

	// Only type is supported server-side
	if filter.Type != "" {
		if err := ValidateEventType(filter.Type); err != nil {
			return "", err
		}
		selectors = append(selectors, fmt.Sprintf("type=%s", filter.Type))
	}

	// kinds, reasons, exclude_kinds, resource_names - client-side filtering
	// are not added to the fieldSelector

	return strings.Join(selectors, ","), nil
}

// ClientSideEventFilter holds the client-side event filters.
type ClientSideEventFilter struct {
	Reasons       map[string]bool
	Kinds         map[string]bool
	ExcludeKinds  map[string]bool
	ResourceNames map[string]bool
	SinceTime     *time.Time
	UntilTime     *time.Time
}

// NewClientSideFilter creates a client-side filter from a NamespaceEventFilter.
func NewClientSideFilter(filter *scoutv1.NamespaceEventFilter, since, until *time.Time) *ClientSideEventFilter {
	f := &ClientSideEventFilter{
		SinceTime: since,
		UntilTime: until,
	}

	if filter == nil {
		return f
	}

	// Reasons
	if len(filter.Reasons) > 0 {
		f.Reasons = make(map[string]bool, len(filter.Reasons))
		for _, r := range filter.Reasons {
			f.Reasons[r] = true
		}
	}

	// Kinds
	if len(filter.Kinds) > 0 {
		f.Kinds = make(map[string]bool, len(filter.Kinds))
		for _, k := range filter.Kinds {
			f.Kinds[k] = true
		}
	}

	// ExcludeKinds
	if len(filter.ExcludeKinds) > 0 {
		f.ExcludeKinds = make(map[string]bool, len(filter.ExcludeKinds))
		for _, k := range filter.ExcludeKinds {
			f.ExcludeKinds[k] = true
		}
	}

	// ResourceNames
	if len(filter.ResourceNames) > 0 {
		f.ResourceNames = make(map[string]bool, len(filter.ResourceNames))
		for _, n := range filter.ResourceNames {
			f.ResourceNames[n] = true
		}
	}

	return f
}

// NewClientSideFilterForReasons creates a filter for reasons only.
func NewClientSideFilterForReasons(reasons []string, since, until *time.Time) *ClientSideEventFilter {
	f := &ClientSideEventFilter{
		SinceTime: since,
		UntilTime: until,
	}

	if len(reasons) > 0 {
		f.Reasons = make(map[string]bool, len(reasons))
		for _, r := range reasons {
			f.Reasons[r] = true
		}
	}

	return f
}

// ShouldIncludeEvent reports whether the event passes the client-side filters.
func (f *ClientSideEventFilter) ShouldIncludeEvent(event *corev1.Event) bool {
	if event == nil {
		return false
	}

	if !f.includesEventTime(event) {
		return false
	}

	// Check Reason
	if len(f.Reasons) > 0 {
		if !f.Reasons[event.Reason] {
			return false
		}
	}

	// Check Kind
	if len(f.Kinds) > 0 {
		if !f.Kinds[event.InvolvedObject.Kind] {
			return false
		}
	}

	// Check ExcludeKinds
	if len(f.ExcludeKinds) > 0 {
		if f.ExcludeKinds[event.InvolvedObject.Kind] {
			return false
		}
	}

	// Check ResourceNames
	if len(f.ResourceNames) > 0 {
		if !f.ResourceNames[event.InvolvedObject.Name] {
			return false
		}
	}

	return true
}

func (f *ClientSideEventFilter) includesEventTime(event *corev1.Event) bool {
	if f.SinceTime == nil && f.UntilTime == nil {
		return true
	}
	eventTime := GetEventTimestamp(event)
	if eventTime == nil {
		return true
	}
	if f.SinceTime != nil && eventTime.Time.Before(*f.SinceTime) {
		return false
	}
	return f.UntilTime == nil || !eventTime.After(*f.UntilTime)
}

// ValidateResourceEventsRequest validates a ResourceEventsRequest.
func ValidateResourceEventsRequest(req *scoutv1.ResourceEventsRequest) error {
	if req.ClusterId == "" {
		return fmt.Errorf("cluster_id is required")
	}
	if req.Kind == "" {
		return fmt.Errorf("kind is required")
	}

	// Check the namespace for namespace-scoped resources
	if !IsClusterScoped(req.Kind) && req.Namespace == "" {
		return fmt.Errorf("namespace is required for namespace-scoped resource %q", req.Kind)
	}

	// Cluster-scoped resources must not have a namespace
	if IsClusterScoped(req.Kind) && req.Namespace != "" {
		return fmt.Errorf("namespace must be empty for cluster-scoped resource %q", req.Kind)
	}

	if err := ValidateEventType(req.Type); err != nil {
		return err
	}

	return nil
}

// ValidateControllerEventsRequest validates a ControllerEventsRequest.
func ValidateControllerEventsRequest(req *scoutv1.ControllerEventsRequest) error {
	if req.ClusterId == "" {
		return fmt.Errorf("cluster_id is required")
	}
	if req.Namespace == "" {
		return fmt.Errorf("namespace is required")
	}
	if req.ControllerKind == "" {
		return fmt.Errorf("controller_kind is required")
	}
	if req.ControllerName == "" {
		return fmt.Errorf("controller_name is required")
	}

	if !IsSupportedControllerKind(req.ControllerKind) {
		return fmt.Errorf("unsupported controller kind %q: must be one of Deployment, StatefulSet, DaemonSet, ReplicaSet, Job, CronJob",
			req.ControllerKind)
	}

	if err := ValidateEventType(req.Type); err != nil {
		return err
	}

	// At least one aggregation option must be true
	if !req.IncludeController && !req.IncludePods {
		return fmt.Errorf("at least one of include_controller or include_pods must be true")
	}

	return nil
}

// ValidateNamespaceEventsRequest validates a NamespaceEventsRequest.
func ValidateNamespaceEventsRequest(req *scoutv1.NamespaceEventsRequest) error {
	if req.ClusterId == "" {
		return fmt.Errorf("cluster_id is required")
	}

	// If all_namespaces=true, namespace must be empty
	if req.AllNamespaces && req.Namespace != "" {
		return fmt.Errorf("namespace must be empty when all_namespaces is true")
	}

	// If all_namespaces=false, namespace is required
	if !req.AllNamespaces && req.Namespace == "" {
		return fmt.Errorf("namespace is required when all_namespaces is false")
	}

	if req.Filter != nil {
		if err := ValidateEventType(req.Filter.Type); err != nil {
			return err
		}
	}

	return nil
}

// IsRegexPattern reports whether the string is a regex pattern.
func IsRegexPattern(s string) bool {
	// Simple check for regex meta characters
	metaChars := []string{"*", "+", "?", "[", "]", "(", ")", "{", "}", "^", "$", ".", "|", "\\"}
	for _, m := range metaChars {
		if strings.Contains(s, m) {
			return true
		}
	}
	return false
}

// CompileRegexFilter compiles a regex for filtering.
func CompileRegexFilter(pattern string) (*regexp.Regexp, error) {
	if pattern == "" {
		return nil, nil
	}
	return regexp.Compile(pattern)
}
