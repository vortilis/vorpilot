package subscription

import (
	"strings"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/selection"
)

func TestNewResourceFilters(t *testing.T) {
	t.Run("ValidLabelSelector", func(t *testing.T) {
		filters, err := NewResourceFilters("app=test,version!=v1", "", "default", "")
		if err != nil {
			t.Fatalf("Expected no error, got: %v", err)
		}
		if filters.LabelSelector != "app=test,version!=v1" {
			t.Errorf("Expected label selector 'app=test,version!=v1', got '%s'", filters.LabelSelector)
		}
	})

	t.Run("InvalidLabelSelector", func(t *testing.T) {
		_, err := NewResourceFilters("invalid-selector-[[]", "", "default", "")
		if err == nil {
			t.Error("Expected error for invalid label selector")
		}
	})

	t.Run("ValidFieldSelector", func(t *testing.T) {
		filters, err := NewResourceFilters("", "metadata.name=test,status.phase!=Failed", "default", "")
		if err != nil {
			t.Fatalf("Expected no error, got: %v", err)
		}
		if len(filters.parsedFieldRules) != 2 {
			t.Errorf("Expected 2 field rules, got %d", len(filters.parsedFieldRules))
		}
	})

	t.Run("InvalidFieldSelector", func(t *testing.T) {
		_, err := NewResourceFilters("", "invalid field rule", "default", "")
		if err == nil {
			t.Error("Expected error for invalid field selector")
		}
	})
}

func TestResourceFilters_MatchesEvent(t *testing.T) {
	testPod := &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "v1",
			"kind":       "Pod",
			"metadata": map[string]any{
				"name":      "test-pod",
				"namespace": "default",
				"labels": map[string]any{
					"app":     "test",
					"version": "v1.0",
				},
			},
			"spec": map[string]any{
				"nodeName": "node-1",
			},
			"status": map[string]any{
				"phase": "Running",
			},
		},
	}

	event := ResourceEvent{
		Type:      "ADDED",
		Object:    testPod,
		Timestamp: time.Now(),
	}

	t.Run("MatchingLabelSelector", func(t *testing.T) {
		filters, err := NewResourceFilters("app=test", "", "", "")
		if err != nil {
			t.Fatalf("Failed to create filters: %v", err)
		}

		if !filters.MatchesEvent(event) {
			t.Error("Expected event to match label selector")
		}
	})

	t.Run("NonMatchingLabelSelector", func(t *testing.T) {
		filters, err := NewResourceFilters("app=different", "", "", "")
		if err != nil {
			t.Fatalf("Failed to create filters: %v", err)
		}

		if filters.MatchesEvent(event) {
			t.Error("Expected event not to match label selector")
		}
	})

	t.Run("MatchingFieldSelector", func(t *testing.T) {
		filters, err := NewResourceFilters("", "metadata.name=test-pod", "", "")
		if err != nil {
			t.Fatalf("Failed to create filters: %v", err)
		}

		if !filters.MatchesEvent(event) {
			t.Error("Expected event to match field selector")
		}
	})

	t.Run("NonMatchingFieldSelector", func(t *testing.T) {
		filters, err := NewResourceFilters("", "metadata.name=other-pod", "", "")
		if err != nil {
			t.Fatalf("Failed to create filters: %v", err)
		}

		if filters.MatchesEvent(event) {
			t.Error("Expected event not to match field selector")
		}
	})

	t.Run("NamespaceFiltering", func(t *testing.T) {
		filters, err := NewResourceFilters("", "", "default", "")
		if err != nil {
			t.Fatalf("Failed to create filters: %v", err)
		}

		if !filters.MatchesEvent(event) {
			t.Error("Expected event to match namespace filter")
		}

		// Test non-matching namespace
		filters, err = NewResourceFilters("", "", "production", "")
		if err != nil {
			t.Fatalf("Failed to create filters: %v", err)
		}

		if filters.MatchesEvent(event) {
			t.Error("Expected event not to match different namespace")
		}
	})

	t.Run("CombinedFilters", func(t *testing.T) {
		filters, err := NewResourceFilters("app=test", "status.phase=Running", "default", "")
		if err != nil {
			t.Fatalf("Failed to create filters: %v", err)
		}

		if !filters.MatchesEvent(event) {
			t.Error("Expected event to match combined filters")
		}
	})
}

