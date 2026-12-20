/**
 * usePvcForm.ts — the state of the PersistentVolumeClaim create page: the
 * shared form state (useCreateDoc) with the claim's rules over it
 * (pvcKinds.ts), the lists it picks from, and the facts it reads of the
 * objects the claim names — its class (when the volume is made, by which
 * provisioner), that provisioner's CSI driver, a clone's or restore's source,
 * a volume bound by name — for the warnings those give.
 *
 * Reads follow what the claim names (useObjectRead.follow): a change of the
 * class, source or volume reads the new one, and a namespace or identity
 * change reads them again. A switch between a new and an existing volume that
 * would remove something entered asks first. An empty size takes the
 * source's size once it is read.
 */
import { computed, watch } from 'vue'
import { useActionDialogsStore } from '@/stores/actionDialogsStore'
import { useDiscoveryStore } from '@/stores/discoveryStore'
import { objectName, requiredSubdomainError } from '../createForm/objectNames'
import { getAt } from '../createForm/objectPath'
import { writeValue } from '../createForm/formDoc'
import {
  CLASS_PATH, PVC_SPEC_OWNED, SIZE_PATH, SNAPSHOT_RESOURCE, SOURCE_PATH, VOLUME_PATH, classFacts, claimClass, claimOwnFacts,
  defaultClassOf, droppedByVolumeChoice, initialPvc, isCsiDriverName, matchVolume, pvcChecks, pvcTargets, sourceFacts,
  sourceKindOf, sourceWarnings, setVolumeChoice, storageCauseAlias, volumeChoiceOf, volumeFacts, volumeWarnings,
  type ClassFacts, type SourceFacts, type VolumeChoice, type VolumeFacts,
} from '../createForm/pvcKinds'
import { metaTargets, useCreateDoc, type PageFormOptions } from './useCreateDoc'
import { useObjectRead, type ObjectRef } from './useObjectRead'
import { PICKERS, usePickerList } from './usePickerList'

type Tab = 'main'

const text = (value: unknown): string => (typeof value === 'string' ? value : '')

