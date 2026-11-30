// Package resourceschema extracts the schema of one kind from a cluster's
// OpenAPI v3 document for the create form.
//
// read.go streams the document: it keeps only components.schemas, one raw
// entry per component, and walks everything else (paths come first and are
// most of the document) token by token, so the heap holds the schemas section
// rather than the whole document or a map[string]any of it.
package resourceschema

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

// ErrDocumentTooLarge reports a document longer than the configured limit.
// It is returned by the reader itself, so it stays distinguishable from a
// truncated body (which the decoder reports as an unexpected EOF).
var ErrDocumentTooLarge = errors.New("OpenAPI document exceeds the size limit")

// limitedReader passes at most max bytes through and fails with
// ErrDocumentTooLarge as soon as the source has one byte more. io.LimitReader
// would return io.EOF there and an oversized document would read as a broken
// one.
type limitedReader struct {
	r    io.Reader
	max  int64
	read int64
}

func newLimitedReader(r io.Reader, max int64) *limitedReader {
	return &limitedReader{r: r, max: max}
}

func (l *limitedReader) Read(p []byte) (int, error) {
	if l.read > l.max {
		return 0, ErrDocumentTooLarge
	}
	if room := l.max + 1 - l.read; int64(len(p)) > room {
		p = p[:room]
	}
	n, err := l.r.Read(p)
	l.read += int64(n)
	if l.read > l.max {
		return n - int(l.read-l.max), ErrDocumentTooLarge
	}
	return n, err
}

// ReadSchemas returns the entries of components.schemas of an OpenAPI v3
// document, each as the raw JSON of that component. Every other key is
// skipped without buffering it. A document without components.schemas yields
// an empty map.
func ReadSchemas(r io.Reader) (map[string]json.RawMessage, error) {
	dec := json.NewDecoder(r)
	schemas := map[string]json.RawMessage{}
	if err := expectDelim(dec, '{'); err != nil {
		return nil, err
	}
	for dec.More() {
		key, err := readKey(dec)
		if err != nil {
			return nil, err
		}
		if key != "components" {
			if err := skipValue(dec); err != nil {
				return nil, err
			}
			continue
		}
		if err := readComponents(dec, schemas); err != nil {
			return nil, err
		}
	}
	if err := expectDelim(dec, '}'); err != nil {
		return nil, err
	}
	return schemas, nil
}

// readComponents reads the components object, keeping its schemas.
func readComponents(dec *json.Decoder, schemas map[string]json.RawMessage) error {
	if err := expectDelim(dec, '{'); err != nil {
		return err
	}
	for dec.More() {
		key, err := readKey(dec)
		if err != nil {
			return err
		}
		if key != "schemas" {
			if err := skipValue(dec); err != nil {
				return err
			}
			continue
		}
		if err := readSchemaEntries(dec, schemas); err != nil {
			return err
		}
	}
	return expectDelim(dec, '}')
}

// readSchemaEntries reads the schemas object one component at a time, so the
// decoder buffers only the entry it is on.
func readSchemaEntries(dec *json.Decoder, schemas map[string]json.RawMessage) error {
	if err := expectDelim(dec, '{'); err != nil {
		return err
	}
	for dec.More() {
		name, err := readKey(dec)
		if err != nil {
			return err
		}
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return err
		}
		schemas[name] = raw
	}
	return expectDelim(dec, '}')
}

// skipValue consumes the next value token by token. dec.Decode would read
// the whole value into the decoder's buffer first, which for paths is most of
// the document.
func skipValue(dec *json.Decoder) error {
	depth := 0
	for {
		tok, err := dec.Token()
		if err != nil {
			return err
		}
		switch tok {
		case json.Delim('{'), json.Delim('['):
			depth++
		case json.Delim('}'), json.Delim(']'):
			depth--
		}
		if depth == 0 {
			return nil
		}
	}
}

func readKey(dec *json.Decoder) (string, error) {
	tok, err := dec.Token()
	if err != nil {
		return "", err
	}
	key, ok := tok.(string)
	if !ok {
		return "", fmt.Errorf("OpenAPI document: expected an object key, got %v", tok)
	}
	return key, nil
}

func expectDelim(dec *json.Decoder, want json.Delim) error {
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	if tok != want {
		return fmt.Errorf("OpenAPI document: expected %q, got %v", want, tok)
	}
	return nil
}
