// Package subscription provides an advanced resource filtering system.
package subscription

import (
	"fmt"
	"reflect"
	"strconv"
	"strings"

	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/selection"

	"vortilis.com/vorpilot/internal/kubernetes/informer"
	"vortilis.com/vorpilot/internal/observability/perf"
)

// ResourceFilters is the structure for advanced resource filtering.
type ResourceFilters struct {
	LabelSelector   string `json:"label_selector,omitempty"`
	FieldSelector   string `json:"field_selector,omitempty"`
	Namespace       string `json:"namespace,omitempty"`
	ResourceVersion string `json:"resource_version,omitempty"`

	// Parsed selectors, kept for performance
	parsedLabelSelector labels.Selector
	parsedFieldRules    []FieldRule

	// resource labels the decodes the filters make; set by
	// Subscribe, "" for filters built elsewhere.
	resource string
}

// FieldRule is a filtering rule on one field.
type FieldRule struct {
	Field    string
	Operator string // =, !=, ==, in, notin
	Value    string
	Values   []string // for the in/notin operators
}

// FieldOperator defines the operator types of a field selector.
type FieldOperator string

const (
	FieldEquals    FieldOperator = "="
	FieldNotEquals FieldOperator = "!="
	FieldEqualsEq  FieldOperator = "=="
	FieldIn        FieldOperator = "in"
	FieldNotIn     FieldOperator = "notin"
)

// NewResourceFilters creates a ResourceFilters and parses its selectors.
func NewResourceFilters(labelSelector, fieldSelector, namespace, resourceVersion string) (*ResourceFilters, error) {
	rf := &ResourceFilters{
		LabelSelector:   labelSelector,
		FieldSelector:   fieldSelector,
		Namespace:       namespace,
		ResourceVersion: resourceVersion,
	}

	// Parse the label selector
	if labelSelector != "" {
		parsedLabels, err := labels.Parse(labelSelector)
		if err != nil {
			return nil, fmt.Errorf("invalid label selector '%s': %w", labelSelector, err)
		}
		rf.parsedLabelSelector = parsedLabels
	} else {
		rf.parsedLabelSelector = labels.Everything()
	}

	// Parse the field selector
	if fieldSelector != "" {
		rules, err := parseFieldSelector(fieldSelector)
		if err != nil {
			return nil, fmt.Errorf("invalid field selector '%s': %w", fieldSelector, err)
		}
		rf.parsedFieldRules = rules
	}

	return rf, nil
}

// IsEmpty reports filters that match everything: a subscription keeps nil
// instead, so the bulk sync takes identities from the snapshot without
// decoding.
func (rf *ResourceFilters) IsEmpty() bool {
	return rf.LabelSelector == "" && rf.FieldSelector == "" &&
		rf.Namespace == "" && rf.ResourceVersion == ""
}

// NeedsObject reports filters that read the object itself: a label selector,
// or a field selector on anything but metadata.name / metadata.namespace (a
// detail page's selector). The others are decided from metadata by
// MatchesMeta. The string decides for labels, not parsedLabelSelector: an
// empty selector parses to labels.Everything().
func (rf *ResourceFilters) NeedsObject() bool {
	if rf.LabelSelector != "" {
		return true
	}
	for _, rule := range rf.parsedFieldRules {
		if rule.Field != "metadata.name" && rule.Field != "metadata.namespace" {
			return true
		}
	}
	return false
}

// MatchesMeta applies the namespace and resourceVersion filters, and field
// rules on metadata.name / metadata.namespace, to an object's metadata — the
// same decisions as MatchesEvent makes on the object. Only meaningful when
// !NeedsObject.
func (rf *ResourceFilters) MatchesMeta(namespace, name, resourceVersion string) bool {
	if rf.Namespace != "" && namespace != rf.Namespace {
		return false
	}
	if rf.ResourceVersion != "" && resourceVersion != "" && resourceVersion < rf.ResourceVersion {
		return false
	}
	if len(rf.parsedFieldRules) == 0 {
		return true
	}
	metadataOnly := map[string]any{"metadata": map[string]any{"namespace": namespace, "name": name}}
	for _, rule := range rf.parsedFieldRules {
		if !rf.evaluateFieldRule(metadataOnly, rule) {
			return false
		}
	}
	return true
}

