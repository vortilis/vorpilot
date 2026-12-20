/**
 * pvcKinds.ts — the rules of a claim's spec: a PersistentVolumeClaim's page and
 * a StatefulSet's claim templates. Its StorageClass (the cluster's default,
 * none, or one named), a new volume (made by the class, maybe from a source)
 * or an existing one bound by name, the checks before any call, where a
 * server error lands, the facts read of the objects it names and the
 * warnings they give. Pure.
 *
 * The rules follow the API server and the volume controllers:
 * - the server requires one access mode and a positive storage request, and
 *   spells the size's path "spec.resources[storage]";
 * - a claim with no class gets the default one at create (admission), even
 *   with volumeName;
 * - a claim naming a volume is bound to it at once (no provisioning, so a
 *   source is ignored), when the volume is not taken and its class, size,
 *   access modes, volume mode and VolumeAttributesClass suit the claim;
 *   a volume reserved for this very claim (claimRef without uid) is bound
 *   without that check; a claimRef with a uid is a claim that existed, so a
 *   Released volume keeps a new claim of the same name out until it is cleared;
 * - only a CSI driver clones a claim or restores a snapshot; a clone needs
 *   the source bound, with a class, made by the same driver, and no smaller
 *   request.
 * Warnings never stop a create: the server takes such a claim, which then
 * stays Pending or comes up empty.
 */
import { getAt, type Path } from './objectPath'
import { hideField, isShown, removeField, showField, writeValue, type FormDoc } from './formDoc'
import { subdomainNameError } from './objectNames'
import { pushTargets } from './fieldPatterns'
import { parseMemValue } from '@/lib/k8sResourceParsers'
import type { Owned } from './schemaView'
import type { DocTarget } from '../composables/useCreateDoc'

type ClaimObject = Record<string, unknown>

const str = (value: unknown): string => (typeof value === 'string' ? value : '')

// ─── the StorageClass ────────────────────────────────────────────────────────

export type ClassMode = 'default' | 'none' | 'named'

/** The class of the claim spec whose storageClassName is at path: "A class…" with none picked yet is a shown mark. */
export function classModeOf(doc: FormDoc, path: Path): ClassMode {
  const value = getAt(doc.object, path)
  if (value === '') return 'none'
  if (value !== undefined || isShown(doc, path)) return 'named'
  return 'default'
}

export function setClassMode(doc: FormDoc, path: Path, mode: ClassMode): void {
  if (mode === 'named') {
    if (getAt(doc.object, path) === '') writeValue(doc, path, undefined)
    showField(doc, path)
    return
  }
  hideField(doc, path)
  writeValue(doc, path, mode === 'none' ? '' : undefined)
}

/** What the list of StorageClasses says of the default: the names marked default, and whether the list is whole. */
export interface DefaultClass {
  names: string[]
  /** Read in full: "no default" can be said. */
  complete: boolean
}

export function defaultClassOf(list: {
  status: string; truncated: boolean; names: readonly string[]; notes: Readonly<Record<string, string>>
}): DefaultClass {
  if (list.status !== 'ready') return { names: [], complete: false }
  return { names: list.names.filter(name => list.notes[name] === 'default'), complete: !list.truncated }
}

/** The label of "the cluster's default class": its name when there is one. */
export function defaultClassLabel(defaults: DefaultClass): string {
  if (defaults.names.length === 1) return `The cluster's default class (${defaults.names[0]})`
  if (defaults.names.length > 1) return "The cluster's default class (several are marked default)"
  return "The cluster's default class"
}

/** No class is marked default: a claim left to the default gets none. */
export function noDefaultClass(defaults: DefaultClass): boolean {
  return defaults.complete && defaults.names.length === 0
}

/**
 * The class the claim ends up with: its own, "" (none — also the default when
 * the cluster has none), the default's name; null when that is not known
 * (the list unread, several defaults, a class not picked yet).
 */
export function claimClass(doc: FormDoc, path: Path, defaults: DefaultClass): string | null {
  switch (classModeOf(doc, path)) {
    case 'none':
      return ''
    case 'named':
      return str(getAt(doc.object, path)) || null
    default:
      if (defaults.names.length === 1) return defaults.names[0]
      return noDefaultClass(defaults) ? '' : null
  }
}

