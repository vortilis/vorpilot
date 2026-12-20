/**
 * pvcKinds.test.ts — a claim's rules: its class (default, none, named; the
 * class it ends up with), a new or an existing volume (one or the other), a
 * source (apiGroup only for a snapshot), the checks before a call, the size's
 * cause path, the facts reduced of a class, a source and a volume, and the
 * warnings: what cannot clone or restore, why a claim would not bind.
 */
import { describe, it, expect } from 'vitest'
import { createDoc, isShown } from '../formDoc'
import { getAt } from '../objectPath'
import {
  CLASS_PATH, SNAPSHOT_RESOURCE, VOLUME_PATH, claimClass, classModeOf, defaultClassLabel, defaultClassOf, droppedByVolumeChoice,
  initialPvc, isCsiDriverName, matchVolume, noDefaultClass, pvcChecks, pvcTargets, setClassMode, setSourceKind, setVolumeChoice,
  sourceFacts, sourceKindOf, sourceWarnings, storageCauseAlias, volumeChoiceOf, volumeFacts, volumeWarnings,
  type SourceCheck, type VolumeCheck, type VolumeFacts,
} from '../pvcKinds'

const pvc = (spec: Record<string, unknown> = {}) => createDoc({ ...initialPvc('team-a'), spec: { accessModes: ['ReadWriteOnce'], ...spec } })
const list = (names: string[], defaults: string[], extra: { status?: string; truncated?: boolean } = {}) => ({
  status: extra.status ?? 'ready', truncated: extra.truncated ?? false, names,
  notes: Object.fromEntries(defaults.map(name => [name, 'default'])),
})

describe('the StorageClass', () => {
  it('reads and sets default, none and a named class; a named one not picked yet is a shown mark', () => {
    const doc = pvc()
    expect(classModeOf(doc, CLASS_PATH)).toBe('default')
    setClassMode(doc, CLASS_PATH, 'named')
    expect(classModeOf(doc, CLASS_PATH)).toBe('named')
    expect(getAt(doc.object, CLASS_PATH)).toBeUndefined()
    setClassMode(doc, CLASS_PATH, 'none')
    expect(getAt(doc.object, CLASS_PATH)).toBe('')
    setClassMode(doc, CLASS_PATH, 'named')
    expect(getAt(doc.object, CLASS_PATH)).toBeUndefined()
    setClassMode(doc, CLASS_PATH, 'default')
    expect(classModeOf(doc, CLASS_PATH)).toBe('default')
    expect(isShown(doc, CLASS_PATH)).toBe(false)
  })

  it('names the default when one class is marked, says "several", and "no default" only of a whole list', () => {
    expect(defaultClassLabel(defaultClassOf(list(['fast', 'slow'], ['fast'])))).toBe("The cluster's default class (fast)")
    expect(defaultClassLabel(defaultClassOf(list(['a', 'b'], ['a', 'b'])))).toContain('several are marked default')
    expect(noDefaultClass(defaultClassOf(list(['a'], [])))).toBe(true)
    expect(noDefaultClass(defaultClassOf(list(['a'], [], { truncated: true })))).toBe(false)
    expect(noDefaultClass(defaultClassOf(list([], [], { status: 'denied' })))).toBe(false)
  })

  it('knows the class a claim ends up with, when it can', () => {
    const doc = pvc()
    expect(claimClass(doc, CLASS_PATH, defaultClassOf(list(['fast'], ['fast'])))).toBe('fast')
    expect(claimClass(doc, CLASS_PATH, defaultClassOf(list(['fast'], [])))).toBe('')
    expect(claimClass(doc, CLASS_PATH, defaultClassOf(list(['a', 'b'], ['a', 'b'])))).toBeNull()
    expect(claimClass(doc, CLASS_PATH, defaultClassOf(list([], [], { status: 'idle' })))).toBeNull()
    setClassMode(doc, CLASS_PATH, 'none')
    expect(claimClass(doc, CLASS_PATH, defaultClassOf(list(['fast'], ['fast'])))).toBe('')
  })
})

