/**
 * sparklineGeometry.test.ts — the Sparkline's geometry: the scale covers
 * values and references, a bar per point with a value and none for a gap,
 * the gap share between bars, stepped and flat references across the slots,
 * and times and pointer positions on the same slots.
 */
import { describe, test, expect } from 'vitest'
import { barAt, indexAtX, sparklineGeometry, xAt, xAtTime, xBeforeTime } from '../sparklineGeometry'

const box = { width: 100, height: 10, headroom: 0, gap: 0 }

describe('sparklineGeometry', () => {
  test('scales to the highest of values and references', () => {
    const g = sparklineGeometry({ values: [1, 2], references: [{ value: 4 }] }, box)
    expect(g.yMax).toBe(4)
    expect(g.bars).toBe('M0 7.5 h50 V10 h-50 Z M50 5 h50 V10 h-50 Z')
    expect(g.references).toEqual(['M0 0 L100 0'])
  })

  test('a gap has no bar, a lone point keeps its own', () => {
    const g = sparklineGeometry({ values: [2, null, 1, null], references: [] }, box)
    expect(g.bars).toBe('M0 0 h25 V10 h-25 Z M50 5 h25 V10 h-25 Z')
  })

  test('pale points have their bars apart, on the same scale', () => {
    const g = sparklineGeometry({ values: [2, 1, null], references: [], pale: [1, 2] }, { ...box, width: 150 })
    expect(g.bars).toBe('M0 0 h50 V10 h-50 Z')
    expect(g.paleBars).toBe('M50 5 h50 V10 h-50 Z')
  })

  test('a bar leaves its share of the slot free, half on each side', () => {
    expect(barAt([4, 4], 1, 4, { ...box, gap: 0.2 })).toEqual({ x: 55, y: 0, width: 40, height: 10 })
  })

  test('a zero or negative value is a bar of no height, not a gap', () => {
    expect(barAt([0, 2], 0, 2, box)).toEqual({ x: 0, y: 10, width: 50, height: 0 })
    expect(barAt([-1, 2], 0, 2, box)?.height).toBe(0)
  })

  test('nothing to draw', () => {
    const g = sparklineGeometry({ values: [null, null], references: [{ values: [null, null] }] }, box)
    expect(g).toEqual({ yMax: 0, bars: '', paleBars: '', references: [''] })
    expect(barAt([0, 0], 0, 0, box)).toBeNull()
  })

  test('a stepped reference steps across the slots, broken at gaps', () => {
    const g = sparklineGeometry({ values: [1, 1, 1, 1], references: [{ values: [2, 4, null, 4] }] }, box)
    expect(g.references[0]).toBe('M0 5 L25 5 L25 0 L50 0 M75 0 L100 0')
  })

  test('headroom keeps the top value off the edge', () => {
    expect(sparklineGeometry({ values: [10], references: [] }, { ...box, headroom: 0.25 }).yMax).toBe(12.5)
  })
})

describe('positions', () => {
  test('a point sits in the middle of its slot, and its slot holds it under the pointer', () => {
    expect(xAt(0, 4, 100)).toBe(12.5)
    expect(xAt(3, 4, 100)).toBe(87.5)
    expect(xAt(0, 1, 100)).toBe(50)
    expect(indexAtX(24.9, 4, 100)).toBe(0)
    expect(indexAtX(25, 4, 100)).toBe(1)
    expect(indexAtX(-10, 4, 100)).toBe(0)
    expect(indexAtX(500, 4, 100)).toBe(3)
  })

  test('xAtTime puts a point\'s time at the middle of its slot, nothing outside the slots', () => {
    // 4 points from 1000 every 500: slots of 25.
    expect(xAtTime(1000, 1000, 500, 4, 100)).toBe(12.5)
    expect(xAtTime(1250, 1000, 500, 4, 100)).toBe(25)
    expect(xAtTime(2500, 1000, 500, 4, 100)).toBe(87.5)
    expect(xAtTime(749, 1000, 500, 4, 100)).toBeNull()
    expect(xAtTime(2751, 1000, 500, 4, 100)).toBeNull()
  })

  test('xBeforeTime ends at the slot of the point at that time, within the chart', () => {
    expect(xBeforeTime(2000, 1000, 500, 4, 100)).toBe(50)
    expect(xBeforeTime(500, 1000, 500, 4, 100)).toBe(0)
    expect(xBeforeTime(9000, 1000, 500, 4, 100)).toBe(100)
  })
})
