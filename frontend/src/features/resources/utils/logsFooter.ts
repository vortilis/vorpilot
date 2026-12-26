/**
 * logsFooter — what the logs panel says below the lines: how many there are, and
 * which of them the view does not show whole or at all.
 */

/** What of the lines the terminal does not show (LogsTerminal). */
export interface LogsTerminalView {
  /** Without wrap: lines longer than `limit` columns, cut there. */
  cut: number
  limit: number
  /** With wrap: only the last so many lines can be scrolled to. Null: all. */
  held: number | null
}

const number = (value: number) => value.toLocaleString('en-US')
const lines = (count: number, kind = '') => `${number(count)} ${kind}${count === 1 ? 'line' : 'lines'}`

/**
 * With a full buffer the log may have older lines that were not loaded: the
 * count is of the last ones, and the filter has not looked at the others.
 */
export function logsCount(count: number, olderMayExist: boolean, filtered: boolean): string {
  if (!filtered) return olderMayExist ? `last ${lines(count)}` : lines(count)
  return lines(count, 'matching ') + (olderMayExist ? ', older ones may not be loaded' : '')
}

export function logsViewNote({ cut, limit, held }: LogsTerminalView): string {
  if (cut > 0) return `${lines(cut)} cut at ${number(limit)} characters, Wrap shows ${cut === 1 ? 'it' : 'them'} whole`
  if (held !== null) return `too long to show at once: the view holds the last ${number(held)}`
  return ''
}
