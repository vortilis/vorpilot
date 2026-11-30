/**
 * filterParser.test.ts - Unit tests for advanced filter syntax
 *
 * Tests cover:
 * - parseFilter: AST generation from filter strings
 * - matchFilter: Row matching against parsed filters
 */

import { describe, test, expect } from 'vitest'
import { parseFilter, matchFilter, stripColumnTerms, type FilterNode } from '../filterParser'
import type { ServerColumn } from '@/config/columnTypes'

// Helper: create term node
const term = (
  value: string,
  negated = false,
  column?: string
): FilterNode => ({
  type: 'term',
  value,
  negated,
  ...(column && { column }),
})

// Helper: create AND node
const and = (...children: FilterNode[]): FilterNode => ({
  type: 'and',
  children,
})

// Helper: create OR node
const or = (...children: FilterNode[]): FilterNode => ({
  type: 'or',
  children,
})

describe('parseFilter', () => {
  // ─────────────────────────────────────────────────────────────
  // Basic terms
  // ─────────────────────────────────────────────────────────────

  test('single term', () => {
    expect(parseFilter('nginx')).toEqual({
      ast: term('nginx'),
    })
  })

  test('term with surrounding spaces trimmed', () => {
    expect(parseFilter('  nginx  ')).toEqual({
      ast: term('nginx'),
    })
  })

  test('term preserves internal case', () => {
    expect(parseFilter('NginX')).toEqual({
      ast: term('NginX'),  // Value preserved, matching is case-insensitive
    })
  })

  // ─────────────────────────────────────────────────────────────
  // AND (space)
  // ─────────────────────────────────────────────────────────────

  test('two terms = AND', () => {
    expect(parseFilter('a b')).toEqual({
      ast: and(term('a'), term('b')),
    })
  })

  test('three terms = AND', () => {
    expect(parseFilter('a b c')).toEqual({
      ast: and(term('a'), term('b'), term('c')),
    })
  })

  test('multiple spaces between terms = single AND', () => {
    expect(parseFilter('a    b')).toEqual({
      ast: and(term('a'), term('b')),
    })
  })

  // ─────────────────────────────────────────────────────────────
  // OR (comma)
  // ─────────────────────────────────────────────────────────────

  test('comma = OR', () => {
    expect(parseFilter('a, b')).toEqual({
      ast: or(term('a'), term('b')),
    })
  })

  test('comma without spaces = OR', () => {
    expect(parseFilter('a,b')).toEqual({
      ast: or(term('a'), term('b')),
    })
  })

  test('three OR groups', () => {
    expect(parseFilter('a, b, c')).toEqual({
      ast: or(term('a'), term('b'), term('c')),
    })
  })

  // ─────────────────────────────────────────────────────────────
  // NOT (!)
  // ─────────────────────────────────────────────────────────────

  test('negation prefix', () => {
    expect(parseFilter('!error')).toEqual({
      ast: term('error', true),
    })
  })

  test('negation in AND', () => {
    expect(parseFilter('a !b')).toEqual({
      ast: and(term('a'), term('b', true)),
    })
  })

  test('negation with column', () => {
    expect(parseFilter('!status:Error')).toEqual({
      ast: term('Error', true, 'status'),
    })
  })

  // ─────────────────────────────────────────────────────────────
  // Column match (colon)
  // ─────────────────────────────────────────────────────────────

  test('column:value syntax', () => {
    expect(parseFilter('status:Running')).toEqual({
      ast: term('Running', false, 'status'),
    })
  })

  test('column name is lowercased', () => {
    expect(parseFilter('Status:Running')).toEqual({
      ast: term('Running', false, 'status'),
    })
  })

  test('multiple colons - first is column separator', () => {
    expect(parseFilter('time:12:30')).toEqual({
      ast: term('12:30', false, 'time'),
    })
  })

  test('colon at start = literal', () => {
    expect(parseFilter(':value')).toEqual({
      ast: term(':value'),
    })
  })

  // ─────────────────────────────────────────────────────────────
  // Priority: NOT > AND > OR
  // ─────────────────────────────────────────────────────────────

  test('AND groups before OR split', () => {
    // "a b, c d" → OR(AND(a,b), AND(c,d))
    expect(parseFilter('a b, c d')).toEqual({
      ast: or(
        and(term('a'), term('b')),
        and(term('c'), term('d'))
      ),
    })
  })

  test('NOT applies to single term only', () => {
    // "!a b" → AND(NOT(a), b), not NOT(AND(a,b))
    expect(parseFilter('!a b')).toEqual({
      ast: and(term('a', true), term('b')),
    })
  })

  test('complex: running pods not in kube-system', () => {
    expect(parseFilter('Running !kube-system')).toEqual({
      ast: and(term('Running'), term('kube-system', true)),
    })
  })

  test('complex: nginx or redis in name column', () => {
    expect(parseFilter('name:nginx, name:redis')).toEqual({
      ast: or(
        term('nginx', false, 'name'),
        term('redis', false, 'name')
      ),
    })
  })

  // ─────────────────────────────────────────────────────────────
  // Edge cases
  // ─────────────────────────────────────────────────────────────

  test('empty string → null', () => {
    expect(parseFilter('')).toEqual({ ast: null })
  })

  test('only spaces → null', () => {
    expect(parseFilter('   ')).toEqual({ ast: null })
  })

  test('only comma → null', () => {
    expect(parseFilter(',')).toEqual({ ast: null })
  })

  test('trailing comma ignored', () => {
    expect(parseFilter('a,')).toEqual({
      ast: term('a'),
    })
  })

  test('leading comma ignored', () => {
    expect(parseFilter(',a')).toEqual({
      ast: term('a'),
    })
  })

  test('empty OR groups ignored', () => {
    expect(parseFilter('a,,b')).toEqual({
      ast: or(term('a'), term('b')),
    })
  })

  test('single ! is negated empty term', () => {
    expect(parseFilter('!')).toEqual({
      ast: term('', true),  // negated empty term
    })
  })

  test('negated colon = negated literal colon', () => {
    // "!:" → negated=true, remaining=":", colonIdx=0, 0 > 0 = false
    expect(parseFilter('!:')).toEqual({
      ast: term(':', true),
    })
  })

  test('column without value', () => {
    expect(parseFilter('status:')).toEqual({
      ast: term('', false, 'status'),
    })
  })

  test('negated column without value', () => {
    expect(parseFilter('!status:')).toEqual({
      ast: term('', true, 'status'),
    })
  })
})

