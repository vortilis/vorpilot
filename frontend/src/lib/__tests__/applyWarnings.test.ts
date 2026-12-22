/**
 * applyWarnings.test.ts — the rules of lib/applyWarnings.ts: rows and keys
 * per document, the namespace in a label only when documents span namespaces,
 * what a write adds to its dry-run (by key, never by index; "N more" only on a
 * new text or a larger total), merging, and the grouped display lines.
 */
import { describe, expect, it } from 'vitest'
import type { ResourceApplyResult } from '@/services/adapters/types-actions'
import {
  NO_WARNINGS,
  applyWarnings,
  groupWarnings,
  hasWarnings,
  mergeWarnings,
  moreWarningsText,
  unseenWarnings,
} from '../applyWarnings'

function doc(
  name: string,
  warnings?: string[],
  warningsOmitted?: number,
  namespace = 'apps',
  kind = 'Deployment',
): ResourceApplyResult {
  return {
    documentIndex: 0, apiVersion: 'apps/v1', kind, name, namespace, status: 'SUCCESS',
    warnings, warningsOmitted,
  }
}

describe('applyWarnings', () => {
  it('no results or no warnings → NO_WARNINGS', () => {
    expect(applyWarnings(undefined)).toBe(NO_WARNINGS)
    expect(applyWarnings([doc('a')])).toBe(NO_WARNINGS)
    expect(hasWarnings(NO_WARNINGS)).toBe(false)
  })

  it('one row per document and text, keyed by kind, namespace, name and text', () => {
    const w = applyWarnings([doc('a', ['x', 'y']), doc('b', ['x'])])
    expect(w.rows.map((r) => r.key)).toEqual([
      'Deployment/apps/a/x', 'Deployment/apps/a/y', 'Deployment/apps/b/x',
    ])
    expect(w.rows[0].resource).toBe('Deployment/a')
  })

  it('names the namespace only when the documents span namespaces', () => {
    const w = applyWarnings([doc('a', ['x'], 0, 'one'), doc('b', ['x'], 0, 'two')])
    expect(w.rows.map((r) => r.resource)).toEqual(['Deployment/a in one', 'Deployment/b in two'])
  })

  it('a cluster-scoped document does not make the namespaced ones span namespaces', () => {
    const w = applyWarnings([doc('team-a', ['x'], 0, '', 'Namespace'), doc('web', ['y'], 0, 'team-a')])
    expect(w.rows.map((r) => r.resource)).toEqual(['Namespace/team-a', 'Deployment/web'])
  })

  it('records a document with left-out warnings, its total included', () => {
    const w = applyWarnings([doc('a', ['1', '2', '3', '4', '5'], 3), doc('b', [], 2)])
    expect(w.omitted).toEqual([
      { docKey: 'Deployment/apps/a', resource: 'Deployment/a', count: 3, total: 8 },
      { docKey: 'Deployment/apps/b', resource: 'Deployment/b', count: 2, total: 2 },
    ])
  })
})

describe('unseenWarnings', () => {
  it('keeps only rows the dry-run did not show, whatever their document index', () => {
    const before = applyWarnings([doc('rb', ['old'], 0, 'apps', 'RoleBinding'), doc('a', ['x'])])
    const after = applyWarnings([doc('a', ['x', 'new'])])
    expect(unseenWarnings(before, after).rows.map((r) => r.text)).toEqual(['new'])
  })

  it('nothing new → NO_WARNINGS; no dry-run → everything', () => {
    const w = applyWarnings([doc('a', ['x'])])
    expect(unseenWarnings(w, w)).toBe(NO_WARNINGS)
    expect(unseenWarnings(undefined, w)).toBe(w)
  })

  it('"N more" stays only on a new text or a larger total', () => {
    const before = applyWarnings([doc('a', ['1', '2', '3', '4', '5'], 1), doc('b', ['1', '2', '3', '4', '5'], 1)])
    const after = applyWarnings([
      doc('a', ['1', '2', '3', '4', '5'], 1), // the same → dropped
      doc('b', ['1', '2', '3', '4', '5'], 2), // drew one more → kept
    ])
    expect(unseenWarnings(before, after).omitted.map((o) => o.docKey)).toEqual(['Deployment/apps/b'])

    const withNewText = applyWarnings([doc('a', ['1', '2', '3', '4', 'six'], 1)])
    const unseen = unseenWarnings(before, withNewText)
    expect(unseen.rows.map((r) => r.text)).toEqual(['six'])
    expect(unseen.omitted.map((o) => o.docKey)).toEqual(['Deployment/apps/a'])
  })
})

describe('mergeWarnings', () => {
  it('each row once and each document\'s largest omitted count', () => {
    const one = applyWarnings([doc('a', ['x'], 1)])
    const two = applyWarnings([doc('a', ['x', 'y'], 3)])
    const merged = mergeWarnings(one, two)
    expect(merged.rows.map((r) => r.text)).toEqual(['x', 'y'])
    expect(merged.omitted).toHaveLength(1)
    expect(merged.omitted[0].count).toBe(3)
    expect(mergeWarnings(NO_WARNINGS, NO_WARNINGS)).toBe(NO_WARNINGS)
  })
})

describe('groupWarnings', () => {
  it('one line per text with the resources that drew it', () => {
    const w = applyWarnings([doc('a', ['x']), doc('b', ['x', 'y'])])
    expect(groupWarnings(w)).toEqual(['Deployment/a and Deployment/b: x', 'Deployment/b: y'])
  })

  it('more than three resources → two names and the rest counted', () => {
    const w = applyWarnings(Array.from({ length: 100 }, (_, i) => doc(`d${i}`, ['x'])))
    expect(groupWarnings(w)).toEqual(['Deployment/d0, Deployment/d1 and 98 more: x'])
  })

  it('three resources are all named', () => {
    const w = applyWarnings([doc('a', ['x']), doc('b', ['x']), doc('c', ['x'])])
    expect(groupWarnings(w)).toEqual(['Deployment/a, Deployment/b and Deployment/c: x'])
  })

  it('a line per document with warnings left out, singular and plural', () => {
    const w = applyWarnings([doc('a', ['x'], 1), doc('b', [], 4)])
    expect(groupWarnings(w)).toEqual([
      'Deployment/a: x',
      'Deployment/a: 1 more warning not shown',
      'Deployment/b: 4 more warnings not shown',
    ])
    expect(moreWarningsText(1)).toBe('1 more warning not shown')
  })
})