// MatchesEvent reports whether the event matches the filters.
func (rf *ResourceFilters) MatchesEvent(event ResourceEvent) bool {
	if event.Object == nil {
		// BULK_SYNC_START/END events carry no object
		return true
	}

	// Check the namespace filter
	if !rf.matchesNamespace(event.Object) {
		return false
	}

	// Check the label selector
	if !rf.matchesLabelSelector(event.Object) {
		return false
	}

	// Check the field selector
	if !rf.matchesFieldSelector(event.Object) {
		return false
	}

	// Check the resource version (an optimization)
	if !rf.matchesResourceVersion(event.Object) {
		return false
	}

	return true
}

// matchesNamespace reports whether the namespace matches the filter.
func (rf *ResourceFilters) matchesNamespace(obj any) bool {
	if rf.Namespace == "" {
		// An empty namespace means all namespaces or cluster-scoped resources
		return true
	}

	objNamespace := getObjectNamespace(obj)

	// The namespace of a cluster-scoped resource must be empty
	if objNamespace == "" && rf.Namespace != "" {
		return false
	}

	return objNamespace == rf.Namespace
}

// matchesLabelSelector reports whether the labels match the filter's label selector.
func (rf *ResourceFilters) matchesLabelSelector(obj any) bool {
	if rf.parsedLabelSelector == nil {
		return true
	}

	objLabels := getObjectLabels(obj)
	if objLabels == nil {
		objLabels = make(map[string]string)
	}

	labelSet := labels.Set(objLabels)
	return rf.parsedLabelSelector.Matches(labelSet)
}

// matchesFieldSelector reports whether the object matches the filter's field selector.
func (rf *ResourceFilters) matchesFieldSelector(obj any) bool {
	if len(rf.parsedFieldRules) == 0 {
		return true
	}

	for _, rule := range rf.parsedFieldRules {
		if !rf.evaluateFieldRule(obj, rule) {
			return false
		}
	}

	return true
}

// matchesResourceVersion reports whether the resource version matches the filter.
func (rf *ResourceFilters) matchesResourceVersion(obj any) bool {
	if rf.ResourceVersion == "" {
		return true
	}

	objResourceVersion := getObjectResourceVersion(obj)
	if objResourceVersion == "" {
		return true // No resource version on the object: skip the check
	}

	// Plain resource version comparison (could be extended to ranges)
	return objResourceVersion >= rf.ResourceVersion
}

// evaluateFieldRule reports whether the object matches a field selector rule.
func (rf *ResourceFilters) evaluateFieldRule(obj any, rule FieldRule) bool {
	// Paths with [] — multi-value check (filters_array.go)
	if strings.Contains(rule.Field, "[]") {
		return rf.evaluateArrayFieldRule(obj, rule)
	}

	// Scalar path — unchanged
	fieldValue := getObjectFieldValue(obj, rule.Field)

	switch FieldOperator(rule.Operator) {
	case FieldEquals, FieldEqualsEq:
		return fieldValue == rule.Value
	case FieldNotEquals:
		return fieldValue != rule.Value
	case FieldIn:
		return stringInSlice(fieldValue, rule.Values)
	case FieldNotIn:
		return !stringInSlice(fieldValue, rule.Values)
	default:
		// Unknown operator — treated as false
		return false
	}
}

// parseFieldSelector parses a field selector string into rules.
func parseFieldSelector(fieldSelector string) ([]FieldRule, error) {
	var rules []FieldRule

	// Split on commas, taking brackets into account
	parts := smartSplitFieldSelector(fieldSelector)
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}

		rule, err := parseFieldRule(part)
		if err != nil {
			return nil, fmt.Errorf("invalid field rule '%s': %w", part, err)
		}
		rules = append(rules, rule)
	}

	return rules, nil
}

// smartSplitFieldSelector splits a field selector on commas, ignoring commas inside brackets.
func smartSplitFieldSelector(fieldSelector string) []string {
	var parts []string
	var current strings.Builder
	parenDepth := 0

	for _, r := range fieldSelector {
		switch r {
		case '(':
			parenDepth++
			current.WriteRune(r)
		case ')':
			parenDepth--
			current.WriteRune(r)
		case ',':
			if parenDepth == 0 {
				// Comma outside brackets — split here
				parts = append(parts, current.String())
				current.Reset()
			} else {
				// Comma inside brackets — append to the current part
				current.WriteRune(r)
			}
		default:
			current.WriteRune(r)
		}
	}

	// Add the last part
	if current.Len() > 0 {
		parts = append(parts, current.String())
	}

	return parts
}

