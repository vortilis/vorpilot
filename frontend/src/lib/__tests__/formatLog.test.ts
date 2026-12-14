/**
 * formatLog.test.ts — Unit tests for the xterm log line formatter.
 *
 * Covers the 8-ish combinations of {timestamp?, pod?, container?, stream}
 * plus upstream-ANSI passthrough, the dimmed gap line, line terminator, and
 * empty-message safety.
 */
import { describe, test, expect } from 'vitest'
import { formatLog, type FormatLogOpts } from '../formatLog'
import type { LogEntry } from '@/services/adapters/types'

const OPTS_ALL: FormatLogOpts = { showPodName: true, showContainerName: true }
const OPTS_NONE: FormatLogOpts = { showPodName: false, showContainerName: false }

// Reusable timestamp — ISO so formatLogTimestamp emits HH:MM:SS.mmm.
// Use a fixed offset that matches the test runner's TZ-agnostic expectations:
// formatLogTimestamp uses toLocaleTimeString without a timeZone, so we only
// assert on the millisecond suffix and the presence of the dim ANSI wrapper.
const TS = '2026-05-20T10:00:00.123Z'

const baseEntry: LogEntry = {
  message: 'hello',
  timestamp: TS,
  podName: 'pod-a',
  containerName: 'app',
  stream: 'stdout',
}

describe('formatLog', () => {
  test('renders timestamp + pod + container + message with reset', () => {
    const out = formatLog(baseEntry, OPTS_ALL)
    // Timestamp wrapped in dim ANSI
    expect(out).toContain('\x1b[90m')
    expect(out).toContain('.123\x1b[0m') // ms portion + reset
    // Pod wrapped in blue ANSI
    expect(out).toContain('\x1b[34m[pod-a]\x1b[0m')
    // Container wrapped in green ANSI
    expect(out).toContain('\x1b[32m[app]\x1b[0m')
    // Message body intact
    expect(out).toContain('hello')
  })

  test('omits pod when showPodName=false even if entry has podName', () => {
    const out = formatLog(baseEntry, { showPodName: false, showContainerName: true })
    expect(out).not.toContain('[pod-a]')
    expect(out).toContain('[app]')
  })

  test('omits container when showContainerName=false', () => {
    const out = formatLog(baseEntry, { showPodName: true, showContainerName: false })
    expect(out).toContain('[pod-a]')
    expect(out).not.toContain('[app]')
  })

  test('omits both pod and container when neither is present in entry', () => {
    const entry: LogEntry = { message: 'plain', timestamp: TS }
    const out = formatLog(entry, OPTS_ALL)
    expect(out).not.toContain('[pod')
    expect(out).not.toContain('[app')
    expect(out).toContain('plain')
  })

  test('wraps message in red ANSI when stream=stderr', () => {
    const entry: LogEntry = { ...baseEntry, message: 'oh no', stream: 'stderr' }
    const out = formatLog(entry, OPTS_NONE)
    expect(out).toContain('\x1b[31moh no\x1b[0m')
  })

  test('dims a gap line, not the pod output', () => {
    const entry: LogEntry = { message: '··· skipped ···', timestamp: TS, gap: true }
    expect(formatLog(entry, OPTS_NONE)).toContain('\x1b[90m··· skipped ···\x1b[0m')
  })

  test('does NOT wrap message when stream=stdout', () => {
    const entry: LogEntry = { ...baseEntry, message: 'okay', stream: 'stdout' }
    const out = formatLog(entry, OPTS_NONE)
    // stdout body should be raw — no red wrapper around "okay"
    expect(out).not.toContain('\x1b[31mokay')
  })

  test('passes through upstream ANSI codes in entry.message unchanged', () => {
    const entry: LogEntry = { ...baseEntry, message: '\x1b[1mbold\x1b[0m', stream: 'stdout' }
    const out = formatLog(entry, OPTS_NONE)
    expect(out).toContain('\x1b[1mbold\x1b[0m')
  })

  test('omits timestamp prefix when entry.timestamp is undefined', () => {
    const entry: LogEntry = { message: 'no-ts' }
    const out = formatLog(entry, OPTS_NONE)
    // No dim wrapper (timestamp uses ANSI dim = 90m)
    expect(out).not.toContain('\x1b[90m')
    expect(out).toContain('no-ts')
  })

  test('terminates every line with CRLF', () => {
    const out = formatLog(baseEntry, OPTS_ALL)
    expect(out.endsWith('\r\n')).toBe(true)
  })

  test('handles empty message without crashing', () => {
    const entry: LogEntry = { ...baseEntry, message: '' }
    const out = formatLog(entry, OPTS_ALL)
    // Empty message still produces a valid line ending in \r\n
    expect(out.endsWith('\r\n')).toBe(true)
    // And still includes pod/container affordances
    expect(out).toContain('[pod-a]')
  })

  // Per-line previous-instance marker.
  test('renders per-line marker when entry.fromPrevious=true', () => {
    const out = formatLog(
      { message: 'boom', fromPrevious: true },
      OPTS_NONE,
    )
    expect(out).toContain('↩ prev') // dim marker present
  })

  test('no marker when entry.fromPrevious=false', () => {
    const base: LogEntry = { message: 'hello' }
    // fromPrevious:false must be byte-identical to omitting the field entirely.
    expect(formatLog({ ...base, fromPrevious: false }, OPTS_NONE)).toBe(formatLog(base, OPTS_NONE))
    expect(formatLog({ ...base, fromPrevious: false }, OPTS_NONE)).not.toContain('↩ prev')
  })

  // The marker is prepended as the FIRST part
  // (before timestamp), and must coexist with the full prefix set + stderr
  // body without swallowing or reordering the other affordances.
  test('prepends the prev marker before the timestamp', () => {
    const out = formatLog({ ...baseEntry, fromPrevious: true }, OPTS_ALL)
    // Marker comes before the dim timestamp wrapper in the rendered string.
    expect(out.indexOf('↩ prev')).toBeLessThan(out.indexOf('.123'))
  })

  test('marker coexists with pod, container and stderr body', () => {
    const entry: LogEntry = { ...baseEntry, message: 'crashed', stream: 'stderr', fromPrevious: true }
    const out = formatLog(entry, OPTS_ALL)
    expect(out).toContain('↩ prev')
    expect(out).toContain('\x1b[34m[pod-a]\x1b[0m')
    expect(out).toContain('\x1b[32m[app]\x1b[0m')
    expect(out).toContain('\x1b[31mcrashed\x1b[0m')
    expect(out.endsWith('\r\n')).toBe(true)
  })
})
