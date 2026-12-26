// yamltext_test.go — every character a text of an object can hold reads back
// from YAML and from the JSON given to a YAML reader; ordinary values are
// written as sigs.k8s.io/yaml writes them.
package yamltext

import (
	"encoding/json"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/yaml"
)

func TestEveryCharacterReadsBack(t *testing.T) {
	for char := rune(0); char <= 0x10000; char++ {
		if !utf8.ValidRune(char) {
			continue
		}
		want := map[string]string{"text": "a " + string(char) + " b\n\tc", "k" + string(char): "v"}

		written, err := Marshal(want)
		require.NoErrorf(t, err, "U+%04X", char)
		var fromYAML map[string]string
		require.NoErrorf(t, yaml.Unmarshal(written, &fromYAML), "U+%04X", char)
		require.Equalf(t, want, fromYAML, "U+%04X", char)

		// As the API server reads the body of a server-side apply.
		data, err := json.Marshal(want)
		require.NoError(t, err)
		var fromJSON map[string]string
		require.NoErrorf(t, yaml.Unmarshal(EscapeJSON(data), &fromJSON), "U+%04X", char)
		require.Equalf(t, want, fromJSON, "U+%04X", char)
	}
}

// The web UI reads YAML 1.2, where a separator is no line break: it must never
// see one as it is, with the next line's indent after it.
func TestSeparatorsAreEscaped(t *testing.T) {
	want := map[string]any{
		"word": "a\u2028b", "paragraph": "a\u2029b", "lines": "a\u2028b\nc\n", "key\u2028": "v",
		"typed": `a\u2028b \\u2028 \L`, "emoji": "😀\u2028😀",
	}
	written, err := Marshal(want)
	require.NoError(t, err)
	assert.False(t, hasSeparator(written), string(written))
	assert.Contains(t, string(written), `word: "a\Lb"`)
	assert.Contains(t, string(written), `paragraph: "a\Pb"`)
	var got map[string]any
	require.NoError(t, yaml.Unmarshal(written, &got))
	assert.Equal(t, want, got)

	// A text that holds the stand-in, or its escape, still reads back here.
	for _, text := range []string{"a\u2028b\U0001FFFE", `a` + "\u2028" + `b\U0001FFFE`} {
		written, err := Marshal(text)
		require.NoError(t, err)
		var back string
		require.NoError(t, yaml.Unmarshal(written, &back))
		assert.Equal(t, text, back)
	}
}

func TestEscapeJSON(t *testing.T) {
	assert.Equal(t, `{"a":"\u0090\u0085x\u007f","\u2028":"é😀 \uffff"}`, string(EscapeJSON([]byte("{\"a\":\"\u0090\u0085x\u007F\",\"\u2028\":\"é😀 \uFFFF\"}"))))
	plain := []byte(`{"a":"é 😀 日本 ` + "\u00A0" + `","n":1.5}`)
	assert.Same(t, &plain[0], &EscapeJSON(plain)[0], "nothing to escape, nothing copied")
	assert.Empty(t, EscapeJSON(nil))
	assert.Equal(t, "\xC2", string(EscapeJSON([]byte("\xC2"))), "a cut character is left alone")
}

func TestMarshalIsTheLibrarysForOrdinaryValues(t *testing.T) {
	value := map[string]any{
		"yes": "yes", "octal": "0644", "n": 3, "big": int64(9007199254740993), "f": 1.5, "null": nil, "on": true,
		"block": "a\n\tb\n", "list": []any{"x", map[string]any{"k": "<&>"}}, "empty": map[string]any{},
	}
	want, err := yaml.Marshal(value)
	require.NoError(t, err)
	got, err := Marshal(value)
	require.NoError(t, err)
	assert.Equal(t, string(want), string(got))
	_, err = Marshal(make(chan int))
	assert.Error(t, err)
}
