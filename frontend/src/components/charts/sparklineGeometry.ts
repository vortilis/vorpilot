/**
 * sparklineGeometry.ts — the geometry of Sparkline.vue, kept pure
 * for tests: the vertical scale over the values and their references, a line
 * broken at gaps (a point between two gaps becomes a dot), stepped or flat
 * reference lines, marker and shading positions, and the point under the
 * pointer. Coordinates are in a width × height box, y down.
 */

/** A dashed reference over a chart: over time (values) or one value now. */
export interface SparklineReference {
  label: string
  tone: 'request' | 'limit' | 'capacity' | 'quota'
  values?: (number | null)[]
  value?: number
}

/** A mark at a time (a restart; an OOM kill in the error color). */
export interface SparklineMarker {
  atMs: number
  label: string
  oom: boolean
}

/** A chart time: the clock time within the last day, else the date too. */
export function formatChartTime(ms: number, nowMs = Date.now()): string {
  const at = new Date(ms)
  return nowMs - ms < 24 * 3600 * 1000
    ? at.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })
    : at.toLocaleString([], { month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit' })
}

export interface SparklineBox {
  width: number
  height: number
  /** Headroom above the highest value, as a fraction of it. */
  headroom: number
}

export interface SparklineInput {
  values: (number | null)[]
  /** Reference lines: over time, or one value. */
  references: { values?: (number | null)[]; value?: number }[]
}

export interface SparklineGeometry {
  /** The top of the scale (≥ every value and reference); 0 when nothing to draw. */
  yMax: number
  /** SVG path of the line, broken at gaps. */
  path: string
  /** Points with no neighbour on either side: drawn as dots. */
  dots: { x: number; y: number }[]
  /** One path per reference, same order as the input. */
  references: string[]
}

/** x of point i of n across width (a single point sits in the middle). */
export function xAt(i: number, n: number, width: number): number {
  return n <= 1 ? width / 2 : (i / (n - 1)) * width
}

function yAt(v: number, yMax: number, height: number): number {
  return yMax <= 0 ? height : height - (v / yMax) * height
}

function round(v: number): number {
  return Math.round(v * 100) / 100
}

/** The line through values, broken at nulls; isolated points come back as dots. */
function linePath(values: (number | null)[], yMax: number, box: SparklineBox): { path: string; dots: { x: number; y: number }[] } {
  const n = values.length
  const parts: string[] = []
  const dots: { x: number; y: number }[] = []
  for (let i = 0; i < n; i++) {
    const v = values[i]
    if (v === null) continue
    const x = round(xAt(i, n, box.width))
    const y = round(yAt(v, yMax, box.height))
    const startsRun = i === 0 || values[i - 1] === null
    const endsRun = i === n - 1 || values[i + 1] === null
    if (startsRun && endsRun) {
      dots.push({ x, y })
      continue
    }
    parts.push(`${startsRun ? 'M' : 'L'}${x} ${y}`)
  }
  return { path: parts.join(' '), dots }
}

export function sparklineGeometry(input: SparklineInput, box: SparklineBox): SparklineGeometry {
  let top = 0
  const consider = (v: number | null | undefined) => {
    if (typeof v === 'number' && Number.isFinite(v) && v > top) top = v
  }
  input.values.forEach(consider)
  for (const ref of input.references) {
    consider(ref.value)
    ref.values?.forEach(consider)
  }
  const yMax = top > 0 ? top * (1 + box.headroom) : 0
  const line = linePath(input.values, yMax, box)
  const references = input.references.map(ref => {
    if (ref.values) return linePath(ref.values, yMax, box).path
    if (ref.value === undefined) return ''
    const y = round(yAt(ref.value, yMax, box.height))
    return `M0 ${y} L${box.width} ${y}`
  })
  return { yMax, path: line.path, dots: line.dots, references }
}

/** x of a time within [startMs, startMs + (n-1)·stepMs]; null when outside. */
export function xAtTime(atMs: number, startMs: number, stepMs: number, n: number, width: number): number | null {
  const endMs = startMs + (n - 1) * stepMs
  if (n < 1 || stepMs <= 0 || atMs < startMs || atMs > endMs) return null
  return n <= 1 ? width / 2 : ((atMs - startMs) / (endMs - startMs)) * width
}

/** Index of the point nearest to a pointer at x. */
export function indexAtX(x: number, n: number, width: number): number {
  if (n <= 1 || width <= 0) return 0
  return Math.min(n - 1, Math.max(0, Math.round((x / width) * (n - 1))))
}
