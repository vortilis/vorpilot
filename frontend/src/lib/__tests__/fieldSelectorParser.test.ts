/**
 * fieldSelectorParser.test.ts
 *
 * Unit tests for parseFieldSelector() — K8s field selector string → FieldFilter[].
 * Field selectors are a strict subset of label selectors:
 * only equals (=) and notEquals (!=) are valid.
 * exists/notExists are filtered out.
 */
import { describe, test, expect } from 'vitest'
import { parseFieldSelector } from '../fieldSelectorParser'

describe('parseFieldSelector', () => {
  describe('empty input', () => {
    test('returns [] for empty string', () => {
      expect(parseFieldSelector('')).toEqual([])
    })

    test('returns [] for whitespace-only string', () => {
      expect(parseFieldSelector('   ')).toEqual([])
    })
  })

  describe('equals filter (key=value)', () => {
    test('parses status.phase=Running', () => {
      const result = parseFieldSelector('status.phase=Running')
      expect(result).toHaveLength(1)
      expect(result[0]).toMatchObject({
        key: 'status.phase',
        value: 'Running',
        type: 'equals',
      })
    })

    test('parses spec.nodeName=worker-1', () => {
      const result = parseFieldSelector('spec.nodeName=worker-1')
      expect(result).toHaveLength(1)
      expect(result[0]).toMatchObject({
        key: 'spec.nodeName',
        value: 'worker-1',
        type: 'equals',
      })
    })

    test('preserves dots in key (status.phase not split)', () => {
      const result = parseFieldSelector('status.phase=Running')
      expect(result[0].key).toBe('status.phase')
    })
  })

  describe('notEquals filter (key!=value)', () => {
    test('parses spec.nodeName!=worker-1', () => {
      const result = parseFieldSelector('spec.nodeName!=worker-1')
      expect(result).toHaveLength(1)
      expect(result[0]).toMatchObject({
        key: 'spec.nodeName',
        value: 'worker-1',
        type: 'notEquals',
      })
    })

    test('parses status.phase!=Pending', () => {
      const result = parseFieldSelector('status.phase!=Pending')
      expect(result).toHaveLength(1)
      expect(result[0]).toMatchObject({
        key: 'status.phase',
        value: 'Pending',
        type: 'notEquals',
      })
    })
  })

  describe('multiple filters', () => {
    test('parses two comma-separated filters', () => {
      const result = parseFieldSelector('status.phase=Running,spec.nodeName=worker-1')
      expect(result).toHaveLength(2)
      expect(result[0]).toMatchObject({ key: 'status.phase', value: 'Running', type: 'equals' })
      expect(result[1]).toMatchObject({ key: 'spec.nodeName', value: 'worker-1', type: 'equals' })
    })

    test('parses mixed equals and notEquals', () => {
      const result = parseFieldSelector('status.phase=Running,spec.nodeName!=worker-1')
      expect(result).toHaveLength(2)
      expect(result[0].type).toBe('equals')
      expect(result[1].type).toBe('notEquals')
    })
  })

  describe('exists/notExists filtered out', () => {
    test('filters out exists (bare key "tier")', () => {
      const result = parseFieldSelector('tier')
      expect(result).toHaveLength(0)
    })

    test('filters out notExists ("!deprecated")', () => {
      const result = parseFieldSelector('!deprecated')
      expect(result).toHaveLength(0)
    })

    test('filters out exists even when combined with valid filter', () => {
      const result = parseFieldSelector('status.phase=Running,tier')
      expect(result).toHaveLength(1)
      expect(result[0]).toMatchObject({ key: 'status.phase', value: 'Running', type: 'equals' })
    })

    test('filters out notExists even when combined with valid filter', () => {
      const result = parseFieldSelector('status.phase=Running,!deprecated')
      expect(result).toHaveLength(1)
      expect(result[0]).toMatchObject({ key: 'status.phase', value: 'Running', type: 'equals' })
    })

    test('returns [] when only exists/notExists provided', () => {
      const result = parseFieldSelector('tier,!deprecated')
      expect(result).toHaveLength(0)
    })
  })

  describe('unique IDs', () => {
    test('each filter has a defined id string', () => {
      const result = parseFieldSelector('status.phase=Running')
      expect(result[0].id).toBeDefined()
      expect(typeof result[0].id).toBe('string')
      expect(result[0].id.length).toBeGreaterThan(0)
    })

    test('multiple filters have unique IDs', () => {
      const result = parseFieldSelector('status.phase=Running,spec.nodeName=worker-1')
      expect(result[0].id).not.toBe(result[1].id)
    })

    test('repeated calls produce different IDs', () => {
      const r1 = parseFieldSelector('status.phase=Running')
      const r2 = parseFieldSelector('status.phase=Running')
      expect(r1[0].id).not.toBe(r2[0].id)
    })
  })

  describe('value is always a string (not undefined)', () => {
    test('equals filter has string value', () => {
      const result = parseFieldSelector('status.phase=Running')
      expect(typeof result[0].value).toBe('string')
    })

    test('notEquals filter has string value', () => {
      const result = parseFieldSelector('status.phase!=Running')
      expect(typeof result[0].value).toBe('string')
    })
  })

  describe('roundtrip: parseFieldSelector(fieldSelector(filters))', () => {
    test('produces equivalent filters after roundtrip', () => {
      // Build a known selector string and parse it back
      const selectorString = 'spec.nodeName=worker-1,status.phase!=Pending'
      const parsed = parseFieldSelector(selectorString)

      expect(parsed).toHaveLength(2)

      // Re-serialize
      const reSerialized = parsed
        .map(f => f.type === 'equals' ? `${f.key}=${f.value}` : `${f.key}!=${f.value}`)
        .sort()
        .join(',')

      const originalSorted = selectorString.split(',').sort().join(',')
      expect(reSerialized).toBe(originalSorted)
    })
  })

  describe('set-based operators (in / notin)', () => {
    test('parses name in (rs1,rs2,rs3) into 3 equals filters', () => {
      const result = parseFieldSelector('metadata.ownerReferences[].name in (rs1,rs2,rs3)')
      expect(result).toHaveLength(3)
      expect(result.every(f => f.type === 'equals')).toBe(true)
      expect(result.every(f => f.key === 'metadata.ownerReferences[].name')).toBe(true)
      expect(result.map(f => f.value).sort()).toEqual(['rs1', 'rs2', 'rs3'])
    })

    test('parses in (rs1, rs2, rs3) with spaces after commas', () => {
      const result = parseFieldSelector('metadata.ownerReferences[].name in (rs1, rs2, rs3)')
      expect(result.map(f => f.value).sort()).toEqual(['rs1', 'rs2', 'rs3'])
    })

    test('parses notin (...) into notEquals filters', () => {
      const result = parseFieldSelector('status.phase notin (Pending,Failed)')
      expect(result).toHaveLength(2)
      expect(result.every(f => f.type === 'notEquals')).toBe(true)
      expect(result.map(f => f.value).sort()).toEqual(['Failed', 'Pending'])
    })

    test('combines set-based and equality clauses into 3 filters', () => {
      const result = parseFieldSelector(
        'metadata.ownerReferences[].name in (rs1,rs2),metadata.ownerReferences[].kind=ReplicaSet',
      )
      expect(result).toHaveLength(3)
      // 2 name filters + 1 kind filter, all equals
      expect(result.every(f => f.type === 'equals')).toBe(true)
    })

    test('round-trip: parser → grouping-shape → parser stable', () => {
      const original = 'metadata.ownerReferences[].name in (rs1,rs2,rs3)'
      const parsed = parseFieldSelector(original)
      const reserialized = `metadata.ownerReferences[].name in (${[...parsed.map(f => f.value)].sort().join(',')})`
      expect(parseFieldSelector(reserialized).map(f => f.value).sort())
        .toEqual(parsed.map(f => f.value).sort())
    })

    test('empty parens parses to no filters (values filtered out by length>0)', () => {
      expect(parseFieldSelector('metadata.ownerReferences[].name in ()')).toEqual([])
    })

    test('K8s-legal dots/hyphens in values round-trip verbatim', () => {
      const result = parseFieldSelector('metadata.ownerReferences[].name in (web-rs.1,web-rs.2)')
      expect(result.map(f => f.value).sort()).toEqual(['web-rs.1', 'web-rs.2'])
    })
  })
})
