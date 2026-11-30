// startupTrace.ts — the frontend half of the startup trace (Go half:
// backend/startuptrace.go).
//
// Emits one flat line per probe, sharing the [STARTUP] prefix and the offset +
// absolute-timestamp shape used on the Go side, so both halves grep and sort
// together:
//
//   [STARTUP] D3 after-mount +512.480ms abs=2026-08-22T21:12:20.512480Z
//
// TIME BASE. `performance.timeOrigin + performance.now()` rather than
// `Date.now()`: the offset then comes from a monotonic clock (immune to system
// clock adjustment mid-boot) and shares its zero with `navigationStart`, so
// D-offsets are directly comparable to the document's own timeline. The absolute
// field exists to stitch against the Go clock.
//
// TRANSPORT. Probes travel as ordinary console.log, which the debug logger
// forwards to Go over the Wails binding — the same channel this trace is
// measuring. That is deliberate: the timestamp is taken in JS BEFORE the call, so
// transport delay cannot corrupt it, and the difference between the JS timestamp
// in the message and the Go timestamp the log file prefixes it with is itself a
// measurement of that delay. Boot already emits dozens of console.log lines, so
// ten more do not meaningfully perturb what they measure.
//
// Every probe is also kept in `window.__startupTrace`, so a run that hangs before
// its output reaches disk can still be dumped from DevTools.

export interface StartupProbeRecord {
  id: string
  label: string
  /** Wall-clock milliseconds since the Unix epoch (timeOrigin + now). */
  at: number
  /** Milliseconds since timeOrigin — the document's own zero. */
  offset: number
}

const records: StartupProbeRecord[] = []

declare global {
  interface Window {
    __startupTrace?: StartupProbeRecord[]
  }
}

if (typeof window !== 'undefined') {
  window.__startupTrace = records
}

/**
 * Render an epoch-milliseconds value as RFC3339 with microsecond digits.
 *
 * `toISOString()` truncates at milliseconds; the sub-millisecond part carries the
 * fractional component of `performance.now()` and is what makes two probes a few
 * hundred microseconds apart distinguishable.
 */
function absIso(epochMs: number): string {
  const whole = Math.floor(epochMs)
  const micros = Math.floor((epochMs - whole) * 1000)
  return new Date(whole).toISOString().replace('Z', `${String(micros).padStart(3, '0')}Z`)
}

/** Record and emit a probe stamped with an explicit moment. */
export function startupProbeAt(id: string, label: string, at: number, extra?: string): void {
  const offset = at - performance.timeOrigin
  records.push({ id, label, at, offset })
  console.log(
    `[STARTUP] ${id} ${label} +${offset.toFixed(3)}ms abs=${absIso(at)}${extra ? ` ${extra}` : ''}`
  )
}

/** Record and emit a probe stamped with the current moment. */
export function startupProbe(id: string, label: string, extra?: string): void {
  startupProbeAt(id, label, performance.timeOrigin + performance.now(), extra)
}

/**
 * D0 — the document's own zero.
 *
 * `timeOrigin` is when the WebView began this navigation. Against the Go-side C1
 * (window created, WebView2 embedded) it brackets the interval that is pure
 * webview bring-up, and it is the anchor every other D-offset is relative to.
 */
export function markTimeOrigin(): void {
  startupProbeAt('D0', 'time-origin', performance.timeOrigin)
}

/** Dump the collected probes — for pasting out of DevTools when a run hangs. */
export function dumpStartupTrace(): string {
  return records
    .map((r) => `[STARTUP] ${r.id} ${r.label} +${r.offset.toFixed(3)}ms abs=${absIso(r.at)}`)
    .join('\n')
}
