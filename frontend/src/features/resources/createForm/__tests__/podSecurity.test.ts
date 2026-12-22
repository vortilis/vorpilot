/**
 * podSecurity.test.ts — Pod Security on a new Namespace: a level written
 * through the Labels rows and read back from a label typed there, its row
 * kept in place, "Not set" removing it; the preset; the checks of all six
 * labels as the admission plugin parses them, a level's error at its choice
 * and a version's on Labels with its name.
 */
import { describe, it, expect } from 'vitest'
import { reactive } from 'vue'
import { createDoc, readRows, writeRows, type FormDoc } from '../formDoc'
import {
  applyPodSecurityPreset, levelErrorKey, levelError, levelOf, podSecurityChecks, setLevel, versionError,
} from '../podSecurity'
import { initialNamespace } from '../namespaceKinds'

const newDoc = (): FormDoc => reactive(createDoc(initialNamespace())) as FormDoc
const labels = (doc: FormDoc) => (doc.object.metadata as { labels?: Record<string, string> }).labels

describe('podSecurity', () => {
  it('writes a level through the Labels rows and reads one typed there', () => {
    const doc = newDoc()
    writeRows(doc, ['metadata', 'labels'], [{ id: 1, key: 'team', value: 'a' }, { id: 2, key: 'pod-security.kubernetes.io/warn', value: 'baseline' }])
    expect(levelOf(doc, 'warn')).toBe('baseline')
    setLevel(doc, 'warn', 'restricted')
    setLevel(doc, 'enforce', 'baseline')
    expect(readRows(doc, ['metadata', 'labels']).map(row => row.key)).toEqual([
      'team', 'pod-security.kubernetes.io/warn', 'pod-security.kubernetes.io/enforce',
    ])
    expect(labels(doc)).toEqual({
      team: 'a', 'pod-security.kubernetes.io/warn': 'restricted', 'pod-security.kubernetes.io/enforce': 'baseline',
    })
    setLevel(doc, 'warn', '')
    expect(labels(doc)).toEqual({ team: 'a', 'pod-security.kubernetes.io/enforce': 'baseline' })
  })

  it('sets enforce baseline, warn and audit restricted with the preset', () => {
    const doc = newDoc()
    applyPodSecurityPreset(doc)
    expect(labels(doc)).toEqual({
      'pod-security.kubernetes.io/enforce': 'baseline',
      'pod-security.kubernetes.io/warn': 'restricted',
      'pod-security.kubernetes.io/audit': 'restricted',
    })
  })

  it('parses levels and versions as the admission plugin does', () => {
    expect(levelError('restricted')).toBeNull()
    expect(levelError('Restricted')).not.toBeNull()
    for (const ok of ['latest', 'v1.0', 'v1.30']) expect(versionError(ok)).toBeNull()
    for (const bad of ['v1.030', '1.30', 'v2.0', 'v1.', 'Latest']) expect(versionError(bad)).not.toBeNull()
  })

  it('puts a level error at its choice and a version error on Labels, named', () => {
    const doc = newDoc()
    writeRows(doc, ['metadata', 'labels'], [
      { id: 1, key: 'pod-security.kubernetes.io/enforce', value: 'strict' },
      { id: 2, key: 'pod-security.kubernetes.io/audit-version', value: 'v1.030' },
    ])
    expect(podSecurityChecks(doc)).toEqual({
      [levelErrorKey('enforce')]: 'Must be privileged, baseline or restricted',
      'metadata.labels': 'pod-security.kubernetes.io/audit-version: must be "latest" or "v1.x" (v1.30)',
    })
    doc.errors[levelErrorKey('enforce')] = 'Must be privileged, baseline or restricted'
    setLevel(doc, 'enforce', 'baseline')
    expect(doc.errors[levelErrorKey('enforce')]).toBeUndefined()
  })
})
