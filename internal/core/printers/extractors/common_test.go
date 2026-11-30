package extractors

import (
	"testing"
	"time"
)

func TestExtractName(t *testing.T) {
	tests := []struct {
		name     string
		obj      map[string]any
		expected string
	}{
		{
			name: "valid name",
			obj: map[string]any{
				"metadata": map[string]any{
					"name": "my-deployment",
				},
			},
			expected: "my-deployment",
		},
		{
			name:     "no metadata",
			obj:      map[string]any{},
			expected: UnknownValue,
		},
		{
			name: "no name",
			obj: map[string]any{
				"metadata": map[string]any{},
			},
			expected: UnknownValue,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ExtractName(tt.obj)
			if got != tt.expected {
				t.Errorf("ExtractName() = %q, want %q", got, tt.expected)
			}
		})
	}
}

func TestExtractNamespace(t *testing.T) {
	tests := []struct {
		name     string
		obj      map[string]any
		expected string
	}{
		{
			name: "valid namespace",
			obj: map[string]any{
				"metadata": map[string]any{
					"namespace": "default",
				},
			},
			expected: "default",
		},
		{
			name: "cluster-scoped (no namespace)",
			obj: map[string]any{
				"metadata": map[string]any{
					"name": "my-node",
				},
			},
			expected: "",
		},
		{
			name:     "no metadata",
			obj:      map[string]any{},
			expected: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ExtractNamespace(tt.obj)
			if got != tt.expected {
				t.Errorf("ExtractNamespace() = %q, want %q", got, tt.expected)
			}
		})
	}
}

func TestExtractCreationTimestamp(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)

	tests := []struct {
		name     string
		obj      map[string]any
		expected time.Time
	}{
		{
			name: "valid timestamp",
			obj: map[string]any{
				"metadata": map[string]any{
					"creationTimestamp": now.Format(time.RFC3339),
				},
			},
			expected: now,
		},
		{
			name: "invalid timestamp",
			obj: map[string]any{
				"metadata": map[string]any{
					"creationTimestamp": "not-a-timestamp",
				},
			},
			expected: time.Time{},
		},
		{
			name:     "no metadata",
			obj:      map[string]any{},
			expected: time.Time{},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ExtractCreationTimestamp(tt.obj)
			if !got.Equal(tt.expected) {
				t.Errorf("ExtractCreationTimestamp() = %v, want %v", got, tt.expected)
			}
		})
	}
}

func TestExtractAgeFrom(t *testing.T) {
	now := time.Date(2025, 1, 15, 12, 0, 0, 0, time.UTC)

	tests := []struct {
		name       string
		obj        map[string]any
		now        time.Time
		wantPrefix string // Check prefix since exact duration varies
	}{
		{
			name: "5 minutes ago",
			obj: map[string]any{
				"metadata": map[string]any{
					"creationTimestamp": now.Add(-5 * time.Minute).Format(time.RFC3339),
				},
			},
			now:        now,
			wantPrefix: "5m",
		},
		{
			name: "2 hours ago",
			obj: map[string]any{
				"metadata": map[string]any{
					"creationTimestamp": now.Add(-2 * time.Hour).Format(time.RFC3339),
				},
			},
			now:        now,
			wantPrefix: "120m", // K8s duration shows minutes for < 8h
		},
		{
			name: "3 days ago",
			obj: map[string]any{
				"metadata": map[string]any{
					"creationTimestamp": now.Add(-3 * 24 * time.Hour).Format(time.RFC3339),
				},
			},
			now:        now,
			wantPrefix: "3d",
		},
		{
			name:       "no timestamp",
			obj:        map[string]any{},
			now:        now,
			wantPrefix: UnknownValue,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ExtractAgeFrom(tt.obj, tt.now)
			if tt.wantPrefix == UnknownValue {
				if got != UnknownValue {
					t.Errorf("ExtractAgeFrom() = %q, want %q", got, UnknownValue)
				}
			} else if got[:len(tt.wantPrefix)] != tt.wantPrefix {
				t.Errorf("ExtractAgeFrom() = %q, want prefix %q", got, tt.wantPrefix)
			}
		})
	}
}

func TestExtractLabels(t *testing.T) {
	tests := []struct {
		name     string
		obj      map[string]any
		expected string
	}{
		{
			name: "multiple labels",
			obj: map[string]any{
				"metadata": map[string]any{
					"labels": map[string]any{
						"app":     "nginx",
						"version": "v1",
					},
				},
			},
			expected: "app=nginx,version=v1", // Sorted alphabetically
		},
		{
			name: "single label",
			obj: map[string]any{
				"metadata": map[string]any{
					"labels": map[string]any{
						"app": "nginx",
					},
				},
			},
			expected: "app=nginx",
		},
		{
			name: "no labels",
			obj: map[string]any{
				"metadata": map[string]any{},
			},
			expected: NoneValue,
		},
		{
			name:     "no metadata",
			obj:      map[string]any{},
			expected: NoneValue,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ExtractLabels(tt.obj)
			if got != tt.expected {
				t.Errorf("ExtractLabels() = %q, want %q", got, tt.expected)
			}
		})
	}
}

