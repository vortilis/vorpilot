/**
 * removedObjects.test.ts — what each delete takes with it, in words, and
 * which deletes are grave enough to wait for a confirmation: a CRD with
 * objects (counted, at least, unknown), any namespace (the release's own
 * says its records go too), a volume deleted with its data; not a CRD
 * without objects, a volume that may go, nor an object VorPilot could not
 * read (Helm leaves it).
 */
import { describe, expect, it } from 'vitest'
import type { HelmRemovedObject } from '@/services/adapters/types-helm'
import { cascadeText, isGrave, needsConfirmation } from '../removedObjects'

function removed(apiVersion: string, kind: string, over: Partial<HelmRemovedObject> = {}): HelmRemovedObject {
  return {
    resource: { apiVersion, kind, namespace: '', name: 'x', source: '', subchart: '', resourceType: '' },
    unreadable: false, crdObjects: 0, crdObjectsAtLeast: false, crdObjectsUnknown: false,
    namespacePods: 0, namespacePvcs: 0, namespaceUnknown: false, releaseNamespace: false, volumeLoss: '',
    ...over,
  }
}

const crd = (over: Partial<HelmRemovedObject>) => removed('apiextensions.k8s.io/v1', 'CustomResourceDefinition', over)

describe('removedObjects', () => {
  it('says what a CRD takes with it', () => {
    expect(cascadeText(crd({ crdObjects: 1 }))).toBe('Deleting the CRD deletes its 1 object.')
    expect(cascadeText(crd({ crdObjects: 500, crdObjectsAtLeast: true }))).toBe('Deleting the CRD deletes its 500+ objects.')
    expect(cascadeText(crd({ crdObjectsUnknown: true }))).toContain('could not count them')
    expect(cascadeText(crd({}))).toBe('')
    expect(isGrave(crd({}))).toBe(false)
    expect(isGrave(crd({ crdObjectsUnknown: true }))).toBe(true)
  })

  it('says what a namespace takes with it, the release\'s own records too', () => {
    const ns = removed('v1', 'Namespace', { namespacePods: 2, namespacePvcs: 1, releaseNamespace: true })
    expect(cascadeText(ns)).toBe('Deleting the namespace deletes everything in it (2 pods, 1 PVC). The release\'s own records go with it.')
    expect(isGrave(removed('v1', 'Namespace'))).toBe(true)
  })

  it('says what a claim does to its volume', () => {
    expect(cascadeText(removed('v1', 'PersistentVolumeClaim', { volumeLoss: 'deletes' }))).toBe('The volume and its data are deleted.')
    expect(isGrave(removed('v1', 'PersistentVolumeClaim', { volumeLoss: 'deletes' }))).toBe(true)
    expect(isGrave(removed('v1', 'PersistentVolumeClaim', { volumeLoss: 'may-delete' }))).toBe(false)
  })

  it('asks nothing for what Helm leaves, or for a plain object', () => {
    const unread = crd({ crdObjects: 9, unreadable: true })
    expect(cascadeText(unread)).toBe('VorPilot could not read it, so Helm leaves it.')
    expect(needsConfirmation([unread, removed('v1', 'ConfigMap')])).toBe(false)
    expect(needsConfirmation([removed('v1', 'ConfigMap'), crd({ crdObjects: 3 })])).toBe(true)
  })
})
