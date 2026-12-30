/**
 * chartAxes.ts — the ticks of a large chart's axes (LargeChart.vue), kept pure
 * for tests: round values up to the top of the scale, and round local times
 * over its points, as many as fit.
 */
import { xAtTime } from './sparklineGeometry'

/** At most this many steps up to the top of the value axis; a round step gives fewer. */
const VALUE_STEPS = 8

/** A value on the vertical axis and how it reads. */
export interface ValueTick {
  value: number
  text: string
}

/** 0 and the multiples of step up to yMax; none for an empty scale. */
function multiples(step: number, yMax: number): number[] {
  if (!(step > 0) || !Number.isFinite(step)) return []
  return Array.from({ length: Math.floor(yMax / step + 1e-9) + 1 }, (_, i) => i * step)
}

/** Multiples of 1, 2 or 5 by a power of ten: cores, counts. */
export function decimalTicks(yMax: number): number[] {
  const rough = yMax / VALUE_STEPS
  const power = 10 ** Math.floor(Math.log10(rough))
  const factor = [1, 2, 5].find(f => f * power >= rough * (1 - 1e-9)) ?? 10
  return multiples(factor * power, yMax)
}

/** Multiples of a power of two: bytes, read in KiB, MiB, GiB. */
export function binaryTicks(yMax: number): number[] {
  return multiples(2 ** Math.ceil(Math.log2(yMax / VALUE_STEPS)), yMax)
}

export interface TimeTick {
  atMs: number
  /** Where on the axis, 0..1. */
  at: number
  text: string
}

const MINUTE = 60_000
const DAY = 24 * 60 * MINUTE
/** The steps of the time axis, in minutes. */
const TIME_STEPS = [5, 10, 15, 30, 60, 120, 180, 240, 360, 720, 1440, 2880]

/**
 * Round local times over n points from startMs, about max of them at most.
 * Midnight reads as the date, so that days are told apart.
 */
export function timeTicks(startMs: number, stepMs: number, n: number, max: number): TimeTick[] {
  if (n < 1 || stepMs <= 0 || max < 1) return []
  const span = n * stepMs
  const minutes = TIME_STEPS.find(m => span / (m * MINUTE) <= max) ?? Math.ceil(span / DAY / max) * 1440
  const ticks: TimeTick[] = []
  let previous = -Infinity
  for (let i = 0; ; i++) {
    const tick = roundTime(new Date(startMs), minutes, i)
    const atMs = tick.getTime()
    if (atMs > startMs + span) return ticks
    const at = xAtTime(atMs, startMs, stepMs, n, 1)
    // A clock put forward gives the hour it skips the time of the next one.
    if (at !== null && atMs > previous) ticks.push({ atMs, at, text: tickText(tick, minutes >= 1440) })
    previous = Math.max(previous, atMs)
  }
}

/**
 * The i-th multiple of minutes from the start of from's day. By the calendar,
 * so that a clock change in the window leaves the later ones on round times; up
 * to an hour from from's own hour, by plain time: an hour that comes twice is
 * then marked twice.
 */
function roundTime(from: Date, minutes: number, i: number): Date {
  const [y, m, d] = [from.getFullYear(), from.getMonth(), from.getDate()]
  if (minutes >= 1440) return new Date(y, m, d + i * (minutes / 1440))
  if (minutes > 60) return new Date(y, m, d, 0, i * minutes)
  const intoHour = from.getMinutes() * MINUTE + from.getSeconds() * 1000 + from.getMilliseconds()
  return new Date(from.getTime() - intoHour + i * minutes * MINUTE)
}

/** A day's tick is its date even where the clock change leaves the day no midnight. */
function tickText(at: Date, day: boolean): string {
  return day || (at.getHours() === 0 && at.getMinutes() === 0)
    ? at.toLocaleDateString('en-US', { month: 'short', day: 'numeric' })
    : at.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })
}
