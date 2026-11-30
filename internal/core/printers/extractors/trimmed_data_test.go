// trimmed_data_test.go — a list entry's cache keeps the keys of a
// Secret's and a ConfigMap's data with empty values; the DATA column counts the
// keys, so it shows what it showed before.
package extractors

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestDataColumn_CountsTheKeysOfATrimmedObject(t *testing.T) {
	secret := map[string]any{
		"apiVersion": "v1", "kind": "Secret", "type": "Opaque",
		"metadata": map[string]any{"name": "s", "namespace": "default"},
		"data":     map[string]any{"user": "", "password": ""},
	}
	assert.Equal(t, "2", NewSecretExtractor().Extract(secret).Cells[2])

	configMap := map[string]any{
		"apiVersion": "v1", "kind": "ConfigMap",
		"metadata":   map[string]any{"name": "c", "namespace": "default"},
		"data":       map[string]any{"config.yaml": ""},
		"binaryData": map[string]any{"logo.png": ""},
	}
	assert.Equal(t, "2", NewConfigMapExtractor().Extract(configMap).Cells[1])
}