func TestParseFieldSelector(t *testing.T) {
	t.Run("SimpleEquals", func(t *testing.T) {
		rules, err := parseFieldSelector("metadata.name=test")
		if err != nil {
			t.Fatalf("Expected no error, got: %v", err)
		}
		if len(rules) != 1 {
			t.Fatalf("Expected 1 rule, got %d", len(rules))
		}
		if rules[0].Field != "metadata.name" {
			t.Errorf("Expected field 'metadata.name', got '%s'", rules[0].Field)
		}
		if rules[0].Operator != "=" {
			t.Errorf("Expected operator '=', got '%s'", rules[0].Operator)
		}
		if rules[0].Value != "test" {
			t.Errorf("Expected value 'test', got '%s'", rules[0].Value)
		}
	})

	t.Run("NotEquals", func(t *testing.T) {
		rules, err := parseFieldSelector("status.phase!=Failed")
		if err != nil {
			t.Fatalf("Expected no error, got: %v", err)
		}
		if len(rules) != 1 {
			t.Fatalf("Expected 1 rule, got %d", len(rules))
		}
		if rules[0].Operator != "!=" {
			t.Errorf("Expected operator '!=', got '%s'", rules[0].Operator)
		}
	})

	t.Run("InOperator", func(t *testing.T) {
		rules, err := parseFieldSelector("status.phase in (Running,Pending)")
		if err != nil {
			t.Fatalf("Expected no error, got: %v", err)
		}
		if len(rules) != 1 {
			t.Fatalf("Expected 1 rule, got %d", len(rules))
		}
		if rules[0].Operator != "in" {
			t.Errorf("Expected operator 'in', got '%s'", rules[0].Operator)
		}
		if len(rules[0].Values) != 2 {
			t.Errorf("Expected 2 values, got %d", len(rules[0].Values))
		}
		if rules[0].Values[0] != "Running" || rules[0].Values[1] != "Pending" {
			t.Errorf("Expected values [Running, Pending], got %v", rules[0].Values)
		}
	})

	t.Run("MultipleRules", func(t *testing.T) {
		rules, err := parseFieldSelector("metadata.name=test,status.phase=Running")
		if err != nil {
			t.Fatalf("Expected no error, got: %v", err)
		}
		if len(rules) != 2 {
			t.Fatalf("Expected 2 rules, got %d", len(rules))
		}
	})
}

func TestGetObjectFieldValue(t *testing.T) {
	testObj := &unstructured.Unstructured{
		Object: map[string]any{
			"metadata": map[string]any{
				"name":      "test-pod",
				"namespace": "default",
			},
			"spec": map[string]any{
				"replicas": 3,
			},
			"status": map[string]any{
				"phase": "Running",
			},
		},
	}

	tests := []struct {
		name      string
		fieldPath string
		expected  string
	}{
		{"SimpleField", "metadata.name", "test-pod"},
		{"NestedField", "metadata.namespace", "default"},
		{"IntegerField", "spec.replicas", "3"},
		{"StatusField", "status.phase", "Running"},
		{"NonExistentField", "metadata.nonexistent", ""},
		{"InvalidPath", "invalid.path.deep", ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := getObjectFieldValue(testObj, tt.fieldPath)
			if result != tt.expected {
				t.Errorf("Expected '%s', got '%s'", tt.expected, result)
			}
		})
	}
}