// ─── access and volume modes ─────────────────────────────────────────────────

export const ACCESS_MODES = [
  { value: 'ReadWriteOnce', label: 'ReadWriteOnce: one node reads and writes' },
  { value: 'ReadOnlyMany', label: 'ReadOnlyMany: many nodes read' },
  { value: 'ReadWriteMany', label: 'ReadWriteMany: many nodes read and write' },
  { value: 'ReadWriteOncePod', label: 'ReadWriteOncePod: one pod reads and writes' },
] as const

/** The one access mode the form offers (the first one set), ReadWriteOnce by default. */
export function accessModeOf(object: ClaimObject, spec: Path): string {
  const modes = getAt(object, [...spec, 'accessModes'])
  return Array.isArray(modes) && typeof modes[0] === 'string' ? modes[0] : 'ReadWriteOnce'
}

export const VOLUME_MODES = [
  { value: '', label: 'Filesystem' },
  { value: 'Block', label: 'Block (a raw device)' },
] as const

const volumeModeOf = (object: ClaimObject): string => str(getAt(object, ['spec', 'volumeMode'])) || 'Filesystem'

// ─── the claim ───────────────────────────────────────────────────────────────

const SPEC: Path = ['spec']
export const CLASS_PATH: Path = ['spec', 'storageClassName']
export const SIZE_PATH: Path = ['spec', 'resources', 'requests', 'storage']
export const VOLUME_PATH: Path = ['spec', 'volumeName']
export const SOURCE_PATH: Path = ['spec', 'dataSource']

/** A new claim: ReadWriteOnce, the cluster's default class. */
export function initialPvc(namespace: string): ClaimObject {
  return {
    apiVersion: 'v1', kind: 'PersistentVolumeClaim', metadata: namespace ? { namespace } : {},
    spec: { accessModes: ['ReadWriteOnce'] },
  }
}

/**
 * What the hand-made sections own in the spec. All of requests: only storage
 * counts in a claim's requests, and a map cannot be owned in part.
 */
export const PVC_SPEC_OWNED: Owned = {
  storageClassName: true, accessModes: true, resources: { requests: true }, volumeMode: true, volumeName: true, dataSource: true,
}

// ─── a new volume, or an existing one ────────────────────────────────────────

export type VolumeChoice = 'new' | 'existing'

export function volumeChoiceOf(doc: FormDoc): VolumeChoice {
  return getAt(doc.object, VOLUME_PATH) !== undefined || isShown(doc, VOLUME_PATH) ? 'existing' : 'new'
}

/** What a switch would remove that was entered: a source picked (to existing), a volume (to new). */
export function droppedByVolumeChoice(object: ClaimObject, next: VolumeChoice): string[] {
  if (next === 'existing' && str(getAt(object, [...SOURCE_PATH, 'name']))) return ['spec.dataSource']
  if (next === 'new' && str(getAt(object, VOLUME_PATH))) return ['spec.volumeName']
  return []
}

/** A volume bound by name is not made, so its source would be ignored: one or the other. */
export function setVolumeChoice(doc: FormDoc, next: VolumeChoice): void {
  if (next === 'existing') {
    removeField(doc, SOURCE_PATH)
    showField(doc, VOLUME_PATH)
  } else {
    removeField(doc, VOLUME_PATH)
  }
}

// ─── a source ────────────────────────────────────────────────────────────────

export type SourceKind = 'none' | 'clone' | 'snapshot'

const SNAPSHOT_GROUP = 'snapshot.storage.k8s.io'
/** The snapshots' resource, by group: another group may serve "volumesnapshots" too. */
export const SNAPSHOT_RESOURCE = `${SNAPSHOT_GROUP}.volumesnapshots`

export function sourceKindOf(object: ClaimObject): SourceKind {
  const kind = getAt(object, [...SOURCE_PATH, 'kind'])
  if (kind === 'PersistentVolumeClaim') return 'clone'
  if (kind === 'VolumeSnapshot') return 'snapshot'
  return 'none'
}