export function usePvcForm(options: PageFormOptions) {
  const dialogs = useActionDialogsStore()
  const discovery = useDiscoveryStore()

  const form = useCreateDoc<Tab>(
    { clusterId: options.clusterId, target: options.target, initial: initialPvc(options.namespace) },
    ({ doc }) => ({
      anchors: () => [{ path: ['spec'], owned: PVC_SPEC_OWNED, tab: 'main' }],
      handTargets: () => [...metaTargets<Tab>('main'), ...pvcTargets<Tab>(doc.object, 'main')],
      nameError: () => requiredSubdomainError(doc),
      checks: () => pvcChecks(doc),
      causeAlias: storageCauseAlias,
    }),
  )
  const { doc } = form
  const { clusterId } = options

  /** The page mounts once discovery is ready: whether snapshots are served is taken then, once. */
  const snapshotsServed = Boolean(discovery.getResource(SNAPSHOT_RESOURCE))

  const pickers = {
    classes: usePickerList(clusterId, form.namespace, PICKERS.storageClasses),
    claims: usePickerList(clusterId, form.namespace, PICKERS.cloneSources),
    snapshots: usePickerList(clusterId, form.namespace, PICKERS.volumeSnapshots),
    volumes: usePickerList(clusterId, form.namespace, PICKERS.persistentVolumes),
  }

  const defaults = computed(() => defaultClassOf({
    status: pickers.classes.status.value, truncated: pickers.classes.truncated.value,
    names: pickers.classes.names.value, notes: pickers.classes.notes.value,
  }))
  const volumeChoice = computed(() => volumeChoiceOf(doc))
  const ownClass = computed(() => claimClass(doc, CLASS_PATH, defaults.value))
  const sourceKind = computed(() => sourceKindOf(doc.object))

  // ─── reads ────────────────────────────────────────────────────────────────
  const classReads = useObjectRead<ClassFacts | null>(
    clusterId, form.namespace, (_, object) => classFacts(object), () => null, { namespaced: false },
  )
  const driverReads = useObjectRead<boolean>(clusterId, form.namespace, () => true, () => false, { namespaced: false })
  const volumeReads = useObjectRead<VolumeFacts | null>(
    clusterId, form.namespace, (_, object) => volumeFacts(object), () => null, { namespaced: false },
  )
  const sourceReads = useObjectRead<SourceFacts | null>(clusterId, form.namespace, sourceFacts, () => null)

  const sourceRef = computed<ObjectRef | null>(() => {
    const name = text(getAt(doc.object, [...SOURCE_PATH, 'name'])).trim()
    if (!name || sourceKind.value === 'none') return null
    return { resourceType: sourceKind.value === 'clone' ? 'persistentvolumeclaims' : SNAPSHOT_RESOURCE, name }
  })
  const sourceEntry = computed(() => (sourceRef.value ? sourceReads.entry(sourceRef.value.resourceType, sourceRef.value.name) : undefined))
  const source = computed(() => (sourceEntry.value?.status === 'ready' ? sourceEntry.value.value : null))
  const sourceClass = computed(() => (sourceKind.value === 'clone' ? source.value?.storageClassName || null : null))

  const classFact = (name: string | null) => {
    const entry = name ? classReads.entry('storageclasses', name) : undefined
    return entry?.status === 'ready' ? entry.value : null
  }
  const provisioner = computed(() => classFact(ownClass.value)?.provisioner ?? null)

  const volumeName = computed(() => text(getAt(doc.object, VOLUME_PATH)).trim())
  const volumeEntry = computed(() => (volumeName.value ? volumeReads.entry('persistentvolumes', volumeName.value) : undefined))
  const volume = computed(() => (volumeEntry.value?.status === 'ready' ? volumeEntry.value.value : null))

  classReads.follow(() => [ownClass.value, sourceClass.value]
    .filter((name): name is string => Boolean(name))
    .map(name => ({ resourceType: 'storageclasses', name })))
  // A driver is asked about only for a clone or restore, and only by a name a driver can have.
  driverReads.follow(() => (sourceKind.value !== 'none' && provisioner.value && isCsiDriverName(provisioner.value)
    ? [{ resourceType: 'csidrivers', name: provisioner.value }]
    : []))
  sourceReads.follow(() => (sourceRef.value ? [sourceRef.value] : []))
  volumeReads.follow(() => (volumeChoice.value === 'existing' && volumeName.value
    ? [{ resourceType: 'persistentvolumes', name: volumeName.value }]
    : []))

  // An empty size takes the source's: a clone or restore needs at least that much.
  watch(() => source.value?.size, size => {
    if (size && !text(getAt(doc.object, SIZE_PATH)).trim()) writeValue(doc, SIZE_PATH, size)
  })

  // ─── what the reads say ───────────────────────────────────────────────────
  const sourceNotes = computed(() => {
    if (volumeChoice.value !== 'new') return []
    const driverEntry = provisioner.value ? driverReads.entry('csidrivers', provisioner.value) : undefined
    const own = claimOwnFacts(doc.object)
    return sourceWarnings({
      kind: sourceKind.value,
      claimClass: ownClass.value,
      provisioner: provisioner.value,
      driver: driverEntry?.status === 'ready' ? 'registered' : driverEntry?.status === 'missing' ? 'missing' : 'unknown',
      source: sourceEntry.value?.status === 'missing' ? 'missing' : source.value,
      sourceProvisioner: classFact(sourceClass.value)?.provisioner ?? null,
      size: own.size,
      volumeMode: own.volumeMode,
    })
  })

  const volumeNotes = computed(() => {
    if (volumeChoice.value !== 'existing') return []
    if (volumeEntry.value?.status === 'missing') return ['This volume is not here.']
    if (!volume.value) return []
    return volumeWarnings({
      volume: volume.value,
      namespace: form.namespace.value.trim(),
      name: objectName(doc).trim(),
      claimClass: ownClass.value,
      ...claimOwnFacts(doc.object),
    })
  })

  /** When the volume is made: on first use (WaitForFirstConsumer) the claim stays Pending until a pod mounts it. */
  const classHint = computed(() => {
    if (volumeChoice.value !== 'new') return undefined
    return classFact(ownClass.value)?.bindingMode === 'WaitForFirstConsumer'
      ? 'The volume is made when a pod first uses this claim; until then the claim is Pending.'
      : undefined
  })

  /** Switches between a new and an existing volume; asks first when that removes something entered. */
  async function chooseVolume(next: VolumeChoice): Promise<void> {
    if (next === volumeChoice.value) return
    const dropped = droppedByVolumeChoice(doc.object, next)
    if (dropped.length > 0) {
      const answer = await dialogs.confirm({
        title: next === 'existing' ? 'Bind to an existing volume?' : 'Make a new volume?',
        message: next === 'existing'
          ? 'A volume bound by name is used as it is: the source will be removed.'
          : 'The volume picked will be removed.',
        resourceNames: dropped,
        confirmLabel: 'Change',
        warning: true,
      })
      if (answer !== 'confirm') return
    }
    setVolumeChoice(doc, next)
  }

  /** Takes the bound volume's class, size, access mode, volume mode and VolumeAttributesClass. */
  function matchToVolume(): void {
    if (volume.value) matchVolume(doc, volume.value)
  }

  return {
    ...form, pickers, snapshotsServed, volumeChoice, chooseVolume, sourceKind, sourceNotes, volumeNotes, volume,
    classHint, matchToVolume,
  }
}

export type PvcForm = ReturnType<typeof usePvcForm>
