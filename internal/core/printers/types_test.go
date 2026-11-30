// types_test.go provides unit tests for AddTimestampsToStructuredData helper.
package printers

import (
	"testing"
)

func TestAddTimestampsToStructuredData(t *testing.T) {
	tests := []struct {
		name                string
		data                map[string]any
		obj                 map[string]any
		wantNil             bool
		wantCreationTS      string
		wantDeletionTS      string
		wantPreserveExiting bool // check that existing keys are preserved
	}{
		{
			name: "both timestamps present",
			data: nil,
			obj: map[string]any{
				"metadata": map[string]any{
					"creationTimestamp": "2024-01-15T10:30:00Z",
					"deletionTimestamp": "2024-01-15T11:00:00Z",
				},
			},
			wantCreationTS: "2024-01-15T10:30:00Z",
			wantDeletionTS: "2024-01-15T11:00:00Z",
		},
		{
			name: "only creationTimestamp",
			data: nil,
			obj: map[string]any{
				"metadata": map[string]any{
					"creationTimestamp": "2024-01-15T10:30:00Z",
				},
			},
			wantCreationTS: "2024-01-15T10:30:00Z",
		},
		{
			name: "only deletionTimestamp",
			data: nil,
			obj: map[string]any{
				"metadata": map[string]any{
					"deletionTimestamp": "2024-01-15T11:00:00Z",
				},
			},
			wantDeletionTS: "2024-01-15T11:00:00Z",
		},
		{
			name: "no timestamps returns data as-is",
			data: map[string]any{"labels": map[string]any{"app": "test"}},
			obj: map[string]any{
				"metadata": map[string]any{
					"name": "test",
				},
			},
			wantPreserveExiting: true,
		},
		{
			name:                "no metadata returns data as-is",
			data:                map[string]any{"labels": map[string]any{"app": "test"}},
			obj:                 map[string]any{},
			wantPreserveExiting: true,
		},
		{
			name: "nil data with no timestamps returns nil",
			data: nil,
			obj: map[string]any{
				"metadata": map[string]any{
					"name": "test",
				},
			},
			wantNil: true,
		},
		{
			name: "nil data with timestamps creates new map",
			data: nil,
			obj: map[string]any{
				"metadata": map[string]any{
					"creationTimestamp": "2024-01-15T10:30:00Z",
				},
			},
			wantCreationTS: "2024-01-15T10:30:00Z",
		},
		{
			name: "non-nil data with timestamps adds to existing",
			data: map[string]any{"labels": map[string]any{"app": "test"}},
			obj: map[string]any{
				"metadata": map[string]any{
					"creationTimestamp": "2024-01-15T10:30:00Z",
					"deletionTimestamp": "2024-01-15T11:00:00Z",
				},
			},
			wantCreationTS:      "2024-01-15T10:30:00Z",
			wantDeletionTS:      "2024-01-15T11:00:00Z",
			wantPreserveExiting: true,
		},
		{
			name: "empty string timestamps are ignored",
			data: nil,
			obj: map[string]any{
				"metadata": map[string]any{
					"creationTimestamp": "",
					"deletionTimestamp": "",
				},
			},
			wantNil: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := AddTimestampsToStructuredData(tt.data, tt.obj)

			if tt.wantNil {
				if got != nil {
					t.Errorf("AddTimestampsToStructuredData() = %v, want nil", got)
				}
				return
			}

			if tt.wantCreationTS != "" {
				if got == nil {
					t.Fatal("AddTimestampsToStructuredData() = nil, want non-nil")
				}
				ts, ok := got["creationTimestamp"].(string)
				if !ok {
					t.Error("AddTimestampsToStructuredData() missing 'creationTimestamp' key")
				} else if ts != tt.wantCreationTS {
					t.Errorf("creationTimestamp = %q, want %q", ts, tt.wantCreationTS)
				}
			} else if got != nil {
				if _, ok := got["creationTimestamp"]; ok {
					t.Error("AddTimestampsToStructuredData() has unexpected 'creationTimestamp' key")
				}
			}

			if tt.wantDeletionTS != "" {
				if got == nil {
					t.Fatal("AddTimestampsToStructuredData() = nil, want non-nil")
				}
				ts, ok := got["deletionTimestamp"].(string)
				if !ok {
					t.Error("AddTimestampsToStructuredData() missing 'deletionTimestamp' key")
				} else if ts != tt.wantDeletionTS {
					t.Errorf("deletionTimestamp = %q, want %q", ts, tt.wantDeletionTS)
				}
			} else if got != nil {
				if _, ok := got["deletionTimestamp"]; ok {
					t.Error("AddTimestampsToStructuredData() has unexpected 'deletionTimestamp' key")
				}
			}

			if tt.wantPreserveExiting && got != nil {
				if _, ok := got["labels"]; !ok {
					t.Error("AddTimestampsToStructuredData() lost existing 'labels' key")
				}
			}
		})
	}
}
