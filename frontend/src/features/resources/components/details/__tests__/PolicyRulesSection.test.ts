/**
 * PolicyRulesSection.test.ts — Unit tests for RBAC policy rules parsing.
 *
 * Tests rule row extraction and aggregationRule selector chip generation.
 */

import { describe, test, expect } from 'vitest'

interface RuleRow { resources: string; apiGroups: string; resourceNames: string; verbs: string[] }

function parseRules(resource: Record<string, unknown>): RuleRow[] {
  const raw = resource.rules
  if (!Array.isArray(raw)) return []
  return (raw as Record<string, unknown>[]).map(r => ({
    resources: ((r.resources as string[] | undefined) ?? ['*']).join(', '),
    apiGroups: ((r.apiGroups as string[] | undefined) ?? ['']).map(g => g || '""').join(', '),
    resourceNames: ((r.resourceNames as string[] | undefined) ?? []).join(', ') || '—',
    verbs: (r.verbs as string[] | undefined) ?? [],
  }))
}

function parseAggregationSelectors(resource: Record<string, unknown>): string[] {
  const agg = resource.aggregationRule as Record<string, unknown> | undefined
  const selectors = agg?.clusterRoleSelectors as Record<string, unknown>[] | undefined
  if (!selectors) return []
  const chips: string[] = []
  for (const sel of selectors) {
    const ml = sel.matchLabels as Record<string, string> | undefined
    if (ml) chips.push(...Object.entries(ml).map(([k, v]) => `${k}=${v}`))
  }
  return chips
}

describe('PolicyRulesSection — parseRules', () => {
  test('absent rules returns empty array', () => {
    expect(parseRules({})).toEqual([])
  })

  test('renders verbs as array', () => {
    const rows = parseRules({
      rules: [{ resources: ['pods'], apiGroups: [''], verbs: ['get', 'list', 'watch'] }],
    })
    expect(rows[0].verbs).toEqual(['get', 'list', 'watch'])
  })

  test('empty apiGroups rendered as ""', () => {
    const rows = parseRules({
      rules: [{ resources: ['pods'], apiGroups: [''], verbs: ['get'] }],
    })
    expect(rows[0].apiGroups).toBe('""')
  })

  test('multiple apiGroups joined with comma', () => {
    const rows = parseRules({
      rules: [{ resources: ['deployments'], apiGroups: ['apps', 'extensions'], verbs: ['get'] }],
    })
    expect(rows[0].apiGroups).toBe('apps, extensions')
  })

  test('missing resourceNames shows dash', () => {
    const rows = parseRules({
      rules: [{ resources: ['*'], apiGroups: ['*'], verbs: ['*'] }],
    })
    expect(rows[0].resourceNames).toBe('—')
  })

  test('resourceNames present are joined', () => {
    const rows = parseRules({
      rules: [{ resources: ['pods'], apiGroups: [''], resourceNames: ['my-pod', 'other-pod'], verbs: ['get'] }],
    })
    expect(rows[0].resourceNames).toBe('my-pod, other-pod')
  })

  test('missing resources defaults to *', () => {
    const rows = parseRules({
      rules: [{ apiGroups: [''], verbs: ['get'] }],
    })
    expect(rows[0].resources).toBe('*')
  })
})

describe('PolicyRulesSection — parseAggregationSelectors', () => {
  test('no aggregationRule returns empty', () => {
    expect(parseAggregationSelectors({})).toEqual([])
  })

  test('renders matchLabels as key=value chips', () => {
    const chips = parseAggregationSelectors({
      aggregationRule: {
        clusterRoleSelectors: [
          { matchLabels: { 'rbac.example.com/aggregate-to-admin': 'true' } },
        ],
      },
    })
    expect(chips).toEqual(['rbac.example.com/aggregate-to-admin=true'])
  })

  test('multiple selectors produce multiple chips', () => {
    const chips = parseAggregationSelectors({
      aggregationRule: {
        clusterRoleSelectors: [
          { matchLabels: { a: '1' } },
          { matchLabels: { b: '2', c: '3' } },
        ],
      },
    })
    expect(chips).toEqual(['a=1', 'b=2', 'c=3'])
  })
})
