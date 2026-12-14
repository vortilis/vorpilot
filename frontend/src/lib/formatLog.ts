/**
 * formatLog — Convert a LogEntry into a single ANSI-tagged terminal line.
 *
 * Used by LogsTerminal.vue to write log entries through xtermLogsStore.
 * Color choices match xterm Color16 palette so the theme-coupled ITheme
 * renders them correctly across all four app themes.
 *
 * Output ends with "\r\n" (xterm convention).
 * log.message is passed through unchanged — upstream ANSI codes preserved.
 */
import type { LogEntry } from '@/services/adapters/types'
// formatLogTimestamp lives in format-utils; reused here, not reimplemented.
import { formatLogTimestamp } from '@/lib/format-utils'

const ANSI = {
  reset: '\x1b[0m',
  dim:   '\x1b[90m',   // bright black / grey — timestamp prefix
  blue:  '\x1b[34m',   // pod name
  green: '\x1b[32m',   // container name
  red:   '\x1b[31m',   // stderr message body
} as const

export interface FormatLogOpts {
  showPodName: boolean
  showContainerName: boolean
}

export function formatLog(entry: LogEntry, opts: FormatLogOpts): string {
  const parts: string[] = []

  // Per-line previous-instance marker (stateless, per-entry). Robust under
  // multi-pod interleaving — no transition/boundary state needed. Reuses
  // ANSI.dim (no new raw color). English-only label.
  if (entry.fromPrevious) {
    parts.push(`${ANSI.dim}↩ prev${ANSI.reset}`)
  }

  if (entry.timestamp) {
    parts.push(`${ANSI.dim}${formatLogTimestamp(entry.timestamp)}${ANSI.reset}`)
  }
  if (opts.showPodName && entry.podName) {
    parts.push(`${ANSI.blue}[${entry.podName}]${ANSI.reset}`)
  }
  if (opts.showContainerName && entry.containerName) {
    parts.push(`${ANSI.green}[${entry.containerName}]${ANSI.reset}`)
  }

  // Message body — dim for the client's own gap line (it is not the pod's
  // output), red if stderr, otherwise passed through (upstream ANSI codes
  // inside `entry.message` rendered natively by xterm).
  const body = entry.gap
    ? `${ANSI.dim}${entry.message}${ANSI.reset}`
    : entry.stream === 'stderr'
      ? `${ANSI.red}${entry.message}${ANSI.reset}`
      : entry.message
  parts.push(body)

  return parts.join(' ') + '\r\n'
}