describe('matchFilter', () => {
  // Test data
  const columns: ServerColumn[] = [
    { key: 'name', header: 'Name', type: 'name', priority: 0, cellIndex: 0 },
    { key: 'status', header: 'Status', type: 'text', priority: 0, cellIndex: 1 },
    { key: 'age', header: 'Age', type: 'date', priority: 0, cellIndex: 2 },
  ]

  const nginxPod = {
    cells: ['nginx-pod', 'Running', '5m'],
    namespace: 'default',
  }

  const redisPod = {
    cells: ['redis-master', 'Pending', '1m'],
    namespace: 'kube-system',
  }

  const errorPod = {
    cells: ['error-pod', 'CrashLoopBackOff', '10m'],
    namespace: 'default',
  }

  // ─────────────────────────────────────────────────────────────
  // Basic matching
  // ─────────────────────────────────────────────────────────────

  test('empty filter matches all', () => {
    const filter = parseFilter('')
    expect(matchFilter(filter, nginxPod, columns)).toBe(true)
    expect(matchFilter(filter, redisPod, columns)).toBe(true)
  })

  test('simple term matches cell content', () => {
    const filter = parseFilter('nginx')
    expect(matchFilter(filter, nginxPod, columns)).toBe(true)
    expect(matchFilter(filter, redisPod, columns)).toBe(false)
  })

  test('matching is case-insensitive', () => {
    const filter = parseFilter('NGINX')
    expect(matchFilter(filter, nginxPod, columns)).toBe(true)
  })

  test('partial match works', () => {
    const filter = parseFilter('Run')  // matches "Running"
    expect(matchFilter(filter, nginxPod, columns)).toBe(true)
  })

  // ─────────────────────────────────────────────────────────────
  // Namespace matching
  // ─────────────────────────────────────────────────────────────

  test('namespace included in global search', () => {
    const filter = parseFilter('kube-system')
    expect(matchFilter(filter, redisPod, columns)).toBe(true)
    expect(matchFilter(filter, nginxPod, columns)).toBe(false)
  })

  test('namespace search is case-insensitive', () => {
    const filter = parseFilter('KUBE-SYSTEM')
    expect(matchFilter(filter, redisPod, columns)).toBe(true)
  })

  // ─────────────────────────────────────────────────────────────
  // AND matching
  // ─────────────────────────────────────────────────────────────

  test('AND: all terms must match', () => {
    const filter = parseFilter('nginx Running')
    expect(matchFilter(filter, nginxPod, columns)).toBe(true)

    const filter2 = parseFilter('nginx Pending')
    expect(matchFilter(filter2, nginxPod, columns)).toBe(false)
  })

  // ─────────────────────────────────────────────────────────────
  // OR matching
  // ─────────────────────────────────────────────────────────────

  test('OR: any term can match', () => {
    const filter = parseFilter('nginx, redis')
    expect(matchFilter(filter, nginxPod, columns)).toBe(true)
    expect(matchFilter(filter, redisPod, columns)).toBe(true)
    expect(matchFilter(filter, errorPod, columns)).toBe(false)
  })

  // ─────────────────────────────────────────────────────────────
  // NOT matching
  // ─────────────────────────────────────────────────────────────

  test('NOT: excludes matching rows', () => {
    const filter = parseFilter('!error')
    expect(matchFilter(filter, nginxPod, columns)).toBe(true)
    expect(matchFilter(filter, errorPod, columns)).toBe(false)
  })

  test('NOT with AND: running but not in kube-system', () => {
    const filter = parseFilter('Running !kube-system')
    expect(matchFilter(filter, nginxPod, columns)).toBe(true)  // Running + default
    expect(matchFilter(filter, redisPod, columns)).toBe(false) // Pending
  })

  test('NOT with AND: excludes running pods IN kube-system', () => {
    const runningInKubeSystem = {
      cells: ['coredns', 'Running', '5m'],
      namespace: 'kube-system',
    }
    const filter = parseFilter('Running !kube-system')
    // Running=true, !kube-system=false → AND=false
    expect(matchFilter(filter, runningInKubeSystem, columns)).toBe(false)
  })

  // ─────────────────────────────────────────────────────────────
  // Column matching
  // ─────────────────────────────────────────────────────────────

  test('column match by header name', () => {
    const filter = parseFilter('Status:Running')
    expect(matchFilter(filter, nginxPod, columns)).toBe(true)
    expect(matchFilter(filter, redisPod, columns)).toBe(false)
  })

  test('column match is case-insensitive (header)', () => {
    const filter = parseFilter('status:running')  // lowercase both
    expect(matchFilter(filter, nginxPod, columns)).toBe(true)
  })

  test('column match is case-insensitive (value)', () => {
    const filter = parseFilter('Status:RUNNING')
    expect(matchFilter(filter, nginxPod, columns)).toBe(true)
  })

  test('unknown column returns no match', () => {
    const filter = parseFilter('unknown:value')
    expect(matchFilter(filter, nginxPod, columns)).toBe(false)
  })

  test('column match with negation', () => {
    const filter = parseFilter('!Status:Pending')
    expect(matchFilter(filter, nginxPod, columns)).toBe(true)   // Running
    expect(matchFilter(filter, redisPod, columns)).toBe(false)  // Pending
  })

  // ─────────────────────────────────────────────────────────────
  // Complex queries
  // ─────────────────────────────────────────────────────────────

  test('complex: (status=Running AND name contains nginx) OR redis', () => {
    const filter = parseFilter('Status:Running nginx, redis')
    expect(matchFilter(filter, nginxPod, columns)).toBe(true)   // Running + nginx
    expect(matchFilter(filter, redisPod, columns)).toBe(true)   // has redis
    expect(matchFilter(filter, errorPod, columns)).toBe(false)  // neither
  })

  test('complex: name:nginx OR name:redis', () => {
    const filter = parseFilter('Name:nginx, Name:redis')
    expect(matchFilter(filter, nginxPod, columns)).toBe(true)
    expect(matchFilter(filter, redisPod, columns)).toBe(true)
    expect(matchFilter(filter, errorPod, columns)).toBe(false)
  })

  // ─────────────────────────────────────────────────────────────
  // Edge cases
  // ─────────────────────────────────────────────────────────────

  test('column with empty value matches all rows with that column', () => {
    const filter = parseFilter('Status:')
    // Empty string is included in any string
    expect(matchFilter(filter, nginxPod, columns)).toBe(true)
    expect(matchFilter(filter, redisPod, columns)).toBe(true)
  })

  test('negated column with empty value excludes all rows', () => {
    const filter = parseFilter('!Status:')
    // Empty matches all → negated = excludes all
    expect(matchFilter(filter, nginxPod, columns)).toBe(false)
    expect(matchFilter(filter, redisPod, columns)).toBe(false)
  })

  test('negated empty term (!) excludes all rows', () => {
    const filter = parseFilter('!')
    // Empty string matches any string → negated = excludes all
    expect(matchFilter(filter, nginxPod, columns)).toBe(false)
    expect(matchFilter(filter, redisPod, columns)).toBe(false)
    expect(matchFilter(filter, errorPod, columns)).toBe(false)
  })

  test('row without namespace still matches cell content', () => {
    const podWithoutNamespace = {
      cells: ['test-pod', 'Running', '1m'],
      namespace: undefined,
    }
    const filter = parseFilter('test')
    expect(matchFilter(filter, podWithoutNamespace, columns)).toBe(true)
  })

  test('handles null/undefined cells gracefully', () => {
    const podWithNullCells = {
      cells: ['test-pod', null, undefined] as (string | null | undefined)[],
      namespace: 'default',
    }
    const filter = parseFilter('test')
    expect(matchFilter(filter, podWithNullCells, columns)).toBe(true)

    const filter2 = parseFilter('Status:Running')
    // null cell at index 1 (Status) → treated as empty string → no match
    expect(matchFilter(filter2, podWithNullCells, columns)).toBe(false)
  })

  test('multiple OR groups with AND in each', () => {
    // "a b, c d, e f" → OR(AND(a,b), AND(c,d), AND(e,f))
    const filter = parseFilter('nginx Running, redis Pending, error Crash')
    expect(matchFilter(filter, nginxPod, columns)).toBe(true)   // nginx + Running
    expect(matchFilter(filter, redisPod, columns)).toBe(true)   // redis + Pending
    expect(matchFilter(filter, errorPod, columns)).toBe(true)   // error + Crash(LoopBackOff)
  })

  // ─────────────────────────────────────────────────────────────
  // getCellValue callback
  // ─────────────────────────────────────────────────────────────

  test('getCellValue callback — global search', () => {
    // Callback transforms status to uppercase
    const getCellValue = (colIdx: number) => {
      const values = ['NGINX-POD', 'RUNNING-TRANSFORMED', '5m']
      return values[colIdx] ?? ''
    }
    const filter = parseFilter('TRANSFORMED')
    expect(matchFilter(filter, nginxPod, columns, getCellValue)).toBe(true)
    // Without callback — 'TRANSFORMED' not in raw cells
    expect(matchFilter(filter, nginxPod, columns)).toBe(false)
  })

  test('getCellValue callback — column specific', () => {
    const getCellValue = (colIdx: number) => {
      if (colIdx === 1) return 'CustomStatus'
      return nginxPod.cells[colIdx] ?? ''
    }
    const filter = parseFilter('Status:Custom')
    expect(matchFilter(filter, nginxPod, columns, getCellValue)).toBe(true)
    // Without callback — 'Custom' not in raw Status cell
    expect(matchFilter(filter, nginxPod, columns)).toBe(false)
  })

  test('getCellValue callback — computed column returns value', () => {
    const getCellValue = (colIdx: number) => {
      if (colIdx === 2) return 'computed-age-value'
      return nginxPod.cells[colIdx] ?? ''
    }
    const filter = parseFilter('Age:computed')
    expect(matchFilter(filter, nginxPod, columns, getCellValue)).toBe(true)
  })

  test('getCellValue callback — component column returns empty', () => {
    const getCellValue = (colIdx: number) => {
      if (colIdx === 1) return ''  // component column returns empty
      return nginxPod.cells[colIdx] ?? ''
    }
    const filter = parseFilter('Status:Running')
    // getCellValue returns '' for status → no match
    expect(matchFilter(filter, nginxPod, columns, getCellValue)).toBe(false)
  })

  test('no callback — backward compatible', () => {
    const filter = parseFilter('nginx')
    // 3-arg call still works
    expect(matchFilter(filter, nginxPod, columns)).toBe(true)
    expect(matchFilter(filter, redisPod, columns)).toBe(false)
  })

  test('getCellValue callback — negated term', () => {
    const getCellValue = (colIdx: number) => {
      if (colIdx === 1) return 'CustomStatus'
      return nginxPod.cells[colIdx] ?? ''
    }
    const filter = parseFilter('!Status:Custom')
    // CustomStatus includes 'Custom' → match → negated → false
    expect(matchFilter(filter, nginxPod, columns, getCellValue)).toBe(false)
  })
})

