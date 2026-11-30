// notes.go — the Desktop app's part of a release's text.
//
// One release carries Server CE and the Desktop app, so its text
// (.github/scripts/release-body.sh) is the CHANGELOG section of the version —
// ### subsections for Server CE, the Desktop app and both — followed by ##
// sections with the download links and the images. The app shows only what
// concerns it: the ### Desktop … subsections (Desktop, Desktop and Server CE)
// above the first ## heading.
package updater

import "strings"

// desktopNotes returns the ### Desktop … subsections of a release's text, in
// their order, each with its entries, or "" when it has none. Headings inside
// fenced code blocks do not count.
func desktopNotes(body string) string {
	var kept []string
	keep := false
	fenced := false
	for _, line := range strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n") {
		if isFence(line) {
			fenced = !fenced
		} else if !fenced {
			if strings.HasPrefix(line, "## ") {
				break // the notes end where the release's other sections begin
			}
			if strings.HasPrefix(line, "### ") {
				keep = strings.HasPrefix(line, "### Desktop")
			}
		}
		if keep {
			kept = append(kept, line)
		}
	}
	return strings.TrimSpace(strings.Join(kept, "\n"))
}

// isFence reports whether line opens or closes a fenced code block.
func isFence(line string) bool {
	trimmed := strings.TrimLeft(line, " \t")
	return strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~")
}
