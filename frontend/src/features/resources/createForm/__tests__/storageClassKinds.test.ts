/**
 * storageClassKinds.test.ts — the StorageClass page's rules: a new class
 * waits for its first pod; the provisioners offered (CSI drivers, those
 * classes use, no-provisioner) with their marks; the classes to copy from;
 * the default switch through the Annotations rows (the beta annotation
 * counted and removed), the default named while it is off and the warning
 * of a second one while it is on; the checks of the provisioner (a qualified
 * name) and of the parameters (too many, too large).
 */
import { describe, it, expect } from 'vitest'
import { reactive } from 'vue'
import { createDoc, writeRows, writeValue, type FormDoc } from '../formDoc'
import {
  classFacts, copySources, defaultClassNote, initialStorageClass, isDefaultClass, provisionerOptions, qualifiedNameError,
  setDefaultClass, setParameters, storageClassChecks,
} from '../storageClassKinds'

const newDoc = (): FormDoc => reactive(createDoc(initialStorageClass())) as FormDoc
const local = { name: 'local-path', provisioner: 'rancher.io/local-path', isDefault: true }
const hostpath = { name: 'csi-hostpath', provisioner: 'hostpath.csi.k8s.io', isDefault: false }

describe('storageClassKinds', () => {
  it('starts waiting for the first pod', () => {
    expect(initialStorageClass()).toMatchObject({ apiVersion: 'storage.k8s.io/v1', volumeBindingMode: 'WaitForFirstConsumer' })
  })

  it('reads a class, the beta default annotation included', () => {
    expect(classFacts({
      metadata: { name: 'old', annotations: { 'storageclass.beta.kubernetes.io/is-default-class': 'true' } }, provisioner: 'x',
    })).toEqual({ name: 'old', provisioner: 'x', isDefault: true })
  })

  it('offers CSI drivers, the provisioners classes use, and no-provisioner', () => {
    expect(provisionerOptions(['hostpath.csi.k8s.io'], [local, hostpath])).toEqual([
      { value: 'hostpath.csi.k8s.io', label: 'hostpath.csi.k8s.io (CSI, used by csi-hostpath)' },
      { value: 'rancher.io/local-path', label: 'rancher.io/local-path (used by local-path)' },
      { value: 'kubernetes.io/no-provisioner', label: 'kubernetes.io/no-provisioner (volumes made by hand)' },
    ])
    expect(copySources([local, hostpath], 'hostpath.csi.k8s.io')).toEqual(['csi-hostpath'])
    expect(copySources([local, hostpath], '')).toEqual([])
  })

  it('switches the default through the annotations and warns of another default', () => {
    const doc = newDoc()
    writeRows(doc, ['metadata', 'annotations'], [{ id: 1, key: 'storageclass.beta.kubernetes.io/is-default-class', value: 'true' }])
    expect(isDefaultClass(doc.object)).toBe(true)
    setDefaultClass(doc, true)
    expect((doc.object.metadata as Record<string, unknown>).annotations).toEqual({ 'storageclass.kubernetes.io/is-default-class': 'true' })
    setDefaultClass(doc, false)
    expect(isDefaultClass(doc.object)).toBe(false)
    expect(defaultClassNote([local, hostpath], 'fast', true)).toBe(
      'local-path is the default class already. With two, PVCs without a class get the newest one.')
    expect(defaultClassNote([local], 'local-path', true)).toBeNull()
    expect(defaultClassNote(null, 'fast', true)).toBeNull()
  })

  it('names the default class now while the switch is off', () => {
    expect(defaultClassNote([local, hostpath], 'fast', false)).toBe('The default class now: local-path.')
    expect(defaultClassNote([hostpath], 'fast', false)).toBe('The cluster has no default class now.')
    expect(defaultClassNote(null, 'fast', false)).toBeNull()
  })

  it('checks the provisioner as a qualified name', () => {
    for (const ok of ['hostpath.csi.k8s.io', 'kubernetes.io/no-provisioner', 'Example.com/Driver_1']) expect(qualifiedNameError(ok)).toBeNull()
    for (const bad of ['a/b/c', 'example.com/', '/driver', '-driver', 'exa mple.com/d', `x/${'a'.repeat(64)}`]) {
      expect(qualifiedNameError(bad)).not.toBeNull()
    }
    const doc = newDoc()
    expect(storageClassChecks(doc)).toEqual({ provisioner: 'Required' })
  })

  it('checks how many parameters there are and how large', () => {
    const doc = newDoc()
    writeValue(doc, ['provisioner'], 'hostpath.csi.k8s.io')
    setParameters(doc, Object.fromEntries(Array.from({ length: 513 }, (_, i) => [`k${i}`, 'v'])))
    expect(storageClassChecks(doc)).toEqual({ parameters: 'At most 512 parameters' })
    setParameters(doc, { big: 'x'.repeat(256 * 1024) })
    expect(storageClassChecks(doc)).toEqual({ parameters: 'The parameters must be at most 256 KiB together' })
    setParameters(doc, { type: 'ssd' })
    expect(storageClassChecks(doc)).toEqual({})
  })
})
