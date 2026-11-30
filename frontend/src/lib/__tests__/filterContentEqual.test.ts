/**
 * filterContentEqual tests
 *
 * The comparator is the shared, most bug-prone piece — Set/multiset equality
 * with optional value and type scoping. Tested directly, no store wiring.
 */
import { describe, test, expect } from 'vitest'
import { filterContentEqual } from '../filterContentEqual'

describe('filterContentEqual', () => {
  test('returns false when arrays differ in length', () => {
    const a = [{ key: 'app', value: 'nginx', type: 'equals' }]
    const b = [
      { key: 'app', value: 'nginx', type: 'equals' },
      { key: 'env', value: 'prod', type: 'equals' },
    ]
    expect(filterContentEqual(a, b)).toBe(false)
  })

  test('returns true for identical content in different element order', () => {
    const a = [
      { key: 'app', value: 'nginx', type: 'equals' },
      { key: 'env', value: 'prod', type: 'equals' },
    ]
    const b = [
      { key: 'env', value: 'prod', type: 'equals' },
      { key: 'app', value: 'nginx', type: 'equals' },
    ]
    // Unordered (multiset) equality — mirrors the order-insensitivity of the
    // setKeyValues guard in fieldFilterStore at the array level.
    expect(filterContentEqual(a, b)).toBe(true)
  })

  test('distinguishes exists (value undefined) from equals-empty (value "")', () => {
    const a = [{ key: 'tier', type: 'exists' }]
    const b = [{ key: 'tier', value: '', type: 'equals' }]
    // Strict === on value, undefined-safe — exists ≠ equals-empty.
    expect(filterContentEqual(a, b)).toBe(false)
  })

  test('returns false when same key+value differ only by type', () => {
    const a = [{ key: 'app', value: 'nginx', type: 'equals' }]
    const b = [{ key: 'app', value: 'nginx', type: 'notEquals' }]
    expect(filterContentEqual(a, b)).toBe(false)
  })

  test('returns true for two empty arrays', () => {
    expect(filterContentEqual([], [])).toBe(true)
  })

  test('returns true for the same array reference (identity fast-path)', () => {
    const a = [{ key: 'app', value: 'nginx', type: 'equals' }]
    // Same reference short-circuits before any length/encode work (line 43).
    expect(filterContentEqual(a, a)).toBe(true)
  })

  test('treats repeated identical filters as a multiset (count-aware)', () => {
    // Same triple twice vs once: lengths match per element but the multiset
    // counts differ → not equal. Exercises the count>1 decrement branch.
    const twice = [
      { key: 'app', value: 'nginx', type: 'equals' },
      { key: 'app', value: 'nginx', type: 'equals' },
    ]
    const onceAndOther = [
      { key: 'app', value: 'nginx', type: 'equals' },
      { key: 'env', value: 'prod', type: 'equals' },
    ]
    expect(filterContentEqual(twice, onceAndOther)).toBe(false)
    // And two arrays each holding the same duplicate triple ARE equal —
    // the decrement-from-2 path (counts.set(k, c-1)) must run.
    const twiceB = [
      { key: 'app', value: 'nginx', type: 'equals' },
      { key: 'app', value: 'nginx', type: 'equals' },
    ]
    expect(filterContentEqual(twice, twiceB)).toBe(true)
  })
})