describe('stripColumnTerms', () => {
  test('empty input', () => {
    expect(stripColumnTerms('')).toBe('')
    expect(stripColumnTerms('  ')).toBe('')
  })
  test('plain text passes through', () => {
    expect(stripColumnTerms('nginx')).toBe('nginx')
    expect(stripColumnTerms('nginx redis')).toBe('nginx redis')
  })
  test('strips column terms', () => {
    expect(stripColumnTerms('status:Running')).toBe('')
    expect(stripColumnTerms('nginx status:Running')).toBe('nginx')
    expect(stripColumnTerms('status:Running nginx')).toBe('nginx')
  })
  test('strips negated column terms', () => {
    expect(stripColumnTerms('!status:Running')).toBe('')
    expect(stripColumnTerms('nginx !node:worker')).toBe('nginx')
  })
  test('keeps negated plain terms', () => {
    expect(stripColumnTerms('!error')).toBe('!error')
  })
  test('preserves OR groups', () => {
    expect(stripColumnTerms('nginx, redis')).toBe('nginx, redis')
    expect(stripColumnTerms('nginx status:Run, redis')).toBe('nginx, redis')
  })
  test('removes empty OR groups', () => {
    expect(stripColumnTerms('status:Running, nginx')).toBe('nginx')
  })
})

