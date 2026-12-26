/**
 * sparklineGeometry.ts — the geometry of Sparkline.vue, kept pure for tests:
 * the vertical scale over the values and their references, one bar per point
 * (none for a gap), stepped or flat reference lines, marker and shading
 * positions, and the point under the pointer. Coordinates are in a
 * width × height box, y down.
 *
 * Time runs in slots: point i of n owns the slot [i·w/n, (i+1)·w/n] and sits
 * at its middle, so a bar, a step of a reference and a mark at a point's time
 * line up. A bar leaves a fixed share of its slot free as the gap between
 * bars: the slot width in pixels is not known here (the SVG stretches), so
 * the gap is a share, the same in every window.
 */

/** A dashed reference over a chart: over time (values) or one value now. */
export interface SparklineReference {
  label: string
  tone: 'request' | 'limit' | 'capacity' | 'quota'
  values?: (number | null)[]
  value?: number
}

/** How a reference is drawn, on the chart and in a legend. */
export const REFERENCE_STROKES: Record<SparklineReference['tone'], { stroke: string; dash: string }> = {
  request: { stroke: 'var(--muted-foreground)', dash: '4 3' },
  limit: { stroke: 'var(--color-status-error)', dash: '4 3' },
  capacity: { stroke: 'var(--muted-foreground)', dash: '2 2' },
  quota: { stroke: 'var(--chart-5)', dash: '6 3' },
}

/** Headroom of a chart above its highest value, as a fraction of it. */
export const HEADROOM = 0.1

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
  /** The share of a slot left free between bars (0 – bars touch). */
  gap: number
}

export interface SparklineInput {
  values: (number | null)[]
  /** Reference lines: over time, or one value. */
  references: { values?: (number | null)[]; value?: number }[]
  /** Points whose bars are drawn apart, in a paler color. */
  pale?: number[]
}

export interface SparklineGeometry {
  /** The top of the scale (≥ every value and reference); 0 when nothing to draw. */
  yMax: number
  /** SVG path of the bars, one closed rectangle per point with a value. */
  bars: string
  /** The same for the pale points. */
  paleBars: string
  /** One path per reference, same order as the input. */
  references: string[]
}

/** A bar's rectangle. */
export interface SparklineBar {
  x: number
  y: number
  width: number
  height: number
}

/** The width of one point's slot. */
function slotWidth(n: number, width: number): number {
  return n <= 0 ? width : width / n
}

/** x of point i of n: the middle of its slot. */
export function xAt(i: number, n: number, width: number): number {
  return (i + 0.5) * slotWidth(n, width)
}

function yAt(v: number, yMax: number, height: number): number {
  return yMax <= 0 ? height : height - (v / yMax) * height
}

function round(v: number): number {
  return Math.round(v * 100) / 100
}

/** The bar of point i, or null for a gap (no value, or nothing to scale to). */
export function barAt(values: (number | null)[], i: number, yMax: number, box: SparklineBox): SparklineBar | null {
  const v = values[i]
  if (v === null || v === undefined || !Number.isFinite(v) || yMax <= 0) return null
  const slot = slotWidth(values.length, box.width)
  const free = slot * Math.min(Math.max(box.gap, 0), 0.9)
  const y = round(yAt(Math.max(v, 0), yMax, box.height))
  return { x: round(i * slot + free / 2), y, width: round(slot - free), height: round(box.height - y) }
}

/** A reference over time as steps across the points' slots, broken at gaps. */
function stepPath(values: (number | null)[], yMax: number, box: SparklineBox): string {
  const n = values.length
  const slot = slotWidth(n, box.width)
  const parts: string[] = []
  for (let i = 0; i < n; i++) {
    const v = values[i]
    if (v === null) continue
    const y = round(yAt(v, yMax, box.height))
    const startsRun = i === 0 || values[i - 1] === null
    parts.push(`${startsRun ? 'M' : 'L'}${round(i * slot)} ${y}`, `L${round((i + 1) * slot)} ${y}`)
  }
  return parts.join(' ')
}

/** The top of the scale; 0 when there is nothing to draw. */
export function scaleTop(input: SparklineInput, headroom: number): number {
  let top = 0
  const consider = (v: number | null | undefined) => {
    if (typeof v === 'number' && Number.isFinite(v) && v > top) top = v
  }
  input.values.forEach(consider)
  for (const ref of input.references) {
    consider(ref.value)
    ref.values?.forEach(consider)
  }
  return top > 0 ? top * (1 + headroom) : 0
}

export function sparklineGeometry(input: SparklineInput, box: SparklineBox): SparklineGeometry {
  const yMax = scaleTop(input, box.headroom)
  const pale = new Set(input.pale)
  const bars: string[] = []
  const paleBars: string[] = []
  for (let i = 0; i < input.values.length; i++) {
    const bar = barAt(input.values, i, yMax, box)
    if (bar) (pale.has(i) ? paleBars : bars).push(`M${bar.x} ${bar.y} h${bar.width} V${box.height} h${-bar.width} Z`)
  }
  const references = input.references.map(ref => {
    if (ref.values) return stepPath(ref.values, yMax, box)
    if (ref.value === undefined) return ''
    const y = round(yAt(ref.value, yMax, box.height))
    return `M0 ${y} L${box.width} ${y}`
  })
  return { yMax, bars: bars.join(' '), paleBars: paleBars.join(' '), references }
}

/**
 * x of a time on the chart, its point's time at the middle of the slot; null
 * outside the slots (more than half a step before the first point or after
 * the last).
 */
export function xAtTime(atMs: number, startMs: number, stepMs: number, n: number, width: number): number | null {
  if (n < 1 || stepMs <= 0) return null
  const x = ((atMs - startMs) / stepMs + 0.5) * slotWidth(n, width)
  return x < 0 || x > width ? null : x
}

/**
 * Where the slots of the points before a time end: shading up to it covers
 * every earlier point's bar whole and none of the point at that time.
 * Clamped to the chart.
 */
export function xBeforeTime(atMs: number, startMs: number, stepMs: number, n: number, width: number): number {
  if (n < 1 || stepMs <= 0) return 0
  const x = ((atMs - startMs) / stepMs) * slotWidth(n, width)
  return Math.min(width, Math.max(0, x))
}

/** Index of the point whose slot holds x. */
export function indexAtX(x: number, n: number, width: number): number {
  if (n <= 1 || width <= 0) return 0
  return Math.min(n - 1, Math.max(0, Math.floor(x / slotWidth(n, width))))
}
