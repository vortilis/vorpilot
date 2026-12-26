// Package yamltext writes values as YAML, and JSON a YAML reader takes, whatever
// characters their texts hold.
//
// JSON may hold DEL, the C1 controls, U+FFFE and U+FFFF as they are; a YAML
// reader refuses them, and takes U+0085 and the line and paragraph separators
// for line breaks. Two readers of ours are given JSON: sigs.k8s.io/yaml.Marshal,
// which goes through JSON and reads it back as YAML, and the API server, which
// reads the body of a server-side apply as YAML.
package yamltext

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"sigs.k8s.io/yaml"
)

// Marshal is sigs.k8s.io/yaml.Marshal for any text, read the same by YAML 1.1
// readers (the hub, kubectl) and YAML 1.2 readers (the web UI).
func Marshal(value any) ([]byte, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return nil, fmt.Errorf("error marshaling into JSON: %w", err)
	}
	data = EscapeJSON(data)
	out, err := yaml.JSONToYAML(data)
	if err != nil || !hasSeparator(out) {
		return out, err
	}
	return marshalSeparators(data, out)
}

// Characters the library always writes escaped, in double quotes. Unicode
// reserves them for uses like this one: no text has them.
const (
	lineStandIn      = "\U0001FFFE"
	paragraphStandIn = "\U0001FFFF"
)

var (
	// The first pair steps over an escaped backslash: `\\u2028` is no separator.
	toStandIns   = strings.NewReplacer(`\\`, `\\`, `\u2028`, lineStandIn, `\u2029`, paragraphStandIn)
	fromStandIns = strings.NewReplacer(`\U0001FFFE`, `\L`, `\U0001FFFF`, `\P`)
)

func hasSeparator(text []byte) bool {
	return bytes.Contains(text, []byte("\u2028")) || bytes.Contains(text, []byte("\u2029"))
}

// marshalSeparators writes data, JSON from EscapeJSON, with every line and
// paragraph separator escaped. The library writes one between two words as it
// is, a line break with the next line's indent after it: YAML 1.2 has no such
// break and reads the indent as spaces of the text. plain is what the library
// writes; it stays for a text that holds the stand-ins.
func marshalSeparators(data, plain []byte) ([]byte, error) {
	text := string(data)
	for _, taken := range []string{lineStandIn, paragraphStandIn, "0001FFFE", "0001FFFF"} {
		if strings.Contains(text, taken) {
			return plain, nil
		}
	}
	out, err := yaml.JSONToYAML([]byte(toStandIns.Replace(text)))
	if err != nil {
		return nil, err
	}
	return []byte(fromStandIns.Replace(string(out))), nil
}

// EscapeJSON returns data, valid JSON, with the characters YAML does not take
// as they are written as \uXXXX: the same JSON. Without any, it is data itself.
func EscapeJSON(data []byte) []byte {
	var out []byte
	done := 0
	for i := 0; i < len(data); {
		char, size := refused(data[i:])
		if size == 0 {
			i++
			continue
		}
		out = append(out, data[done:i]...)
		out = fmt.Appendf(out, `\u%04x`, char)
		i += size
		done = i
	}
	if out == nil {
		return data
	}
	return append(out, data[done:]...)
}

// refused is the character to escape data starts with and its length in UTF-8;
// 0, 0 when it starts with none.
func refused(data []byte) (char rune, size int) {
	switch {
	case data[0] == 0x7F:
		return 0x7F, 1
	case data[0] == 0xC2 && len(data) > 1 && data[1] >= 0x80 && data[1] <= 0x9F:
		return rune(data[1]), 2
	case data[0] < 0xE2 || len(data) < 3:
		return 0, 0
	}
	switch string(data[:3]) {
	case "\u2028":
		return 0x2028, 3
	case "\u2029":
		return 0x2029, 3
	case "\uFEFF":
		return 0xFEFF, 3
	case "\uFFFE":
		return 0xFFFE, 3
	case "\uFFFF":
		return 0xFFFF, 3
	}
	return 0, 0
}