/** Switches the source; the name is picked after. apiGroup only for a snapshot (a claim's group is core). */
export function setSourceKind(doc: FormDoc, kind: SourceKind): void {
  if (sourceKindOf(doc.object) === kind) return
  removeField(doc, SOURCE_PATH)
  if (kind === 'clone') writeValue(doc, SOURCE_PATH, { kind: 'PersistentVolumeClaim' })
  if (kind === 'snapshot') writeValue(doc, SOURCE_PATH, { apiGroup: SNAPSHOT_GROUP, kind: 'VolumeSnapshot' })
}

// ─── checks ──────────────────────────────────────────────────────────────────

/** A positive size, or why not (the field's own type check has said whether it is a quantity). */
function sizeError(size: string): string | null {
  if (!size.trim()) return 'Required'
  const bytes = parseMemValue(size.trim())
  return bytes !== null && bytes <= 0 ? 'Must be more than 0' : null
}

/**
 * The checks before any call, by field path: a positive size, a class picked
 * when "A class…" is chosen (a DNS subdomain), a volume when an existing one
 * is chosen, a source's name.
 */
export function pvcChecks(doc: FormDoc): Record<string, string> {
  const errors: Record<string, string> = {}
  const size = sizeError(str(getAt(doc.object, SIZE_PATH)))
  if (size) errors['spec.resources.requests.storage'] = size
  if (classModeOf(doc, CLASS_PATH) === 'named') {
    const name = str(getAt(doc.object, CLASS_PATH)).trim()
    const bad = name ? subdomainNameError(name) : 'Required'
    if (bad) errors['spec.storageClassName'] = bad
  }
  if (volumeChoiceOf(doc) === 'existing' && !str(getAt(doc.object, VOLUME_PATH)).trim()) errors['spec.volumeName'] = 'Required'
  if (sourceKindOf(doc.object) !== 'none' && !str(getAt(doc.object, [...SOURCE_PATH, 'name'])).trim()) {
    errors['spec.dataSource.name'] = 'Required'
  }
  return errors
}

// ─── where a server error lands ──────────────────────────────────────────────

const SPEC_FIELDS = [
  '', 'storageClassName', 'accessModes', 'resources.requests.storage', 'volumeMode', 'volumeName',
  'dataSource', 'dataSource.name', 'dataSource.kind', 'dataSource.apiGroup',
]

/** Every field the page draws, with the spec (the anchor of Other fields: dataSourceRef's errors land there). */
export function pvcTargets<Tab extends string>(object: ClaimObject, tab: Tab): DocTarget<Tab>[] {
  const out: DocTarget<Tab>[] = []
  pushTargets(out, object, SPEC, SPEC_FIELDS, tab)
  return out
}

/** The server spells a claim's size "…resources[storage]": the object's path is …resources.requests.storage. */
export function storageCauseAlias(causePath: string): string {
  const match = /^\.?(.*\.)?resources\[storage\]$/.exec(causePath)
  return match ? `${match[1] ?? ''}resources.requests.storage` : causePath
}

// ─── facts of the objects a claim names ──────────────────────────────────────

export interface ClassFacts {
  provisioner: string
  bindingMode: string
}

export function classFacts(object: Record<string, unknown>): ClassFacts {
  return { provisioner: str(object.provisioner), bindingMode: str(object.volumeBindingMode) || 'Immediate' }
}

/** A source of a clone or a restore: its phase, size, class and mode (a claim), or readiness and size (a snapshot). */
export interface SourceFacts {
  /** A claim's phase; "" for a snapshot. */
  phase: string
  ready: boolean
  /** The size a new claim needs at least: a claim's request, a snapshot's restoreSize. */
  size: string
  /** A claim's class (null: none set); a snapshot's is not known here. */
  storageClassName: string | null
  /** A claim's volume mode; "" for a snapshot (it is in its content, not read). */
  volumeMode: string
}