describe('a new or an existing volume, and a source', () => {
  it('is one or the other: a switch removes the source or the volume, and says so first', () => {
    // A source kind with nothing picked is not something entered.
    expect(droppedByVolumeChoice(pvc({ dataSource: { kind: 'PersistentVolumeClaim' } }).object, 'existing')).toEqual([])
    const doc = pvc({ dataSource: { kind: 'PersistentVolumeClaim', name: 'src' } })
    expect(volumeChoiceOf(doc)).toBe('new')
    expect(droppedByVolumeChoice(doc.object, 'existing')).toEqual(['spec.dataSource'])
    setVolumeChoice(doc, 'existing')
    expect(volumeChoiceOf(doc)).toBe('existing')
    expect(getAt(doc.object, ['spec', 'dataSource'])).toBeUndefined()
    expect(droppedByVolumeChoice(doc.object, 'new')).toEqual([])
    doc.object.spec = { ...(doc.object.spec as object), volumeName: 'pv-1' }
    expect(droppedByVolumeChoice(doc.object, 'new')).toEqual(['spec.volumeName'])
    setVolumeChoice(doc, 'new')
    expect(getAt(doc.object, VOLUME_PATH)).toBeUndefined()
    expect(volumeChoiceOf(doc)).toBe('new')
  })

  it('writes apiGroup only for a snapshot', () => {
    const doc = pvc()
    setSourceKind(doc, 'clone')
    expect(getAt(doc.object, ['spec', 'dataSource'])).toEqual({ kind: 'PersistentVolumeClaim' })
    setSourceKind(doc, 'snapshot')
    expect(getAt(doc.object, ['spec', 'dataSource'])).toEqual({ apiGroup: 'snapshot.storage.k8s.io', kind: 'VolumeSnapshot' })
    expect(sourceKindOf(doc.object)).toBe('snapshot')
    setSourceKind(doc, 'none')
    expect(getAt(doc.object, ['spec', 'dataSource'])).toBeUndefined()
  })
})

describe('checks and errors', () => {
  it('needs a positive size, a class picked, a volume when existing, a source name', () => {
    const doc = pvc()
    expect(pvcChecks(doc)).toEqual({ 'spec.resources.requests.storage': 'Required' })
    doc.object.spec = { accessModes: ['ReadWriteOnce'], resources: { requests: { storage: '0' } } }
    expect(pvcChecks(doc)['spec.resources.requests.storage']).toBe('Must be more than 0')
    doc.object.spec = { accessModes: ['ReadWriteOnce'], resources: { requests: { storage: '1Gi' } } }
    expect(pvcChecks(doc)).toEqual({})
    setClassMode(doc, CLASS_PATH, 'named')
    expect(pvcChecks(doc)['spec.storageClassName']).toBe('Required')
    ;(doc.object.spec as Record<string, unknown>).storageClassName = 'Fast_SSD'
    expect(pvcChecks(doc)['spec.storageClassName']).toMatch(/Lowercase/)
    setVolumeChoice(doc, 'existing')
    expect(pvcChecks(doc)['spec.volumeName']).toBe('Required')
    setVolumeChoice(doc, 'new')
    setSourceKind(doc, 'clone')
    expect(pvcChecks(doc)['spec.dataSource.name']).toBe('Required')
  })

  it('takes the size as the server spells it, for a claim and a claim template', () => {
    expect(storageCauseAlias('spec.resources[storage]')).toBe('spec.resources.requests.storage')
    expect(storageCauseAlias('.spec.resources[storage]')).toBe('spec.resources.requests.storage')
    expect(storageCauseAlias('spec.volumeClaimTemplates[0].spec.resources[storage]'))
      .toBe('spec.volumeClaimTemplates[0].spec.resources.requests.storage')
    expect(storageCauseAlias('spec.resources.limits[storage]')).toBe('spec.resources.limits[storage]')
  })

  it('draws the spec and its fields as targets', () => {
    const paths = pvcTargets(pvc().object, 'main').map(t => t.path)
    expect(paths).toEqual(expect.arrayContaining(['spec', 'spec.resources.requests.storage', 'spec.dataSource.name', 'spec.volumeName']))
  })
})