func TestExtractSelector(t *testing.T) {
	tests := []struct {
		name     string
		obj      map[string]any
		expected string
	}{
		{
			name: "matchLabels selector",
			obj: map[string]any{
				"spec": map[string]any{
					"selector": map[string]any{
						"matchLabels": map[string]any{
							"app": "nginx",
						},
					},
				},
			},
			expected: "app=nginx",
		},
		{
			name: "string selector",
			obj: map[string]any{
				"spec": map[string]any{
					"selector": "app=nginx",
				},
			},
			expected: "app=nginx",
		},
		{
			name: "no selector",
			obj: map[string]any{
				"spec": map[string]any{},
			},
			expected: NoneValue,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ExtractSelector(tt.obj)
			if got != tt.expected {
				t.Errorf("ExtractSelector() = %q, want %q", got, tt.expected)
			}
		})
	}
}

func TestExtractContainerNames(t *testing.T) {
	tests := []struct {
		name     string
		obj      map[string]any
		expected string
	}{
		{
			name: "pod with containers",
			obj: map[string]any{
				"spec": map[string]any{
					"containers": []any{
						map[string]any{"name": "nginx"},
						map[string]any{"name": "sidecar"},
					},
				},
			},
			expected: "nginx,sidecar",
		},
		{
			name: "deployment with template",
			obj: map[string]any{
				"spec": map[string]any{
					"template": map[string]any{
						"spec": map[string]any{
							"containers": []any{
								map[string]any{"name": "app"},
							},
						},
					},
				},
			},
			expected: "app",
		},
		{
			name: "no containers",
			obj: map[string]any{
				"spec": map[string]any{},
			},
			expected: NoneValue,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ExtractContainerNames(tt.obj)
			if got != tt.expected {
				t.Errorf("ExtractContainerNames() = %q, want %q", got, tt.expected)
			}
		})
	}
}

func TestExtractContainerImages(t *testing.T) {
	tests := []struct {
		name     string
		obj      map[string]any
		expected string
	}{
		{
			name: "pod with containers",
			obj: map[string]any{
				"spec": map[string]any{
					"containers": []any{
						map[string]any{"name": "nginx", "image": "nginx:1.21"},
						map[string]any{"name": "sidecar", "image": "busybox"},
					},
				},
			},
			expected: "nginx:1.21,busybox",
		},
		{
			name: "deployment with template",
			obj: map[string]any{
				"spec": map[string]any{
					"template": map[string]any{
						"spec": map[string]any{
							"containers": []any{
								map[string]any{"name": "app", "image": "myapp:v2"},
							},
						},
					},
				},
			},
			expected: "myapp:v2",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ExtractContainerImages(tt.obj)
			if got != tt.expected {
				t.Errorf("ExtractContainerImages() = %q, want %q", got, tt.expected)
			}
		})
	}
}

func TestExtractInt64(t *testing.T) {
	tests := []struct {
		name     string
		obj      map[string]any
		keys     []string
		expected int64
	}{
		{
			name: "direct int64",
			obj: map[string]any{
				"status": map[string]any{
					"replicas": int64(3),
				},
			},
			keys:     []string{"status", "replicas"},
			expected: 3,
		},
		{
			name: "float64 (JSON number)",
			obj: map[string]any{
				"status": map[string]any{
					"replicas": float64(5),
				},
			},
			keys:     []string{"status", "replicas"},
			expected: 5,
		},
		{
			name: "missing path",
			obj: map[string]any{
				"status": map[string]any{},
			},
			keys:     []string{"status", "replicas"},
			expected: 0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ExtractInt64(tt.obj, tt.keys...)
			if got != tt.expected {
				t.Errorf("ExtractInt64() = %d, want %d", got, tt.expected)
			}
		})
	}
}

func TestFormatReplicas(t *testing.T) {
	tests := []struct {
		ready    int64
		desired  int64
		expected string
	}{
		{3, 3, "3/3"},
		{0, 3, "0/3"},
		{2, 5, "2/5"},
	}

	for _, tt := range tests {
		got := FormatReplicas(tt.ready, tt.desired)
		if got != tt.expected {
			t.Errorf("FormatReplicas(%d, %d) = %q, want %q", tt.ready, tt.desired, got, tt.expected)
		}
	}
}

