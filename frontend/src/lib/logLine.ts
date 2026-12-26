// logLine.ts - How many columns a log line takes in the terminal, and where it
// is cut when it takes too many.
//
// Without wrap one log line is one row. The terminal cannot be as wide as the
// longest line there is: it draws on a canvas of its whole width, a browser
// gives a canvas a limited number of pixels and stretches it beyond that, and
// the text gets blurred. So a longer line is cut, and ends with an ellipsis.
import { Unicode11Addon } from '@xterm/addon-unicode11'
import type { Terminal } from '@xterm/xterm'

const ELLIPSIS = '…'

/** The most rows kept: more make the search slow and take tens of megabytes. */
export const MAX_ROWS = 30_000

/** The terminal grows by this many columns, not by one with every longer line. */
const COLUMN_STEP = 50

// One token: an escape sequence (CSI, OSC, or a short one as `tput sgr0` sends),
// a run of printable ASCII, or a character.
const TOKENS =
  /\x1b\[[0-?]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)|\x1b[ -/]+[0-~]|\x1b[0-Z\\^-~]|[\x20-\x7e]+|[^]/gu
// What still counts after the cut: colours, and the end of a link.
const LASTING = /\x1b\[[\d;:]*m|\x1b\]8;[^\x07\x1b]*(?:\x07|\x1b\\)/g

/** The width of a character as the terminal has it: its own Unicode 11 table. */
const charWidth = ((): (code: number) => number => {
  let width: (code: number) => number = () => 1
  const register = (provider: { wcwidth(code: number): number }) => {
    width = code => provider.wcwidth(code)
  }
  new Unicode11Addon().activate({ unicode: { register } } as unknown as Terminal)
  return code => width(code)
})()

export interface FittedLine {
  text: string
  /** Columns the line takes, up to the limit when it is cut. */
  width: number
  cut: boolean
  /**
   * The widths of its parts when carriage returns divide it (a progress bar):
   * with wrap every part that is too wide moves the next one a row down.
   */
  parts?: number[]
}

/** How many rows the line takes with wrap. */
export function rowsOf({ width, parts }: Pick<FittedLine, 'width' | 'parts'>, cols: number): number {
  const below = (part: number) => Math.max(0, Math.ceil(part / cols) - 1)
  return 1 + (parts ? parts.reduce((rows, part) => rows + below(part), 0) : below(width))
}

/**
 * Cuts a line, given without its line break, to at most `limit` columns, the
 * ellipsis included. Colours that begin or end behind the cut stay in force for
 * the lines below, as if the line were whole.
 */
export function fitLine(text: string, limit = Infinity): FittedLine {
  let column = 0
  let width = 0
  let keep = 0 // what stays before an ellipsis
  let kept = true // it still grows
  let part = 0
  let parts: number[] | undefined
  for (const { 0: token, index } of text.matchAll(TOKENS)) {
    const start = column
    const code = token.codePointAt(0)!
    if (code >= 0x20 && code < 0x7f) column += token.length
    else if (token === '\t') column += 8 - (column % 8)
    else if (token === '\b') column = Math.max(0, column - 1)
    else if (token === '\r' || token === '\n') {
      column = 0
      ;(parts ??= []).push(part)
      part = 0
    } else if (code >= 0xa0) column += charWidth(code)
    part = Math.max(part, column)

    if (column < limit) {
      if (column < start) kept = true
      if (kept) keep = index + token.length
    } else if (kept) {
      kept = false
      if (token.length > 1 && code < 0x7f) keep = index + limit - 1 - start
    }
    if (column > limit) {
      const lasting = text.slice(keep).match(LASTING)?.join('') ?? ''
      return { text: text.slice(0, keep) + ELLIPSIS + lasting, width: limit, cut: true }
    }
    width = Math.max(width, column)
  }
  return parts ? { text, width, cut: false, parts: [...parts, part] } : { text, width, cut: false }
}

/**
 * Columns of a terminal without wrap: as many as the longest line needs, never
 * fewer than the view has and never more than can be drawn sharp.
 */
export function noWrapColumns(needed: number, inView: number, limit: number): number {
  if (needed <= inView) return inView
  return Math.max(inView, Math.min(limit, Math.ceil(needed / COLUMN_STEP) * COLUMN_STEP))
}
