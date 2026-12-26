/**
 * chartAxes.test.ts — the axes of a large chart: round values up to the top of
 * the scale, round local times inside the window, midnight as the date.
 */
import { afterEach, describe, expect, test } from 'vitest'
import { binaryTicks, decimalTicks, timeTicks } from '../chartAxes'
import { byteTicks, coreTicks } from '@/features/resources/lib/usageHistory'

describe('value ticks', () => {
  test('decimal: 1, 2 or 5 by a power of ten, from 0 up to the top', () => {
    expect(decimalTicks(8.8)).toEqual([0, 2, 4, 6, 8])
    expect(decimalTicks(5)).toEqual([0, 1, 2, 3, 4, 5])
    expect(decimalTicks(120)).toEqual([0, 20, 40, 60, 80, 100, 120])
    expect(decimalTicks(0)).toEqual([])
  })

  test('from four to nine lines whatever the scale', () => {
    for (let top = 0.001; top < 1e15; top *= 1.7) {
      for (const ticks of [decimalTicks(top), binaryTicks(top)]) {
        expect(ticks.length).toBeGreaterThanOrEqual(4)
        expect(ticks.length).toBeLessThanOrEqual(9)
        expect(ticks.at(-1)).toBeLessThanOrEqual(top * (1 + 1e-9))
      }
    }
  })

  test('cores in one unit over the axis', () => {
    expect(coreTicks(0.55).map(t => t.text)).toEqual(['0', '100m', '200m', '300m', '400m', '500m'])
    expect(coreTicks(2.2).map(t => t.text)).toEqual(['0', '0.5 cores', '1 core', '1.5 cores', '2 cores'])
    expect(coreTicks(0.0011).map(t => t.text)).toEqual(['0', '0.2m', '0.4m', '0.6m', '0.8m', '1m'])
  })

  test('bytes on round binary values', () => {
    expect(byteTicks(1.1 * 1024 ** 3).map(t => t.text)).toEqual(['0', '256 MiB', '512 MiB', '768 MiB', '1 GiB'])
    expect(byteTicks(1.9 * 1024 ** 3).map(t => t.text)).toEqual(
      ['0', '256 MiB', '512 MiB', '768 MiB', '1 GiB', '1.25 GiB', '1.5 GiB', '1.75 GiB'])
    expect(byteTicks(110 * 1024 ** 3).map(t => t.text).at(-1)).toBe('96 GiB')
  })
})

describe('timeTicks', () => {
  const at = (day: number, hour: number, minute = 0) => new Date(2027, 0, day, hour, minute).getTime()
  const MINUTE = 60_000

  test('an hour: round minutes, at their points', () => {
    const ticks = timeTicks(at(5, 10, 3), MINUTE / 2, 120, 8)
    expect(ticks.map(t => new Date(t.atMs).getMinutes())).toEqual([10, 20, 30, 40, 50, 0])
    expect(ticks[0].at).toBeCloseTo((14 + 0.5) / 120, 6)
  })

  test('a day: round hours, midnight is the date', () => {
    const ticks = timeTicks(at(5, 14, 24), 12 * MINUTE, 120, 8)
    expect(ticks.map(t => new Date(t.atMs).getHours())).toEqual([15, 18, 21, 0, 3, 6, 9, 12])
    expect(ticks[3].text).toBe(new Date(at(6, 0)).toLocaleDateString([], { month: 'short', day: 'numeric' }))
  })

  test('a week: midnights, fewer on a narrow chart', () => {
    expect(timeTicks(at(5, 14), 84 * MINUTE, 120, 8).map(t => new Date(t.atMs).getDate())).toEqual([6, 7, 8, 9, 10, 11, 12])
    expect(timeTicks(at(5, 14), 84 * MINUTE, 120, 4).map(t => new Date(t.atMs).getDate())).toEqual([7, 9, 11])
  })

  describe('a clock change inside the window', () => {
    const zone = process.env.TZ
    afterEach(() => { process.env.TZ = zone ?? '' ; if (zone === undefined) delete process.env.TZ })
    const texts = (start: string, stepMs: number) => timeTicks(Date.parse(start), stepMs, 120, 8)
    const hours = (start: string, stepMs: number) => texts(start, stepMs).map(t => new Date(t.atMs).getHours())

    test('forward: the hour that is skipped is not marked twice', () => {
      process.env.TZ = 'Europe/Zurich' // 2027-03-28, 02:00 → 03:00
      expect(hours('2027-03-27T22:30:00Z', 3 * MINUTE)).toEqual([0, 1, 3, 4, 5, 6])
      expect(hours('2027-03-27T20:00:00Z', 12 * MINUTE)).toEqual([21, 0, 3, 6, 9, 12, 15, 18, 21])
    })

    test('back: the hour that comes twice is marked twice', () => {
      process.env.TZ = 'Europe/Zurich' // 2027-10-31, 03:00 → 02:00
      const twice = texts('2027-10-31T01:05:00Z', MINUTE / 2)
      expect(twice.map(t => new Date(t.atMs).getMinutes())).toEqual([10, 20, 30, 40, 50, 0])
    })

    test('days read as dates where midnight itself is skipped', () => {
      process.env.TZ = 'America/Santiago' // 2027-09-05, 00:00 → 01:00
      const days = texts('2027-09-04T20:00:00Z', 84 * MINUTE)
      expect(days).toHaveLength(7)
      expect(days[0].text).toBe(new Date(days[0].atMs).toLocaleDateString([], { month: 'short', day: 'numeric' }))
    })
  })

  test('nothing to lay out', () => {
    expect(timeTicks(0, 0, 0, 8)).toEqual([])
  })
})
