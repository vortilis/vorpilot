// read_test.go covers the streaming read of components.schemas: keys in any
// order, the size limit with its own error, broken documents, and that a large
// paths section is walked without being buffered.
package resourceschema

import (
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// loadFixture returns a decompressed OpenAPI document of a live cluster
// (testdata/*.json.gz, k3s 1.35 with cert-manager, Gateway API, Prometheus
// Operator and the zoo669 CRDs).
func loadFixture(tb testing.TB, name string) []byte {
	tb.Helper()
	file, err := os.Open(filepath.Join("testdata", name+".json.gz"))
	if err != nil {
		tb.Fatalf("open fixture: %v", err)
	}
	defer func() { _ = file.Close() }()
	zr, err := gzip.NewReader(file)
	if err != nil {
		tb.Fatalf("gzip: %v", err)
	}
	data, err := io.ReadAll(zr)
	if err != nil {
		tb.Fatalf("read fixture: %v", err)
	}
	return data
}

func TestReadSchemasKeepsOnlyComponentSchemas(t *testing.T) {
	doc := `{"openapi":"3.0.0","paths":{"/a":{"get":[1,"x",{"b":null}]}},` +
		`"components":{"securitySchemes":{"k":{}},"schemas":{"A":{"type":"string"},"B":{"type":"object","properties":{"a":{"$ref":"#/components/schemas/A"}}}}},` +
		`"info":{"title":"t"}}`
	schemas, err := ReadSchemas(strings.NewReader(doc))
	if err != nil {
		t.Fatalf("ReadSchemas: %v", err)
	}
	if len(schemas) != 2 || string(schemas["A"]) != `{"type":"string"}` {
		t.Fatalf("schemas = %v", schemas)
	}
}

func TestReadSchemasComponentsBeforePaths(t *testing.T) {
	doc := `{"components":{"schemas":{"A":{}}},"paths":{"/a":{}}}`
	schemas, err := ReadSchemas(strings.NewReader(doc))
	if err != nil || len(schemas) != 1 {
		t.Fatalf("ReadSchemas = %v, %v", schemas, err)
	}
}

func TestReadSchemasWithoutComponents(t *testing.T) {
	schemas, err := ReadSchemas(strings.NewReader(`{"openapi":"3.0.0","paths":{}}`))
	if err != nil || len(schemas) != 0 {
		t.Fatalf("ReadSchemas = %v, %v", schemas, err)
	}
}

func TestReadSchemasRealDocument(t *testing.T) {
	schemas, err := ReadSchemas(bytes.NewReader(loadFixture(t, "apps_v1")))
	if err != nil {
		t.Fatalf("ReadSchemas: %v", err)
	}
	for _, name := range []string{"io.k8s.api.apps.v1.Deployment", "io.k8s.apimachinery.pkg.apis.meta.v1.ObjectMeta"} {
		if _, ok := schemas[name]; !ok {
			t.Errorf("missing component %s", name)
		}
	}
}

func TestReadSchemasBrokenDocument(t *testing.T) {
	for _, doc := range []string{``, `[]`, `{"components":{"schemas":{"A":{}}`, `{"components":{"schemas":[1]}}`, `{"a":}`} {
		if _, err := ReadSchemas(strings.NewReader(doc)); err == nil {
			t.Errorf("ReadSchemas(%q) succeeded", doc)
		}
	}
}

func TestLimitedReaderReportsItsOwnError(t *testing.T) {
	doc := `{"components":{"schemas":{"A":{"type":"string"}}}}`
	if _, err := ReadSchemas(newLimitedReader(strings.NewReader(doc), int64(len(doc)))); err != nil {
		t.Fatalf("document at the limit: %v", err)
	}
	_, err := ReadSchemas(newLimitedReader(strings.NewReader(doc), int64(len(doc)-1)))
	if !errors.Is(err, ErrDocumentTooLarge) {
		t.Fatalf("document over the limit: %v, want ErrDocumentTooLarge", err)
	}
	// A truncated body is a broken document, not an oversized one.
	_, err = ReadSchemas(newLimitedReader(strings.NewReader(doc[:len(doc)-3]), int64(len(doc))))
	if err == nil || errors.Is(err, ErrDocumentTooLarge) {
		t.Fatalf("truncated document: %v", err)
	}
}

// repeatReader yields chunk count times without holding the result.
type repeatReader struct {
	chunk []byte
	count int
	pos   int
}

func (r *repeatReader) Read(p []byte) (int, error) {
	n := 0
	for n < len(p) && r.count > 0 {
		copied := copy(p[n:], r.chunk[r.pos:])
		n += copied
		r.pos += copied
		if r.pos == len(r.chunk) {
			r.pos = 0
			r.count--
		}
	}
	if n == 0 {
		return 0, io.EOF
	}
	return n, nil
}

// TestReadSchemasDoesNotBufferPaths walks a 32 MiB paths section made of
// empty arrays (tokens that allocate nothing) and checks that the read
// allocates a small fraction of it: decoding paths as one value would put all
// of it in the decoder's buffer.
func TestReadSchemasDoesNotBufferPaths(t *testing.T) {
	const chunks = 32 << 20 / 3
	doc := io.MultiReader(
		strings.NewReader(`{"paths":[`),
		&repeatReader{chunk: []byte("[],"), count: chunks},
		strings.NewReader(`[]],"components":{"schemas":{"A":{"type":"string"}}}}`),
	)
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	schemas, err := ReadSchemas(doc)
	runtime.ReadMemStats(&after)
	if err != nil || len(schemas) != 1 {
		t.Fatalf("ReadSchemas = %v, %v", schemas, err)
	}
	if allocated := after.TotalAlloc - before.TotalAlloc; allocated > 4<<20 {
		t.Fatalf("ReadSchemas allocated %d bytes for a 32 MiB paths section", allocated)
	}
}
