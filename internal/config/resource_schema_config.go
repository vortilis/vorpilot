// resource_schema_config.go holds the bounds of ApiService.GetResourceSchema:
// how long one read of an OpenAPI v3 document may take,
// how large the document and the answer may be, and how many documents are
// read at once. The document of a group-version is read for every form that
// opens (there is no schema cache), so these limits are what keeps a burst of
// forms on a large CRD group from holding the heap.
package config

import "time"

// ResourceSchemaConfig bounds the reads behind GetResourceSchema.
type ResourceSchemaConfig struct {
	// Timeout bounds one read of a group-version document, shared by every
	// caller waiting for the same document. ENV: SCOUT_RESOURCE_SCHEMA_TIMEOUT (default: 10s)
	Timeout time.Duration `json:"timeout"`

	// MaxDocumentBytes caps the bytes read from one document (after HTTP
	// decompression); a larger one is refused with ResourceExhausted.
	// ENV: SCOUT_RESOURCE_SCHEMA_MAX_DOCUMENT_BYTES (default: 32 MiB)
	MaxDocumentBytes int `json:"max_document_bytes"`

	// MaxResponseBytes caps the answer (kind schema + definitions); a kind
	// whose schema is larger gets ResourceExhausted and the client falls back
	// to the short form. ENV: SCOUT_RESOURCE_SCHEMA_MAX_RESPONSE_BYTES (default: 1 MiB)
	MaxResponseBytes int `json:"max_response_bytes"`

	// MaxConcurrent caps the documents read at once across all clusters.
	// ENV: SCOUT_RESOURCE_SCHEMA_MAX_CONCURRENT (default: 4)
	MaxConcurrent int `json:"max_concurrent"`
}

// DefaultResourceSchemaConfig returns the defaults; ApiService starts with
// them until the loaded config is set.
func DefaultResourceSchemaConfig() ResourceSchemaConfig {
	return ResourceSchemaConfig{
		Timeout:          10 * time.Second,
		MaxDocumentBytes: 32 << 20,
		MaxResponseBytes: 1 << 20,
		MaxConcurrent:    4,
	}
}

func (env envSource) loadResourceSchemaConfig(config *ResourceSchemaConfig) {
	env.loadPositiveDurationEnv("SCOUT_RESOURCE_SCHEMA_TIMEOUT", &config.Timeout)
	env.loadPositiveIntEnv("SCOUT_RESOURCE_SCHEMA_MAX_DOCUMENT_BYTES", &config.MaxDocumentBytes)
	env.loadPositiveIntEnv("SCOUT_RESOURCE_SCHEMA_MAX_RESPONSE_BYTES", &config.MaxResponseBytes)
	env.loadPositiveIntEnv("SCOUT_RESOURCE_SCHEMA_MAX_CONCURRENT", &config.MaxConcurrent)
}