// parseFieldRule parses one field selector rule.
func parseFieldRule(ruleStr string) (FieldRule, error) {
	rule := FieldRule{}

	// Special handling of the in/notin operators, with brackets
	if strings.Contains(ruleStr, " in (") {
		return parseInNotInRule(ruleStr, "in")
	}
	if strings.Contains(ruleStr, " notin (") {
		return parseInNotInRule(ruleStr, "notin")
	}

	// Look for the plain operators in priority order
	operators := []string{"!=", "==", "="}

	for _, op := range operators {
		if idx := strings.Index(ruleStr, op); idx != -1 {
			rule.Field = strings.TrimSpace(ruleStr[:idx])
			rule.Operator = op
			rule.Value = strings.TrimSpace(ruleStr[idx+len(op):])

			if rule.Field == "" {
				return rule, fmt.Errorf("empty field name")
			}

			return rule, nil
		}
	}

	return rule, fmt.Errorf("no valid operator found in rule")
}

// parseInNotInRule parses rules with the in/notin operators.
func parseInNotInRule(ruleStr, operator string) (FieldRule, error) {
	rule := FieldRule{}

	pattern := " " + operator + " ("
	idx := strings.Index(ruleStr, pattern)
	if idx == -1 {
		return rule, fmt.Errorf("invalid %s operator format", operator)
	}

	rule.Field = strings.TrimSpace(ruleStr[:idx])
	rule.Operator = operator

	// Find the closing bracket
	startIdx := idx + len(pattern)
	endIdx := strings.Index(ruleStr[startIdx:], ")")
	if endIdx == -1 {
		return rule, fmt.Errorf("missing closing parenthesis for %s operator", operator)
	}

	valueStr := ruleStr[startIdx : startIdx+endIdx]
	values, err := parseInValues("(" + valueStr + ")")
	if err != nil {
		return rule, fmt.Errorf("invalid %s values: %w", operator, err)
	}

	rule.Values = values
	if len(values) > 0 {
		rule.Value = values[0] // For compatibility
	}

	if rule.Field == "" {
		return rule, fmt.Errorf("empty field name")
	}

	return rule, nil
}

// parseInValues parses the values of the in/notin operators.
func parseInValues(valueStr string) ([]string, error) {
	// Expected format: (value1,value2,value3)
	valueStr = strings.TrimSpace(valueStr)
	if !strings.HasPrefix(valueStr, "(") || !strings.HasSuffix(valueStr, ")") {
		return nil, fmt.Errorf("values must be enclosed in parentheses")
	}

	// Strip the brackets
	valueStr = valueStr[1 : len(valueStr)-1]

	var values []string
	if valueStr != "" {
		parts := strings.Split(valueStr, ",")
		for _, part := range parts {
			values = append(values, strings.TrimSpace(part))
		}
	}

	return values, nil
}

// getObjectNamespace extracts the namespace from a Kubernetes object.
func getObjectNamespace(obj any) string {
	if obj == nil {
		return ""
	}

	// Handle *unstructured.Unstructured
	if unstruct, ok := obj.(*unstructured.Unstructured); ok {
		return unstruct.GetNamespace()
	}

	namespace, _ := objectMetadata(obj)["namespace"].(string)
	return namespace
}

// getObjectLabels extracts the labels from a Kubernetes object.
func getObjectLabels(obj any) map[string]string {
	if obj == nil {
		return nil
	}

	// Handle *unstructured.Unstructured
	if unstruct, ok := obj.(*unstructured.Unstructured); ok {
		return unstruct.GetLabels()
	}

	labels, ok := objectMetadata(obj)["labels"].(map[string]any)
	if !ok {
		return nil
	}
	result := make(map[string]string)
	for key, value := range labels {
		if text, ok := value.(string); ok {
			result[key] = text
		}
	}
	return result
}

// getObjectResourceVersion extracts the resourceVersion from a Kubernetes object.
func getObjectResourceVersion(obj any) string {
	if obj == nil {
		return ""
	}

	// Handle *unstructured.Unstructured
	if unstruct, ok := obj.(*unstructured.Unstructured); ok {
		return unstruct.GetResourceVersion()
	}

	resourceVersion, _ := objectMetadata(obj)["resourceVersion"].(string)
	return resourceVersion
}

func objectMetadata(obj any) map[string]any {
	object, ok := obj.(map[string]any)
	if !ok {
		return nil
	}
	metadata, _ := object["metadata"].(map[string]any)
	return metadata
}