describe('facts', () => {
  it('reduces a source claim, a snapshot and a volume', () => {
    expect(sourceFacts('persistentvolumeclaims', {
      spec: { storageClassName: 'fast', resources: { requests: { storage: '5Gi' } }, volumeMode: 'Block' }, status: { phase: 'Bound' },
    })).toEqual({ phase: 'Bound', ready: true, size: '5Gi', storageClassName: 'fast', volumeMode: 'Block' })
    expect(sourceFacts(SNAPSHOT_RESOURCE, { status: { readyToUse: false, restoreSize: '1Gi' } }))
      .toEqual({ phase: '', ready: false, size: '1Gi', storageClassName: null, volumeMode: '' })
    expect(volumeFacts({
      metadata: { deletionTimestamp: '2026-12-19T00:00:00Z' },
      spec: { capacity: { storage: '10Gi' }, accessModes: ['ReadWriteMany'], claimRef: { namespace: 'a', name: 'b' } },
      status: { phase: 'Available' },
    })).toEqual({
      storageClassName: '', capacity: '10Gi', accessModes: ['ReadWriteMany'], volumeMode: 'Filesystem',
      claimRef: { namespace: 'a', name: 'b', uid: '' }, phase: 'Available', deleting: true, attributesClass: '',
    })
  })
})

describe('source warnings', () => {
  const base: SourceCheck = {
    kind: 'clone', claimClass: 'fast', provisioner: 'hostpath.csi.k8s.io', driver: 'registered',
    source: { phase: 'Bound', ready: true, size: '1Gi', storageClassName: 'fast', volumeMode: 'Filesystem' },
    sourceProvisioner: 'hostpath.csi.k8s.io', size: '1Gi', volumeMode: 'Filesystem',
  }

  it('says nothing of a good clone, or of no source', () => {
    expect(sourceWarnings(base)).toEqual([])
    expect(sourceWarnings({ ...base, kind: 'none', claimClass: '' })).toEqual([])
  })

  it('a class that cannot provision, a provisioner that is no CSI driver — by its name, without a read', () => {
    expect(sourceWarnings({ ...base, claimClass: '', provisioner: null })[0]).toMatch(/needs a class that provisions/)
    expect(sourceWarnings({ ...base, provisioner: 'rancher.io/local-path', driver: 'unknown', sourceProvisioner: 'rancher.io/local-path' }))
      .toEqual(["This class's provisioner is not a CSI driver: it cannot clone or restore volumes."])
    expect(sourceWarnings({ ...base, driver: 'missing' })).toEqual(["This class's provisioner is not a registered CSI driver; clone and restore need one."])
    expect(isCsiDriverName('hostpath.csi.k8s.io')).toBe(true)
    expect(isCsiDriverName('Disk.CSI.example.com')).toBe(true)
    expect(isCsiDriverName('kubernetes.io/no-provisioner')).toBe(false)
    expect(isCsiDriverName(`${'a'.repeat(60)}.com`)).toBe(false)
  })

  it('a clone: not bound, another driver, another volume mode, too small', () => {
    expect(sourceWarnings({
      ...base, source: { ...base.source as object, phase: 'Pending', volumeMode: 'Block', size: '2Gi' } as SourceCheck['source'],
      sourceProvisioner: 'other.csi.example.com',
    })).toEqual([
      'The source is not bound yet.',
      "The source's class uses another driver: the clone will fail.",
      'The source is a Block volume; this claim asks for Filesystem.',
      "The size must be at least the source's, 2Gi.",
    ])
  })

  it('a clone of a source without a class', () => {
    for (const storageClassName of [null, '']) {
      expect(sourceWarnings({ ...base, source: { ...base.source as object, storageClassName } as SourceCheck['source'], sourceProvisioner: null }))
        .toEqual(['The source has no class: it cannot be cloned.'])
    }
  })

  it('a snapshot not ready; a source not in the namespace', () => {
    expect(sourceWarnings({ ...base, kind: 'snapshot', source: { phase: '', ready: false, size: '', storageClassName: null, volumeMode: '' } }))
      .toEqual(['The snapshot is not ready yet.'])
    expect(sourceWarnings({ ...base, source: 'missing' })).toEqual(['This PVC is not here.'])
  })
})