func TestValidateLabelSelector(t *testing.T) {
	tests := []struct {
		name     string
		selector string
		wantErr  bool
	}{
		{"ValidSimple", "app=test", false},
		{"ValidComplex", "app=test,version!=v1,environment in (dev,staging)", false},
		{"Empty", "", false},
		{"Invalid", "invalid-selector-[[]", true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateLabelSelector(tt.selector)
			if (err != nil) != tt.wantErr {
				t.Errorf("ValidateLabelSelector() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestValidateFieldSelector(t *testing.T) {
	tests := []struct {
		name     string
		selector string
		wantErr  bool
	}{
		{"ValidSimple", "metadata.name=test", false},
		{"ValidComplex", "metadata.name=test,status.phase!=Failed", false},
		{"ValidIn", "status.phase in (Running,Pending)", false},
		{"Empty", "", false},
		{"Invalid", "invalid field rule", true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateFieldSelector(tt.selector)
			if (err != nil) != tt.wantErr {
				t.Errorf("ValidateFieldSelector() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestFilterExpressionBuilder(t *testing.T) {
	builder := NewFilterExpressionBuilder()

	// Add a label requirement
	err := builder.AddLabelRequirement("app", selection.Equals, []string{"test"})
	if err != nil {
		t.Fatalf("Failed to add label requirement: %v", err)
	}

	// Add a field rule
	builder.AddFieldRule("metadata.name", "=", "test-pod", nil)
	builder.SetNamespace("default")

	// Build the filters
	filters, err := builder.Build()
	if err != nil {
		t.Fatalf("Failed to build filters: %v", err)
	}

	if filters.LabelSelector == "" {
		t.Error("Expected non-empty label selector")
	}
	if filters.FieldSelector == "" {
		t.Error("Expected non-empty field selector")
	}
	if filters.Namespace != "default" {
		t.Errorf("Expected namespace 'default', got '%s'", filters.Namespace)
	}
}

func TestBulkSyncControlEvents(t *testing.T) {
	filters, err := NewResourceFilters("app=test", "", "default", "")
	if err != nil {
		t.Fatalf("Failed to create filters: %v", err)
	}

	bulkSyncStartEvent := ResourceEvent{
		Type:      "BULK_SYNC_START",
		Object:    nil,
		Timestamp: time.Now(),
	}

	bulkSyncEndEvent := ResourceEvent{
		Type:      "BULK_SYNC_END",
		Object:    nil,
		Timestamp: time.Now(),
	}

	// BULK_SYNC events must always pass the filtering
	if !filters.MatchesEvent(bulkSyncStartEvent) {
		t.Error("Expected BULK_SYNC_START event to pass filtering")
	}

	if !filters.MatchesEvent(bulkSyncEndEvent) {
		t.Error("Expected BULK_SYNC_END event to pass filtering")
	}
}

func TestComplexLabelSelectors(t *testing.T) {
	testPod := &unstructured.Unstructured{
		Object: map[string]any{
			"metadata": map[string]any{
				"labels": map[string]any{
					"app":         "test",
					"version":     "v1.0",
					"environment": "production",
					"tier":        "frontend",
				},
			},
		},
	}

	event := ResourceEvent{
		Type:   "ADDED",
		Object: testPod,
	}

	tests := []struct {
		name          string
		labelSelector string
		expectedMatch bool
		expectError   bool
	}{
		{"SimpleEquals", "app=test", true, false},
		{"SimpleNotEquals", "app!=other", true, false},
		{"MultipleAnd", "app=test,tier=frontend", true, false},
		{"In", "environment in (production,staging)", true, false},
		{"NotIn", "tier notin (backend,database)", true, false},
		{"Exists", "app", true, false},
		{"DoesNotExist", "!database", true, false},
		{"NoMatch", "app=different", false, false},
		{"NoMatchMultiple", "app=test,tier=backend", false, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			filters, err := NewResourceFilters(tt.labelSelector, "", "", "")
			if tt.expectError {
				if err == nil {
					t.Error("Expected error but got none")
				}
				return
			}
			if err != nil {
				t.Fatalf("Unexpected error: %v", err)
			}

			result := filters.MatchesEvent(event)
			if result != tt.expectedMatch {
				t.Errorf("Expected match %v, got %v for selector '%s'", tt.expectedMatch, result, tt.labelSelector)
			}
		})
	}
}

func TestComplexFieldSelectors(t *testing.T) {
	testPod := &unstructured.Unstructured{
		Object: map[string]any{
			"metadata": map[string]any{
				"name":      "test-pod-123",
				"namespace": "production",
			},
			"spec": map[string]any{
				"nodeName": "node-1",
				"replicas": 3,
			},
			"status": map[string]any{
				"phase": "Running",
			},
		},
	}

	event := ResourceEvent{
		Type:   "ADDED",
		Object: testPod,
	}

	tests := []struct {
		name          string
		fieldSelector string
		expectedMatch bool
		expectError   bool
	}{
		{"NameEquals", "metadata.name=test-pod-123", true, false},
		{"NameNotEquals", "metadata.name!=other-pod", true, false},
		{"NamespaceEquals", "metadata.namespace=production", true, false},
		{"StatusPhase", "status.phase=Running", true, false},
		{"NodeName", "spec.nodeName=node-1", true, false},
		{"IntegerField", "spec.replicas=3", true, false},
		{"PhaseIn", "status.phase in (Running,Pending)", true, false},
		{"PhaseNotIn", "status.phase notin (Failed,Succeeded)", true, false},
		{"NoMatch", "metadata.name=different-pod", false, false},
		{"NoMatchNamespace", "metadata.namespace=development", false, false},
		{"MultipleMatch", "metadata.namespace=production,status.phase=Running", true, false},
		{"MultipleNoMatch", "metadata.namespace=production,status.phase=Failed", false, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			filters, err := NewResourceFilters("", tt.fieldSelector, "", "")
			if tt.expectError {
				if err == nil {
					t.Error("Expected error but got none")
				}
				return
			}
			if err != nil {
				t.Fatalf("Unexpected error: %v", err)
			}

			result := filters.MatchesEvent(event)
			if result != tt.expectedMatch {
				t.Errorf("Expected match %v, got %v for selector '%s'", tt.expectedMatch, result, tt.fieldSelector)
			}
		})
	}
}

// === Unit tests for getObjectFieldValues + evaluateArrayFieldRule ===

func TestGetObjectFieldValues(t *testing.T) {
	obj := &unstructured.Unstructured{Object: map[string]any{
		"metadata": map[string]any{
			"name": "test-job",
			"ownerReferences": []any{
				map[string]any{"name": "my-cronjob", "kind": "CronJob", "uid": "uid-1"},
				map[string]any{"name": "my-rs", "kind": "ReplicaSet", "uid": "uid-2"},
			},
		},
	}}

	t.Run("BasicNames", func(t *testing.T) {
		vals := getObjectFieldValues(obj, "metadata.ownerReferences[].name")
		if len(vals) != 2 || vals[0] != "my-cronjob" || vals[1] != "my-rs" {
			t.Errorf("Expected [my-cronjob, my-rs], got %v", vals)
		}
	})

	t.Run("AllKinds", func(t *testing.T) {
		vals := getObjectFieldValues(obj, "metadata.ownerReferences[].kind")
		if len(vals) != 2 || vals[0] != "CronJob" || vals[1] != "ReplicaSet" {
			t.Errorf("Expected [CronJob, ReplicaSet], got %v", vals)
		}
	})

	t.Run("ScalarPath", func(t *testing.T) {
		vals := getObjectFieldValues(obj, "metadata.name")
		if len(vals) != 1 || vals[0] != "test-job" {
			t.Errorf("Expected [test-job], got %v", vals)
		}
	})

	t.Run("EmptyArray", func(t *testing.T) {
		objEmpty := &unstructured.Unstructured{Object: map[string]any{
			"metadata": map[string]any{
				"ownerReferences": []any{},
			},
		}}
		vals := getObjectFieldValues(objEmpty, "metadata.ownerReferences[].name")
		if len(vals) != 0 {
			t.Errorf("Expected empty, got %v", vals)
		}
	})

	t.Run("MissingOwnerReferences", func(t *testing.T) {
		objNone := &unstructured.Unstructured{Object: map[string]any{
			"metadata": map[string]any{},
		}}
		vals := getObjectFieldValues(objNone, "metadata.ownerReferences[].name")
		if len(vals) != 0 {
			t.Errorf("Expected empty, got %v", vals)
		}
	})

	t.Run("NonexistentFieldInElement", func(t *testing.T) {
		vals := getObjectFieldValues(obj, "metadata.ownerReferences[].nonexistent")
		if len(vals) != 0 {
			t.Errorf("Expected empty, got %v", vals)
		}
	})

	t.Run("ArraySyntaxOnNonArray", func(t *testing.T) {
		vals := getObjectFieldValues(obj, "metadata.name[].foo")
		if len(vals) != 0 {
			t.Errorf("Expected empty, got %v", vals)
		}
	})

	t.Run("ArrayAsLastSegment", func(t *testing.T) {
		vals := getObjectFieldValues(obj, "metadata.ownerReferences[]")
		if len(vals) != 0 {
			t.Errorf("Expected empty (type guard filters map), got %v", vals)
		}
	})

	t.Run("EmptyStringFiltered", func(t *testing.T) {
		objWithEmpty := &unstructured.Unstructured{Object: map[string]any{
			"metadata": map[string]any{
				"ownerReferences": []any{
					map[string]any{"name": ""},
					map[string]any{"name": "valid"},
				},
			},
		}}
		vals := getObjectFieldValues(objWithEmpty, "metadata.ownerReferences[].name")
		if len(vals) != 1 || vals[0] != "valid" {
			t.Errorf("Expected [valid], got %v", vals)
		}
	})
}

func TestEvaluateArrayFieldRule(t *testing.T) {
	obj := &unstructured.Unstructured{Object: map[string]any{
		"metadata": map[string]any{
			"ownerReferences": []any{
				map[string]any{"name": "my-cronjob", "kind": "CronJob"},
				map[string]any{"name": "my-rs", "kind": "ReplicaSet"},
			},
		},
	}}

	rf := &ResourceFilters{}

	t.Run("EqualsAnyMatch", func(t *testing.T) {
		if !rf.evaluateArrayFieldRule(obj, FieldRule{Field: "metadata.ownerReferences[].name", Operator: "=", Value: "my-cronjob"}) {
			t.Error("Expected true: my-cronjob exists")
		}
		if !rf.evaluateArrayFieldRule(obj, FieldRule{Field: "metadata.ownerReferences[].name", Operator: "=", Value: "my-rs"}) {
			t.Error("Expected true: my-rs exists")
		}
		if rf.evaluateArrayFieldRule(obj, FieldRule{Field: "metadata.ownerReferences[].name", Operator: "=", Value: "unknown"}) {
			t.Error("Expected false: unknown not in array")
		}
	})

	t.Run("NotEqualsNoneMatch", func(t *testing.T) {
		if rf.evaluateArrayFieldRule(obj, FieldRule{Field: "metadata.ownerReferences[].name", Operator: "!=", Value: "my-cronjob"}) {
			t.Error("Expected false: my-cronjob EXISTS")
		}
		if !rf.evaluateArrayFieldRule(obj, FieldRule{Field: "metadata.ownerReferences[].name", Operator: "!=", Value: "unknown"}) {
			t.Error("Expected true: unknown NOT EXISTS")
		}
	})

	t.Run("InAnyMatch", func(t *testing.T) {
		if !rf.evaluateArrayFieldRule(obj, FieldRule{Field: "metadata.ownerReferences[].kind", Operator: "in", Values: []string{"CronJob", "DaemonSet"}}) {
			t.Error("Expected true: CronJob in {CronJob, DaemonSet}")
		}
		if rf.evaluateArrayFieldRule(obj, FieldRule{Field: "metadata.ownerReferences[].kind", Operator: "in", Values: []string{"DaemonSet", "Job"}}) {
			t.Error("Expected false: neither CronJob nor ReplicaSet in {DaemonSet, Job}")
		}
	})

	t.Run("NotInNoneMatch", func(t *testing.T) {
		if rf.evaluateArrayFieldRule(obj, FieldRule{Field: "metadata.ownerReferences[].kind", Operator: "notin", Values: []string{"CronJob"}}) {
			t.Error("Expected false: CronJob IS in {CronJob}")
		}
		if !rf.evaluateArrayFieldRule(obj, FieldRule{Field: "metadata.ownerReferences[].kind", Operator: "notin", Values: []string{"DaemonSet", "Job"}}) {
			t.Error("Expected true: neither CronJob nor ReplicaSet in {DaemonSet, Job}")
		}
	})

	t.Run("EmptyArrayVacuousTruth", func(t *testing.T) {
		objEmpty := &unstructured.Unstructured{Object: map[string]any{
			"metadata": map[string]any{
				"ownerReferences": []any{},
			},
		}}
		if rf.evaluateArrayFieldRule(objEmpty, FieldRule{Field: "metadata.ownerReferences[].name", Operator: "=", Value: "foo"}) {
			t.Error("Expected false: = on empty array")
		}
		if !rf.evaluateArrayFieldRule(objEmpty, FieldRule{Field: "metadata.ownerReferences[].name", Operator: "!=", Value: "foo"}) {
			t.Error("Expected true: != on empty array (vacuous truth)")
		}
	})
}

// === E2E tests through MatchesEvent + backward compatibility ===

func TestMatchesEvent_OwnerReferences(t *testing.T) {
	job := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "batch/v1",
		"kind":       "Job",
		"metadata": map[string]any{
			"name":      "my-cronjob-12345",
			"namespace": "default",
			"ownerReferences": []any{
				map[string]any{
					"apiVersion": "batch/v1",
					"kind":       "CronJob",
					"name":       "my-cronjob",
					"controller": true,
				},
			},
		},
	}}
	event := ResourceEvent{Type: "ADDED", Object: job}

	t.Run("OwnerNameMatch", func(t *testing.T) {
		filters, err := NewResourceFilters("", "metadata.ownerReferences[].name=my-cronjob", "", "")
		if err != nil {
			t.Fatalf("Unexpected error: %v", err)
		}
		if !filters.MatchesEvent(event) {
			t.Error("Expected match for owner name")
		}
	})

	t.Run("OwnerNameNoMatch", func(t *testing.T) {
		filters, err := NewResourceFilters("", "metadata.ownerReferences[].name=other-cronjob", "", "")
		if err != nil {
			t.Fatalf("Unexpected error: %v", err)
		}
		if filters.MatchesEvent(event) {
			t.Error("Expected no match for different owner name")
		}
	})

	t.Run("OwnerKindPlusNamespace", func(t *testing.T) {
		filters, err := NewResourceFilters("", "metadata.ownerReferences[].kind=CronJob", "default", "")
		if err != nil {
			t.Fatalf("Unexpected error: %v", err)
		}
		if !filters.MatchesEvent(event) {
			t.Error("Expected match for owner kind + namespace")
		}
	})

	t.Run("InOperator", func(t *testing.T) {
		filters, err := NewResourceFilters("", "metadata.ownerReferences[].kind in (CronJob,DaemonSet)", "", "")
		if err != nil {
			t.Fatalf("Unexpected error: %v", err)
		}
		if !filters.MatchesEvent(event) {
			t.Error("Expected match: CronJob in {CronJob, DaemonSet}")
		}
	})

	t.Run("NotInOperatorMatch", func(t *testing.T) {
		filters, err := NewResourceFilters("", "metadata.ownerReferences[].kind notin (ReplicaSet,Deployment)", "", "")
		if err != nil {
			t.Fatalf("Unexpected error: %v", err)
		}
		if !filters.MatchesEvent(event) {
			t.Error("Expected match: CronJob not in {ReplicaSet, Deployment}")
		}
	})

	t.Run("NotInOperatorNoMatch", func(t *testing.T) {
		filters, err := NewResourceFilters("", "metadata.ownerReferences[].kind notin (CronJob,DaemonSet)", "", "")
		if err != nil {
			t.Fatalf("Unexpected error: %v", err)
		}
		if filters.MatchesEvent(event) {
			t.Error("Expected no match: CronJob IS in {CronJob, DaemonSet}")
		}
	})

	t.Run("MixedArrayPlusScalar", func(t *testing.T) {
		filters, err := NewResourceFilters("", "metadata.ownerReferences[].name=my-cronjob,metadata.namespace=default", "", "")
		if err != nil {
			t.Fatalf("Unexpected error: %v", err)
		}
		if !filters.MatchesEvent(event) {
			t.Error("Expected match: both rules match")
		}
	})

	t.Run("MixedArrayPlusScalarNoMatch", func(t *testing.T) {
		filters, err := NewResourceFilters("", "metadata.ownerReferences[].name=my-cronjob,metadata.namespace=production", "", "")
		if err != nil {
			t.Fatalf("Unexpected error: %v", err)
		}
		if filters.MatchesEvent(event) {
			t.Error("Expected no match: namespace doesn't match")
		}
	})

	t.Run("MixedArrayPlusLabel", func(t *testing.T) {
		filters, err := NewResourceFilters("app=test", "metadata.ownerReferences[].kind=CronJob", "default", "")
		if err != nil {
			t.Fatalf("Unexpected error: %v", err)
		}
		if filters.MatchesEvent(event) {
			t.Error("Expected no match: label app=test absent on job")
		}
	})

	t.Run("SecondElementMatches", func(t *testing.T) {
		job2 := &unstructured.Unstructured{Object: map[string]any{
			"metadata": map[string]any{
				"name": "test-pod",
				"ownerReferences": []any{
					map[string]any{"name": "replicaset-abc", "kind": "ReplicaSet"},
					map[string]any{"name": "my-deploy", "kind": "Deployment"},
				},
			},
		}}
		event2 := ResourceEvent{Type: "ADDED", Object: job2}
		filters, err := NewResourceFilters("", "metadata.ownerReferences[].name=my-deploy", "", "")
		if err != nil {
			t.Fatalf("Unexpected error: %v", err)
		}
		if !filters.MatchesEvent(event2) {
			t.Error("Expected match: second element matches")
		}
	})
}

func TestBackwardCompatibility_ExistingFieldSelectors(t *testing.T) {
	pod := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1",
		"kind":       "Pod",
		"metadata": map[string]any{
			"name":            "test-pod",
			"namespace":       "default",
			"resourceVersion": "12345",
			"uid":             "abc-def",
		},
		"spec": map[string]any{
			"replicas":           3,
			"nodeName":           "node-1",
			"serviceAccountName": "default",
		},
		"status": map[string]any{
			"phase": "Running",
			"podIP": "10.0.0.1",
		},
	}}
	event := ResourceEvent{Type: "ADDED", Object: pod}

	tests := []struct {
		name     string
		selector string
		match    bool
	}{
		{"MetadataName", "metadata.name=test-pod", true},
		{"MetadataNameNo", "metadata.name=other", false},
		{"Namespace", "metadata.namespace=default", true},
		{"UID", "metadata.uid=abc-def", true},
		{"Replicas", "spec.replicas=3", true},
		{"Phase", "status.phase=Running", true},
		{"PhaseNotEquals", "status.phase!=Failed", true},
		{"PodIP", "status.podIP=10.0.0.1", true},
		{"ServiceAccount", "spec.serviceAccountName=default", true},
		{"NodeName", "spec.nodeName=node-1", true},
		{"NodeNameNotEquals", "spec.nodeName!=node-2", true},
		{"PhaseIn", "status.phase in (Running,Pending)", true},
		{"PhaseNotIn", "status.phase notin (Failed,Succeeded)", true},
		{"Combined", "metadata.name=test-pod,status.phase=Running", true},
		{"CombinedNoMatch", "metadata.name=test-pod,status.phase=Failed", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			filters, err := NewResourceFilters("", tt.selector, "", "")
			if err != nil {
				t.Fatalf("Unexpected error for selector '%s': %v", tt.selector, err)
			}
			result := filters.MatchesEvent(event)
			if result != tt.match {
				t.Errorf("Selector '%s': expected %v, got %v", tt.selector, tt.match, result)
			}
		})
	}
}

// === FilterExpressionBuilder round-trip tests ===

func TestFilterExpressionBuilder_ArrayPath(t *testing.T) {
	job := &unstructured.Unstructured{Object: map[string]any{
		"metadata": map[string]any{
			"name":      "my-job-123",
			"namespace": "default",
			"ownerReferences": []any{
				map[string]any{"name": "my-cronjob", "kind": "CronJob"},
			},
		},
	}}
	event := ResourceEvent{Type: "ADDED", Object: job}

	t.Run("BuildAndMatch", func(t *testing.T) {
		builder := NewFilterExpressionBuilder()
		builder.AddFieldRule("metadata.ownerReferences[].kind", "=", "CronJob", nil)
		builder.AddFieldRule("metadata.name", "=", "my-job-123", nil)
		builder.SetNamespace("default")

		filters, err := builder.Build()
		if err != nil {
			t.Fatalf("Build failed: %v", err)
		}
		if !filters.MatchesEvent(event) {
			t.Error("Expected match for builder round-trip")
		}
	})

	t.Run("SerializedContainsBrackets", func(t *testing.T) {
		builder := NewFilterExpressionBuilder()
		builder.AddFieldRule("metadata.ownerReferences[].kind", "=", "CronJob", nil)

		filters, err := builder.Build()
		if err != nil {
			t.Fatalf("Build failed: %v", err)
		}
		if !strings.Contains(filters.FieldSelector, "ownerReferences[]") {
			t.Errorf("Expected serialized selector to contain 'ownerReferences[]', got '%s'", filters.FieldSelector)
		}
	})

	t.Run("MixedArrayPlusScalar", func(t *testing.T) {
		builder := NewFilterExpressionBuilder()
		builder.AddFieldRule("metadata.ownerReferences[].kind", "=", "CronJob", nil)
		builder.AddFieldRule("metadata.namespace", "=", "default", nil)

		filters, err := builder.Build()
		if err != nil {
			t.Fatalf("Build failed: %v", err)
		}
		if !filters.MatchesEvent(event) {
			t.Error("Expected match for mixed array + scalar")
		}
	})

	t.Run("InOperatorRoundTrip", func(t *testing.T) {
		builder := NewFilterExpressionBuilder()
		builder.AddFieldRule("metadata.ownerReferences[].kind", "in", "", []string{"CronJob", "DaemonSet"})

		filters, err := builder.Build()
		if err != nil {
			t.Fatalf("Build failed: %v", err)
		}
		if !filters.MatchesEvent(event) {
			t.Error("Expected match for in operator round-trip")
		}
	})
}