// getObjectFieldValue extracts a field value from a Kubernetes object by path.
func getObjectFieldValue(obj any, fieldPath string) string {
	if obj == nil {
		return ""
	}

	// Split the field path (for example "metadata.name" or "spec.replicas")
	pathParts := strings.Split(fieldPath, ".")

	current := obj

	for _, part := range pathParts {
		if unstruct, ok := current.(*unstructured.Unstructured); ok {
			current = unstruct.Object
		}
		value, exists := scalarField(current, part)
		if !exists {
			return ""
		}
		current = value
	}

	// Convert the final value to a string
	return convertToString(current)
}

// getFieldValueByReflection reads a field value through reflection.
func getFieldValueByReflection(obj any, fieldName string) any {
	if obj == nil {
		return ""
	}

	rv := reflect.ValueOf(obj)
	if rv.Kind() == reflect.Pointer {
		rv = rv.Elem()
	}

	if rv.Kind() != reflect.Struct {
		return ""
	}

	// Find the field by name (case-insensitive)
	rt := rv.Type()
	for i := 0; i < rt.NumField(); i++ {
		field := rt.Field(i)
		if strings.EqualFold(field.Name, fieldName) {
			fieldValue := rv.Field(i)
			if fieldValue.CanInterface() {
				return fieldValue.Interface()
			}
		}
	}

	return ""
}

// convertToString converts any value to a string.
func convertToString(value any) string {
	if value == nil {
		return ""
	}

	switch v := value.(type) {
	case string:
		return v
	case int, int32, int64:
		return fmt.Sprintf("%d", v)
	case float32, float64:
		return fmt.Sprintf("%f", v)
	case bool:
		return strconv.FormatBool(v)
	default:
		return fmt.Sprintf("%v", v)
	}
}

// stringInSlice reports whether the slice contains the string.
func stringInSlice(str string, slice []string) bool {
	for _, s := range slice {
		if s == str {
			return true
		}
	}
	return false
}

// ValidateLabelSelector checks that a label selector is valid.
func ValidateLabelSelector(selector string) error {
	if selector == "" {
		return nil
	}
	_, err := labels.Parse(selector)
	return err
}

// ValidateFieldSelector checks that a field selector is valid.
func ValidateFieldSelector(selector string) error {
	if selector == "" {
		return nil
	}
	_, err := parseFieldSelector(selector)
	return err
}

// ParseRequirements extracts the requirements of a label selector for analysis.
func ParseRequirements(labelSelector string) ([]labels.Requirement, error) {
	if labelSelector == "" {
		return nil, nil
	}

	selector, err := labels.Parse(labelSelector)
	if err != nil {
		return nil, err
	}

	// Convert to a slice of requirements for analysis
	requirements, selectable := selector.Requirements()
	if !selectable {
		return nil, fmt.Errorf("label selector is not selectable")
	}

	return requirements, nil
}

// BuildLabelSelector creates a label selector from requirements.
func BuildLabelSelector(requirements []labels.Requirement) labels.Selector {
	selector := labels.NewSelector()
	for _, req := range requirements {
		selector = selector.Add(req)
	}
	return selector
}

// CreateRequirement creates a new label selector requirement.
func CreateRequirement(key string, operator selection.Operator, values []string) (*labels.Requirement, error) {
	return labels.NewRequirement(key, operator, values)
}

// FilterExpressionBuilder helps build complex filter expressions.
type FilterExpressionBuilder struct {
	labelRequirements []labels.Requirement
	fieldRules        []FieldRule
	namespace         string
}

// NewFilterExpressionBuilder creates a new filter expression builder.
func NewFilterExpressionBuilder() *FilterExpressionBuilder {
	return &FilterExpressionBuilder{
		labelRequirements: make([]labels.Requirement, 0),
		fieldRules:        make([]FieldRule, 0),
	}
}

// AddLabelRequirement adds a requirement to the label selector.
func (b *FilterExpressionBuilder) AddLabelRequirement(key string, operator selection.Operator, values []string) error {
	req, err := CreateRequirement(key, operator, values)
	if err != nil {
		return err
	}
	b.labelRequirements = append(b.labelRequirements, *req)
	return nil
}

// AddFieldRule adds a field selector rule.
func (b *FilterExpressionBuilder) AddFieldRule(field, operator, value string, values []string) {
	rule := FieldRule{
		Field:    field,
		Operator: operator,
		Value:    value,
		Values:   values,
	}
	b.fieldRules = append(b.fieldRules, rule)
}

