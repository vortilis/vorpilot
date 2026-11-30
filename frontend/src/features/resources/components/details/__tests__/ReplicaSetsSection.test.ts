/**
 * ReplicaSetsSection.test.ts — Unit tests for New/Old RS classification logic.
 *
 * Server-side ownerReferences filtering is handled by Scout Watch fieldSelector.
 * These tests cover client-side classification: New RS = highest DESIRED replicas,
 * tie-break by latest creationTimestamp.
 */

import { describe, test, expect } from 'vitest'

// =============================================================================
// Classification logic — mirrors ReplicaSetsSection.vue computed
// =============================================================================

interface RsRow {
  name: string
  isNew: boolean
  desired: string
  _desiredNum: number
  _createdAt: number
}

/** Classify New RS from parsed rows. Mutates isNew flag in-place. */
function classifyAndFilter(rows: RsRow[]): RsRow[] {
  if (rows.length === 0) return []

  let bestIdx = 0
  for (let i = 1; i < rows.length; i++) {
    const cur = rows[i]
    const best = rows[bestIdx]
    if (cur._desiredNum > best._desiredNum ||
        (cur._desiredNum === best._desiredNum && cur._createdAt > best._createdAt)) {
      bestIdx = i
    }
  }
  rows[bestIdx].isNew = true

  // Hide Old RS with 0 desired replicas
  return rows.filter(r => r.isNew || r._desiredNum > 0)
}

// =============================================================================
// Helpers
// =============================================================================

function makeRow(
  name: string,
  desired: number,
  createdAtISO: string = '2026-01-01T00:00:00Z',
): RsRow {
  return {
    name,
    isNew: false,
    desired: String(desired),
    _desiredNum: desired,
    _createdAt: new Date(createdAtISO).getTime(),
  }
}

// =============================================================================
// Tests
// =============================================================================

describe('ReplicaSetsSection — classifyAndFilter', () => {
  test('returns empty for empty input', () => {
    expect(classifyAndFilter([])).toEqual([])
  })

  test('single RS is always New', () => {
    const rows = [makeRow('rs-only', 2)]
    const result = classifyAndFilter(rows)
    expect(result).toHaveLength(1)
    expect(result[0].isNew).toBe(true)
  })

  test('picks RS with highest desired as New', () => {
    const rows = [makeRow('rs-old', 0), makeRow('rs-new', 3)]
    const result = classifyAndFilter(rows)
    expect(result.find(r => r.isNew)?.name).toBe('rs-new')
  })

  test('tie-breaks by latest creationTimestamp when desired equal', () => {
    const rows = [
      makeRow('rs-old', 3, '2026-01-01T00:00:00Z'),
      makeRow('rs-new', 3, '2026-03-01T00:00:00Z'),
    ]
    const result = classifyAndFilter(rows)
    expect(result.find(r => r.isNew)?.name).toBe('rs-new')
  })

  test('prefers desired count over timestamp', () => {
    const rows = [
      makeRow('rs-more', 5, '2025-01-01T00:00:00Z'),
      makeRow('rs-newer', 1, '2026-03-01T00:00:00Z'),
    ]
    const result = classifyAndFilter(rows)
    expect(result.find(r => r.isNew)?.name).toBe('rs-more')
  })

  test('hides Old RS with 0 desired replicas', () => {
    const rows = [
      makeRow('rs-active', 3),
      makeRow('rs-inactive', 0),
    ]
    const result = classifyAndFilter(rows)
    expect(result).toHaveLength(1)
    expect(result[0].name).toBe('rs-active')
  })

  test('keeps New RS even with 0 desired (all scaled down)', () => {
    const rows = [
      makeRow('rs-a', 0, '2026-01-01T00:00:00Z'),
      makeRow('rs-b', 0, '2026-02-01T00:00:00Z'),
    ]
    const result = classifyAndFilter(rows)
    // rs-b is New (latest timestamp), rs-a filtered out (Old + 0 desired)
    expect(result).toHaveLength(1)
    expect(result[0].name).toBe('rs-b')
    expect(result[0].isNew).toBe(true)
  })
})
