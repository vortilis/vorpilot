/**
 * sparklineGeometry.test.ts — the Sparkline's geometry: the scale
 * covers values and references, the line breaks at gaps, a lone point is a
 * dot, flat and stepped references, times and pointer positions.
 */
import { describe, test, expect } from 'vitest'
import { indexAtX, sparklineGeometry, xAt, xAtTime } from '../sparklineGeometry'

const box = { width: 100, height: 10, headroom: 0 }

describe('sparklineGeometry', () => {
  test('scales to the highest of values and references', () => {
    const g = sparklineGeometry({ values: [1, 2], references: [{ value: 4 }] }, box)
    expect(g.yMax).toBe(4)
    expect(g.path).toBe('M0 7.5 L100 5')
    expect(g.references).toEqual(['M0 0 L100 0'])
  })

  test('breaks the line at gaps and draws a lone point as a dot', () => {
    const g = sparklineGeometry({ values: [2, 2, null, 1, null, 2, 2], references: [] }, box)
    expect(g.path).toBe('M0 0 L16.67 0 M83.33 0 L100 0')
    expect(g.dots).toEqual([{ x: 50, y: 5 }])
  })

  test('nothing to draw', () => {
    const g = sparklineGeometry({ values: [null, null], references: [{ values: [null, null] }] }, box)
    expect(g).toEqual({ yMax: 0, path: '', dots: [], references: [''] })
  })

  test('a stepped reference follows its values', () => {
    const g = sparklineGeometry({ values: [1, 1, 1], references: [{ values: [2, 2, 4] }] }, box)
    expect(g.references[0]).toBe('M0 5 L50 5 L100 0')
  })

  test('headroom keeps the top value off the edge', () => {
    expect(sparklineGeometry({ values: [10], references: [] }, { ...box, headroom: 0.25 }).yMax).toBe(12.5)
  })
})

describe('positions', () => {
  test('xAt and indexAtX are inverse over the points', () => {
    expect(xAt(0, 5, 100)).toBe(0)
    expect(xAt(4, 5, 100)).toBe(100)
    expect(xAt(0, 1, 100)).toBe(50)
    expect(indexAtX(49, 5, 100)).toBe(2)
    expect(indexAtX(-10, 5, 100)).toBe(0)
    expect(indexAtX(500, 5, 100)).toBe(4)
  })

  test('xAtTime places a time inside the range, nothing outside', () => {
    expect(xAtTime(1500, 1000, 500, 3, 100)).toBe(50)
    expect(xAtTime(999, 1000, 500, 3, 100)).toBeNull()
    expect(xAtTime(2001, 1000, 500, 3, 100)).toBeNull()
  })
})