// SetNamespace sets the namespace filter.
func (b *FilterExpressionBuilder) SetNamespace(namespace string) {
	b.namespace = namespace
}

// Build creates ResourceFilters from the built expressions.
func (b *FilterExpressionBuilder) Build() (*ResourceFilters, error) {
	// Build the label selector
	var labelSelectorStr string
	if len(b.labelRequirements) > 0 {
		selector := BuildLabelSelector(b.labelRequirements)
		labelSelectorStr = selector.String()
	}

	// Build the field selector
	var fieldSelectorStr string
	if len(b.fieldRules) > 0 {
		parts := make([]string, len(b.fieldRules))
		for i, rule := range b.fieldRules {
			if rule.Operator == "in" || rule.Operator == "notin" {
				valuesStr := "(" + strings.Join(rule.Values, ",") + ")"
				parts[i] = fmt.Sprintf("%s %s %s", rule.Field, rule.Operator, valuesStr)
			} else {
				parts[i] = fmt.Sprintf("%s%s%s", rule.Field, rule.Operator, rule.Value)
			}
		}
		fieldSelectorStr = strings.Join(parts, ",")
	}

	return NewResourceFilters(labelSelectorStr, fieldSelectorStr, b.namespace, "")
}

// Common field paths, for convenience
const (
	FieldPathMetadataName            = "metadata.name"
	FieldPathMetadataNamespace       = "metadata.namespace"
	FieldPathMetadataResourceVersion = "metadata.resourceVersion"
	FieldPathMetadataUID             = "metadata.uid"
	FieldPathSpecReplicas            = "spec.replicas"
	FieldPathStatusPhase             = "status.phase"
	FieldPathStatusPodIP             = "status.podIP"
	FieldPathSpecServiceAccountName  = "spec.serviceAccountName"
	FieldPathSpecNodeName            = "spec.nodeName"

	// Array traversal field paths (use the [] syntax to traverse arrays)
	FieldPathOwnerReferencesName = "metadata.ownerReferences[].name"
	FieldPathOwnerReferencesKind = "metadata.ownerReferences[].kind"
)

// Common label keys, for convenience
const (
	LabelApp         = "app"
	LabelVersion     = "version"
	LabelComponent   = "component"
	LabelPartOf      = "app.kubernetes.io/part-of"
	LabelManagedBy   = "app.kubernetes.io/managed-by"
	LabelName        = "app.kubernetes.io/name"
	LabelInstance    = "app.kubernetes.io/instance"
	LabelEnvironment = "environment"
)

// MatchOldNew computes filter result for "before" and "after" of an event.
//
// For ADDED/DELETED/MODIFIED events, "before" is derived from sentObjects
// presence via the proxy invariant: if we previously sent the object to the
// client, it must have matched the filter at the time of sending. We do NOT
// re-evaluate the filter against event.OldObject because:
//   - For non-MODIFIED events OldObject is nil/empty.
//   - Even for MODIFIED, OldObject may be missing (TombstoneObject path,
//     informer cache eviction) so wasSent is a safer source of truth.
//
// "now" is computed by re-evaluating the filter against event.Object.
//
// Used for predicate-leg synthesis, exclusively by
// SubscriptionManager.applyMatchTransition in filter_transition.go.
func (rf *ResourceFilters) MatchOldNew(event ResourceEvent, wasSent bool) (matchedBefore, matchesNow bool) {
	matchesNow = rf.matchesEventObject(event)
	matchedBefore = wasSent
	return
}

// matchesEventObject is MatchesEvent for an event that may carry a stored
// compact object, which MatchesEvent must never see: its readers
// know only Unstructured and would take it for an object without namespace or
// labels. Metadata decides without decoding when the filters allow it; else
// the object is decoded for the check and let go.
func (rf *ResourceFilters) matchesEventObject(event ResourceEvent) bool {
	if !informer.IsStored(event.Object) {
		return rf.MatchesEvent(event)
	}
	if !rf.NeedsObject() {
		accessor, err := meta.Accessor(event.Object)
		return err == nil && rf.MatchesMeta(accessor.GetNamespace(), accessor.GetName(), accessor.GetResourceVersion())
	}
	perf.EventObjectCopies.WithLabelValues(rf.resource, perf.CopyConsumerSubscription, perf.CopyStageFilter).Inc()
	decoded := informer.Decoded(event.Object)
	if decoded == nil {
		return false
	}
	event.Object = decoded
	return rf.MatchesEvent(event)
}
