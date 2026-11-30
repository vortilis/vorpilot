// notes_test.go — desktopNotes keeps the Desktop subsections of a release's
// text and drops Server CE's, the download links and the images.
package updater

import "testing"

func TestDesktopNotes(t *testing.T) {
	release := "### Server CE — added\n\n- Chart repository.\n\n" +
		"### Desktop — changed\n\n- Logs in the platform's place.\n\n" +
		"### Desktop and Server CE — fixed\n\n- A table shows at once.\n\n" +
		"## Desktop\n\n- macOS: [vorpilot-darwin-arm64.dmg](https://example.com)\n\n" +
		"## Server CE\n\nImages:\n- ghcr.io/vortilis/vorpilot-scout-ce:1.2.3\n"
	tests := []struct {
		name, body, want string
	}{
		{
			name: "only the Desktop subsections, up to the first ## heading",
			body: release,
			want: "### Desktop — changed\n\n- Logs in the platform's place.\n\n" +
				"### Desktop and Server CE — fixed\n\n- A table shows at once.",
		},
		{
			name: "a release without Desktop entries",
			body: "### Server CE — fixed\n\n- A chart value.\n\n## Server CE\n\nImages:\n",
			want: "",
		},
		{
			name: "an empty text",
			body: "",
			want: "",
		},
		{
			name: "headings inside a code block are entries",
			body: "### Desktop — added\n\n```\n### Server CE — not a heading\n## nor this\n```\n- More.\n\n### Server CE — added\n\n- CE only.",
			want: "### Desktop — added\n\n```\n### Server CE — not a heading\n## nor this\n```\n- More.",
		},
		{
			name: "Windows line endings",
			body: "### Desktop — fixed\r\n\r\n- A fix.\r\n\r\n## Desktop\r\n",
			want: "### Desktop — fixed\n\n- A fix.",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := desktopNotes(tt.body); got != tt.want {
				t.Errorf("desktopNotes() =\n%q\nwant\n%q", got, tt.want)
			}
		})
	}
}
