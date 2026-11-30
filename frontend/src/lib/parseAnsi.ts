// parseAnsi.ts — ANSI escape-code helpers for log rendering.
//
// Since the xterm.js migration, the only consumer is useResourceLogs:
// it needs plain text so the regex filter matches what the user reads, not the
// raw SGR-tagged stream. The HTML-side helpers (ansiToHtml, highlightInHtml)
// served the old VirtualLogsList/LogLine pair and were deleted —
// the `ansi_up` dep with them.

/** Strip all ANSI escape codes, returning plain text. */
export function stripAnsi(text: string): string {
  // Matches: ESC[ ... m  (SGR sequences — colors, bold, reset, etc.)
  // Also handles 8-bit/24-bit: \x1b[38;5;123m, \x1b[38;2;r;g;bm
  return text.replace(/\x1b\[[0-9;]*m/g, '')
}