export function sourceFacts(resourceType: string, object: Record<string, unknown>): SourceFacts {
  if (resourceType === SNAPSHOT_RESOURCE) {
    const status = (object.status ?? {}) as Record<string, unknown>
    return { phase: '', ready: status.readyToUse === true, size: str(status.restoreSize), storageClassName: null, volumeMode: '' }
  }
  const spec = (object.spec ?? {}) as Record<string, unknown>
  const className = spec.storageClassName
  return {
    phase: str((object.status as { phase?: unknown } | undefined)?.phase),
    ready: true,
    size: str(getAt(spec, ['resources', 'requests', 'storage'])),
    storageClassName: typeof className === 'string' ? className : null,
    volumeMode: str(spec.volumeMode) || 'Filesystem',
  }
}

export interface VolumeFacts {
  storageClassName: string
  capacity: string
  accessModes: string[]
  volumeMode: string
  claimRef: { namespace: string; name: string; uid: string } | null
  phase: string
  deleting: boolean
  attributesClass: string
}

export function volumeFacts(object: Record<string, unknown>): VolumeFacts {
  const spec = (object.spec ?? {}) as Record<string, unknown>
  const ref = spec.claimRef as Record<string, unknown> | undefined
  return {
    storageClassName: str(spec.storageClassName),
    capacity: str(getAt(spec, ['capacity', 'storage'])),
    accessModes: Array.isArray(spec.accessModes) ? spec.accessModes.filter((m): m is string => typeof m === 'string') : [],
    volumeMode: str(spec.volumeMode) || 'Filesystem',
    claimRef: ref && str(ref.name) ? { namespace: str(ref.namespace), name: str(ref.name), uid: str(ref.uid) } : null,
    phase: str((object.status as { phase?: unknown } | undefined)?.phase),
    deleting: Boolean((object.metadata as { deletionTimestamp?: unknown } | undefined)?.deletionTimestamp),
    attributesClass: str(spec.volumeAttributesClassName),
  }
}

// ─── warnings ────────────────────────────────────────────────────────────────

/**
 * Whether a provisioner's name can be a CSI driver's (a DNS subdomain of at
 * most 63, letters in either case, as the server checks it): "rancher.io/local-path" cannot.
 */
export function isCsiDriverName(name: string): boolean {
  return name.length <= 63 && subdomainNameError(name.toLowerCase()) === null
}

/** a < b, as quantities; false when either cannot be read. */
function smaller(a: string, b: string): boolean {
  const x = parseMemValue(a.trim())
  const y = parseMemValue(b.trim())
  return x !== null && y !== null && x < y
}

export interface SourceCheck {
  kind: SourceKind
  /** The class the claim ends up with (claimClass). */
  claimClass: string | null
  /** The provisioner of that class, when read. */
  provisioner: string | null
  /** The read of csidrivers/<provisioner>, when its name can be one. */
  driver: 'registered' | 'missing' | 'unknown'
  /** The source, when read; missing: it is not in the namespace. */
  source: SourceFacts | 'missing' | null
  /** The provisioner of the source's class (a clone), when read. */
  sourceProvisioner: string | null
  size: string
  volumeMode: string
}

/** What may go wrong with a clone or a restore. */
export function sourceWarnings(check: SourceCheck): string[] {
  if (check.kind === 'none') return []
  const out: string[] = []
  if (check.claimClass === '') out.push('A clone or restore needs a class that provisions volumes.')
  else if (check.provisioner !== null) {
    if (!isCsiDriverName(check.provisioner)) {
      out.push("This class's provisioner is not a CSI driver: it cannot clone or restore volumes.")
    } else if (check.driver === 'missing') {
      out.push("This class's provisioner is not a registered CSI driver; clone and restore need one.")
    }
  }
  const source = check.source
  if (source === 'missing') {
    out.push(check.kind === 'clone' ? 'This PVC is not here.' : 'This snapshot is not here.')
    return out
  }
  if (!source) return out
  if (check.kind === 'clone') {
    if (source.phase && source.phase !== 'Bound') out.push('The source is not bound yet.')
    // The provisioner refuses a source without a class: it cannot tell which driver made it.
    if (!source.storageClassName) out.push('The source has no class: it cannot be cloned.')
    if (check.provisioner !== null && check.sourceProvisioner !== null && check.provisioner !== check.sourceProvisioner) {
      out.push("The source's class uses another driver: the clone will fail.")
    }
    if (source.volumeMode && source.volumeMode !== check.volumeMode) {
      out.push(`The source is a ${source.volumeMode} volume; this claim asks for ${check.volumeMode}.`)
    }
  } else if (!source.ready) {
    out.push('The snapshot is not ready yet.')
  }
  if (source.size && check.size && smaller(check.size, source.size)) {
    out.push(`The size must be at least the source's, ${source.size}.`)
  }
  return out
}