func TestExtractLabelsMap(t *testing.T) {
	tests := []struct {
		name     string
		obj      map[string]any
		expected map[string]string
	}{
		{
			name: "multiple labels",
			obj: map[string]any{
				"metadata": map[string]any{
					"labels": map[string]any{
						"app":     "nginx",
						"version": "v1",
					},
				},
			},
			expected: map[string]string{"app": "nginx", "version": "v1"},
		},
		{
			name: "single label",
			obj: map[string]any{
				"metadata": map[string]any{
					"labels": map[string]any{
						"app": "nginx",
					},
				},
			},
			expected: map[string]string{"app": "nginx"},
		},
		{
			name: "no labels",
			obj: map[string]any{
				"metadata": map[string]any{},
			},
			expected: nil,
		},
		{
			name:     "no metadata",
			obj:      map[string]any{},
			expected: nil,
		},
		{
			name: "empty labels",
			obj: map[string]any{
				"metadata": map[string]any{
					"labels": map[string]any{},
				},
			},
			expected: nil,
		},
		{
			name: "non-string label value filtered",
			obj: map[string]any{
				"metadata": map[string]any{
					"labels": map[string]any{
						"valid":   "value",
						"invalid": 123,
					},
				},
			},
			expected: map[string]string{"valid": "value"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ExtractLabelsMap(tt.obj)
			if tt.expected == nil {
				if got != nil {
					t.Errorf("ExtractLabelsMap() = %v, want nil", got)
				}
				return
			}
			if len(got) != len(tt.expected) {
				t.Errorf("ExtractLabelsMap() len = %d, want %d", len(got), len(tt.expected))
				return
			}
			for k, v := range tt.expected {
				if got[k] != v {
					t.Errorf("ExtractLabelsMap()[%q] = %q, want %q", k, got[k], v)
				}
			}
		})
	}
}

func TestBuildStructuredData(t *testing.T) {
	tests := []struct {
		name       string
		obj        map[string]any
		wantNil    bool
		wantLabels map[string]string
	}{
		{
			name: "with labels",
			obj: map[string]any{
				"metadata": map[string]any{
					"labels": map[string]any{
						"app": "nginx",
					},
				},
			},
			wantNil:    false,
			wantLabels: map[string]string{"app": "nginx"},
		},
		{
			name: "no labels returns nil",
			obj: map[string]any{
				"metadata": map[string]any{},
			},
			wantNil: true,
		},
		{
			name:    "no metadata returns nil",
			obj:     map[string]any{},
			wantNil: true,
		},
		{
			name: "with labels and creationTimestamp",
			obj: map[string]any{
				"metadata": map[string]any{
					"creationTimestamp": "2024-01-15T10:30:00Z",
					"labels": map[string]any{
						"app": "nginx",
					},
				},
			},
			wantNil:    false,
			wantLabels: map[string]string{"app": "nginx"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := BuildStructuredData(tt.obj)
			if tt.wantNil {
				if got != nil {
					t.Errorf("BuildStructuredData() = %v, want nil", got)
				}
				return
			}
			if got == nil {
				t.Fatal("BuildStructuredData() = nil, want non-nil")
			}
			// Labels are now map[string]any for structpb compatibility
			labels, ok := got["labels"].(map[string]any)
			if !ok {
				t.Fatal("BuildStructuredData() missing 'labels' key")
			}
			for k, v := range tt.wantLabels {
				labelVal, _ := labels[k].(string)
				if labelVal != v {
					t.Errorf("BuildStructuredData()['labels'][%q] = %q, want %q", k, labelVal, v)
				}
			}
			// If object has creationTimestamp, verify it's in result
			if metadata, ok := tt.obj["metadata"].(map[string]any); ok {
				if ts, ok := metadata["creationTimestamp"].(string); ok && ts != "" {
					gotTS, ok := got["creationTimestamp"].(string)
					if !ok {
						t.Error("BuildStructuredData() missing 'creationTimestamp' key")
					} else if gotTS != ts {
						t.Errorf("creationTimestamp = %q, want %q", gotTS, ts)
					}
				}
			}
		})
	}
}

func TestStringSliceToAnySlice(t *testing.T) {
	tests := []struct {
		name     string
		input    []string
		expected []any
	}{
		{"nil slice", nil, nil},
		{"empty slice", []string{}, []any{}},
		{"single element", []string{"a"}, []any{"a"}},
		{"multiple elements", []string{"a", "b", "c"}, []any{"a", "b", "c"}},
		{"ip addresses", []string{"10.0.0.1", "192.168.1.1"}, []any{"10.0.0.1", "192.168.1.1"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := StringSliceToAnySlice(tt.input)
			if tt.expected == nil {
				if result != nil {
					t.Errorf("StringSliceToAnySlice(%v) = %v, want nil", tt.input, result)
				}
				return
			}
			if len(result) != len(tt.expected) {
				t.Errorf("StringSliceToAnySlice(%v) len = %d, want %d", tt.input, len(result), len(tt.expected))
				return
			}
			for i, v := range tt.expected {
				if result[i] != v {
					t.Errorf("StringSliceToAnySlice(%v)[%d] = %v, want %v", tt.input, i, result[i], v)
				}
			}
		})
	}
}
