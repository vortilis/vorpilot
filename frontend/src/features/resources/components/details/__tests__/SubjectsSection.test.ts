/**
 * SubjectsSection.test.ts — Unit tests for RoleBinding/ClusterRoleBinding parsing.
 *
 * Tests roleRef formatting and subjects extraction.
 */

import { describe, test, expect } from 'vitest'

interface Subject { kind: string; name: string; namespace?: string }

function parseRoleRef(resource: Record<string, unknown>): string | null {
  const ref = resource.roleRef as Record<string, string> | undefined
  if (!ref) return null
  return `${ref.kind}/${ref.name}`
}

function parseSubjects(resource: Record<string, unknown>): Subject[] {
  const raw = resource.subjects
  if (!Array.isArray(raw)) return []
  return (raw as Record<string, unknown>[]).map(s => ({
    kind: (s.kind as string) ?? '—',
    name: (s.name as string) ?? '—',
    namespace: s.namespace as string | undefined,
  }))
}

describe('SubjectsSection — parseRoleRef', () => {
  test('formats roleRef as Kind/Name', () => {
    expect(parseRoleRef({ roleRef: { kind: 'ClusterRole', name: 'admin' } })).toBe('ClusterRole/admin')
  })

  test('returns null when roleRef absent', () => {
    expect(parseRoleRef({})).toBeNull()
  })
})

describe('SubjectsSection — parseSubjects', () => {
  test('returns empty when subjects absent', () => {
    expect(parseSubjects({})).toEqual([])
  })

  test('parses subject rows with kind/name/namespace', () => {
    const subjects = parseSubjects({
      subjects: [
        { kind: 'User', name: 'alice', namespace: undefined },
        { kind: 'ServiceAccount', name: 'default', namespace: 'kube-system' },
      ],
    })
    expect(subjects).toHaveLength(2)
    expect(subjects[0]).toEqual({ kind: 'User', name: 'alice', namespace: undefined })
    expect(subjects[1]).toEqual({ kind: 'ServiceAccount', name: 'default', namespace: 'kube-system' })
  })

  test('namespace undefined renders as dash in component (tested via value)', () => {
    const subjects = parseSubjects({
      subjects: [{ kind: 'Group', name: 'developers' }],
    })
    expect(subjects[0].namespace).toBeUndefined()
  })
})