export interface VolumeCheck {
  volume: VolumeFacts
  /** This claim's namespace and name. */
  namespace: string
  name: string
  claimClass: string | null
  size: string
  accessMode: string
  volumeMode: string
  attributesClass: string
}

/** Why a claim would not bind to the volume it names (it then stays Pending). */
export function volumeWarnings(check: VolumeCheck): string[] {
  const { volume } = check
  const out: string[] = []
  if (volume.deleting) out.push('This volume is being deleted.')
  const ref = volume.claimRef
  // Reserved for this very claim (its name, no uid yet): bound without the match below.
  // A uid names a claim that existed: a new one with the same name is another claim.
  if (ref && ref.namespace === check.namespace && ref.name === check.name && !ref.uid) return out
  if (ref) {
    const claim = `${ref.namespace}/${ref.name}`
    if (volume.phase === 'Bound') out.push(`This volume is bound to ${claim}.`)
    else if (volume.phase === 'Available') out.push(`This volume is reserved for ${claim}.`)
    else out.push(`This volume still holds the claim of ${claim}: clear its claimRef first.`)
  }
  if (check.claimClass !== null && check.claimClass !== volume.storageClassName) {
    const theirs = volume.storageClassName || 'none'
    const mine = check.claimClass || 'none'
    out.push(`The volume's class is ${theirs}; this claim's is ${mine}.`)
  }
  if (volume.capacity && check.size && smaller(volume.capacity, check.size)) {
    out.push(`The volume holds ${volume.capacity}; this claim asks for ${check.size}.`)
  }
  if (volume.accessModes.length > 0 && !volume.accessModes.includes(check.accessMode)) {
    out.push(`The volume does not offer ${check.accessMode}.`)
  }
  if (volume.volumeMode !== check.volumeMode) out.push(`The volume is ${volume.volumeMode}; this claim asks for ${check.volumeMode}.`)
  if (volume.attributesClass !== check.attributesClass) {
    out.push(`The volume's VolumeAttributesClass is ${volume.attributesClass || 'none'}; this claim's is ${check.attributesClass || 'none'}.`)
  }
  return out
}

/** The volume's class, size, access mode, volume mode and VolumeAttributesClass, written into the claim. */
export function matchVolume(doc: FormDoc, volume: VolumeFacts): void {
  if (volume.storageClassName) {
    showField(doc, CLASS_PATH)
    writeValue(doc, CLASS_PATH, volume.storageClassName)
  } else {
    setClassMode(doc, CLASS_PATH, 'none')
  }
  if (volume.capacity) writeValue(doc, SIZE_PATH, volume.capacity)
  if (volume.accessModes.length > 0 && !volume.accessModes.includes(accessModeOf(doc.object, SPEC))) {
    writeValue(doc, [...SPEC, 'accessModes'], [volume.accessModes[0]])
  }
  writeValue(doc, [...SPEC, 'volumeMode'], volume.volumeMode === 'Filesystem' ? undefined : volume.volumeMode)
  writeValue(doc, [...SPEC, 'volumeAttributesClassName'], volume.attributesClass || undefined)
}

/** The claim's own facts the warnings compare: size, access mode, volume mode, VolumeAttributesClass. */
export function claimOwnFacts(object: ClaimObject): { size: string; accessMode: string; volumeMode: string; attributesClass: string } {
  return {
    size: str(getAt(object, SIZE_PATH)),
    accessMode: accessModeOf(object, SPEC),
    volumeMode: volumeModeOf(object),
    attributesClass: str(getAt(object, ['spec', 'volumeAttributesClassName'])),
  }
}