describe('volume warnings', () => {
  const volume: VolumeFacts = {
    storageClassName: '', capacity: '10Gi', accessModes: ['ReadWriteOnce'], volumeMode: 'Filesystem', claimRef: null,
    phase: 'Available', deleting: false, attributesClass: '',
  }
  const check: VolumeCheck = {
    volume, namespace: 'team-a', name: 'data', claimClass: '', size: '5Gi', accessMode: 'ReadWriteOnce', volumeMode: 'Filesystem',
    attributesClass: '',
  }

  it('says nothing when the claim suits the volume', () => {
    expect(volumeWarnings(check)).toEqual([])
  })

  it('a class that differs — the default set on a claim against a volume without one — size, modes, VolumeAttributesClass', () => {
    expect(volumeWarnings({
      ...check, claimClass: 'local-path', size: '20Gi', accessMode: 'ReadWriteMany', volumeMode: 'Block', attributesClass: 'gold',
    })).toEqual([
      "The volume's class is none; this claim's is local-path.",
      'The volume holds 10Gi; this claim asks for 20Gi.',
      'The volume does not offer ReadWriteMany.',
      'The volume is Filesystem; this claim asks for Block.',
      "The volume's VolumeAttributesClass is none; this claim's is gold.",
    ])
  })

  it('a volume taken, reserved, still holding an old claim or being deleted; one reserved for this claim binds without the match', () => {
    expect(volumeWarnings({ ...check, volume: { ...volume, phase: 'Bound', claimRef: { namespace: 'x', name: 'y', uid: 'u' } } }))
      .toEqual(['This volume is bound to x/y.'])
    expect(volumeWarnings({ ...check, volume: { ...volume, claimRef: { namespace: 'x', name: 'y', uid: '' } } }))
      .toEqual(['This volume is reserved for x/y.'])
    // Retained after its claim went: the old claim's uid keeps a new one of the same name out.
    expect(volumeWarnings({ ...check, volume: { ...volume, phase: 'Released', claimRef: { namespace: 'team-a', name: 'data', uid: 'old' } } }))
      .toEqual(['This volume still holds the claim of team-a/data: clear its claimRef first.'])
    expect(volumeWarnings({ ...check, volume: { ...volume, deleting: true } })).toEqual(['This volume is being deleted.'])
    expect(volumeWarnings({
      ...check, claimClass: 'fast', volume: { ...volume, claimRef: { namespace: 'team-a', name: 'data', uid: '' } },
    })).toEqual([])
  })

  it('"Match the volume" takes its class, size, access mode, volume mode and VolumeAttributesClass', () => {
    const doc = pvc({ resources: { requests: { storage: '1Gi' } } })
    matchVolume(doc, { ...volume, storageClassName: 'manual', accessModes: ['ReadOnlyMany'], volumeMode: 'Block', attributesClass: 'gold' })
    expect(doc.object.spec).toEqual({
      accessModes: ['ReadOnlyMany'], resources: { requests: { storage: '10Gi' } }, storageClassName: 'manual',
      volumeMode: 'Block', volumeAttributesClassName: 'gold',
    })
    matchVolume(doc, volume)
    expect(getAt(doc.object, CLASS_PATH)).toBe('')
    expect(getAt(doc.object, ['spec', 'volumeMode'])).toBeUndefined()
  })
})
