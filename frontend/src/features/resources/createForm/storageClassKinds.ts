/**
 * storageClassKinds.ts — the StorageClass create page's rules: the new
 * object, the provisioners offered, the default-class annotation and its
 * warnings, and the checks before any call (ValidateStorageClass). Pure.
 *
 * A new class starts with volumeBindingMode WaitForFirstConsumer, though the
 * API's default is Immediate: the volume is made where the first pod runs,
 * which local and zonal disks need. After a create only metadata changes:
 * the provisioner, parameters, reclaim policy and binding mode are fixed;
 * mountOptions, allowVolumeExpansion and allowedTopologies are not.
 *
 * The default class is an annotation, written through the Annotations rows so
 * a value typed there shows in the switch. The beta annotation still counts
 * (the admission plugin reads both); with two default classes the newest wins.
 */
import { getAt, type Path } from './objectPath'
import { nextRowId, setMapKey, writeRows, type FormDoc } from './formDoc'
import { subdomainNameError } from './objectNames'
import { pushTargets } from './fieldPatterns'
import type { DocTarget } from '../composables/useCreateDoc'
import type { Owned } from './schemaView'

export const PROVISIONER_PATH: Path = ['provisioner']
export const PARAMETERS_PATH: Path = ['parameters']
export const RECLAIM_PATH: Path = ['reclaimPolicy']
export const BINDING_PATH: Path = ['volumeBindingMode']
export const EXPANSION_PATH: Path = ['allowVolumeExpansion']
export const MOUNT_OPTIONS_PATH: Path = ['mountOptions']
const ANNOTATIONS_PATH: Path = ['metadata', 'annotations']

export const DEFAULT_CLASS_ANNOTATION = 'storageclass.kubernetes.io/is-default-class'
export const BETA_DEFAULT_CLASS_ANNOTATION = 'storageclass.beta.kubernetes.io/is-default-class'
/** Volumes of this "provisioner" are made by hand (local PersistentVolumes). */
export const NO_PROVISIONER = 'kubernetes.io/no-provisioner'

/** What the hand-made sections own at the root (allowedTopologies is left to Other fields). */
export const STORAGE_CLASS_OWNED: Owned = {
  provisioner: true, parameters: true, reclaimPolicy: true, volumeBindingMode: true, allowVolumeExpansion: true, mountOptions: true,
}

export function initialStorageClass(): Record<string, unknown> {
  return { apiVersion: 'storage.k8s.io/v1', kind: 'StorageClass', metadata: {}, volumeBindingMode: 'WaitForFirstConsumer' }
}

export const RECLAIM_CHOICES: readonly { value: string; label: string }[] = [
  { value: 'Delete', label: 'Delete' },
  { value: 'Retain', label: 'Retain' },
]
export const RECLAIM_HINTS: Record<string, string> = {
  Delete: 'The volume is deleted with its PVC.',
  Retain: 'The volume stays after its PVC is deleted; someone removes it by hand.',
}

export const BINDING_CHOICES: readonly { value: string; label: string }[] = [
  { value: 'WaitForFirstConsumer', label: 'When a pod uses the PVC' },
  { value: 'Immediate', label: 'At once' },
]
export const BINDING_HINTS: Record<string, string> = {
  WaitForFirstConsumer: 'The volume is made where the first pod runs. Local and zonal disks need this.',
  Immediate: "The volume is made when the PVC is created, before the scheduler knows where the pod runs: a zonal disk may end up where the pod can't go.",
}

/** The reclaim policy shown: the API's default when none is set. */
export function reclaimOf(object: Record<string, unknown>): string {
  const value = getAt(object, RECLAIM_PATH)
  return typeof value === 'string' && value ? value : 'Delete'
}

/** The binding mode shown: the API's default when none is set. */
export function bindingOf(object: Record<string, unknown>): string {
  const value = getAt(object, BINDING_PATH)
  return typeof value === 'string' && value ? value : 'Immediate'
}

// ─── what the cluster has ───────────────────────────────────────────────────

/** A class of the cluster, as the page keeps it. */
export interface ClassFacts {
  name: string
  provisioner: string
  isDefault: boolean
}

export function classFacts(item: Record<string, unknown>): ClassFacts | null {
  const name = (item.metadata as { name?: unknown } | undefined)?.name
  if (typeof name !== 'string') return null
  const provisioner = typeof item.provisioner === 'string' ? item.provisioner : ''
  return { name, provisioner, isDefault: isDefaultClass(item) }
}

/** A provisioner to offer: from a CSI driver, from the classes that use it, or the no-provisioner. */
export interface ProvisionerOption {
  value: string
  label: string
}

/** CSI drivers first, then the provisioners classes use that are no driver, then no-provisioner. */
export function provisionerOptions(drivers: readonly string[], classes: readonly ClassFacts[]): ProvisionerOption[] {
  const usedBy = new Map<string, string[]>()
  for (const cls of classes) if (cls.provisioner) usedBy.set(cls.provisioner, [...usedBy.get(cls.provisioner) ?? [], cls.name])
  const notes = (value: string, csi: boolean) => {
    const parts = csi ? ['CSI'] : []
    const users = usedBy.get(value)
    if (users) parts.push(`used by ${users.join(', ')}`)
    if (value === NO_PROVISIONER) parts.push('volumes made by hand')
    return parts.length > 0 ? `${value} (${parts.join(', ')})` : value
  }
  const out: ProvisionerOption[] = [...drivers].sort((a, b) => a.localeCompare(b)).map(value => ({ value, label: notes(value, true) }))
  const named = new Set(drivers)
  for (const value of [...usedBy.keys()].sort((a, b) => a.localeCompare(b))) {
    if (!named.has(value)) out.push({ value, label: notes(value, false) })
    named.add(value)
  }
  if (!named.has(NO_PROVISIONER)) out.push({ value: NO_PROVISIONER, label: notes(NO_PROVISIONER, false) })
  return out
}

/** The classes whose parameters can be copied: those of the same provisioner. */
export function copySources(classes: readonly ClassFacts[], provisioner: string): string[] {
  return classes.filter(cls => provisioner && cls.provisioner === provisioner).map(cls => cls.name).sort((a, b) => a.localeCompare(b))
}

/** A class's parameters, as strings. */
export function parametersOf(object: Record<string, unknown>): Record<string, string> {
  const map = getAt(object, PARAMETERS_PATH)
  const out: Record<string, string> = {}
  if (typeof map === 'object' && map !== null && !Array.isArray(map)) {
    for (const [key, value] of Object.entries(map)) out[key] = String(value ?? '')
  }
  return out
}

/** Replaces the parameters with a copy (through the field's rows). */
export function setParameters(doc: FormDoc, parameters: Record<string, string>): void {
  writeRows(doc, PARAMETERS_PATH, Object.entries(parameters).map(([key, value]) => ({ id: nextRowId(), key, value })))
}

// ─── the default class ──────────────────────────────────────────────────────

/** A StorageClass marked the cluster's default — one of the cluster's or the one being made. */
export function isDefaultClass(object: Record<string, unknown>): boolean {
  const map = getAt(object, ANNOTATIONS_PATH) as Record<string, unknown> | undefined
  return map?.[DEFAULT_CLASS_ANNOTATION] === 'true' || map?.[BETA_DEFAULT_CLASS_ANNOTATION] === 'true'
}

/** The switch: sets the annotation, or removes both (a beta one typed in Annotations included). */
export function setDefaultClass(doc: FormDoc, on: boolean): void {
  setMapKey(doc, ANNOTATIONS_PATH, DEFAULT_CLASS_ANNOTATION, on ? 'true' : undefined, [BETA_DEFAULT_CLASS_ANNOTATION])
}

function otherDefaults(classes: readonly ClassFacts[], name: string): string[] {
  return classes.filter(cls => cls.isDefault && cls.name !== name).map(cls => cls.name)
}

/**
 * What the page says of the cluster's default class (null when the list was
 * not read in full): with the switch off, which class is the default now;
 * with it on, the warning of a second default.
 */
export function defaultClassNote(classes: readonly ClassFacts[] | null, name: string, on: boolean): string | null {
  if (!classes) return null
  const others = otherDefaults(classes, name)
  if (!on) return others.length > 0 ? `The default class now: ${others.join(', ')}.` : 'The cluster has no default class now.'
  if (others.length === 0) return null
  const which = others.length === 1 ? `${others[0]} is` : `${others.join(', ')} are`
  return `${which} the default class already. With two, PVCs without a class get the newest one.`
}

// ─── checks and targets ─────────────────────────────────────────────────────

const QUALIFIED_NAME = /^([A-Za-z0-9][-A-Za-z0-9_.]*)?[A-Za-z0-9]$/
const MAX_PARAMETERS = 512
const MAX_PARAMETERS_SIZE = 256 * 1024

/** ValidateQualifiedName, as the API runs it on the provisioner (lower-cased). */
export function qualifiedNameError(value: string): string | null {
  const parts = value.toLowerCase().split('/')
  if (parts.length > 2) return 'A name, or a prefix and a name: example.com/my-driver'
  const name = parts[parts.length - 1]
  if (!name) return 'The name after the prefix is missing'
  if (name.length > 63) return 'The name must be at most 63 characters'
  if (!QUALIFIED_NAME.test(name)) return 'Letters, digits, "-", "_" and "."; starting and ending with a letter or digit'
  if (parts.length === 2) {
    if (!parts[0]) return 'The prefix before "/" is missing'
    const prefix = subdomainNameError(parts[0])
    if (prefix) return `Prefix: ${prefix.charAt(0).toLowerCase()}${prefix.slice(1)}`
  }
  return null
}

/** The checks before any call (ValidateStorageClass), by field path. */
export function storageClassChecks(doc: FormDoc): Record<string, string> {
  const errors: Record<string, string> = {}
  const provisioner = getAt(doc.object, PROVISIONER_PATH)
  const text = typeof provisioner === 'string' ? provisioner.trim() : ''
  if (!text) errors.provisioner = 'Required'
  else {
    const error = qualifiedNameError(text)
    if (error) errors.provisioner = error
  }
  const parameters = Object.entries(parametersOf(doc.object))
  if (parameters.length > MAX_PARAMETERS) errors.parameters = `At most ${MAX_PARAMETERS} parameters`
  else {
    const size = parameters.reduce((sum, [key, value]) => sum + new TextEncoder().encode(key + value).length, 0)
    if (size > MAX_PARAMETERS_SIZE) errors.parameters = 'The parameters must be at most 256 KiB together'
  }
  return errors
}

export function storageClassTargets<Tab extends string>(object: Record<string, unknown>, tab: Tab): DocTarget<Tab>[] {
  const out: DocTarget<Tab>[] = []
  pushTargets(out, object, [], ['provisioner', 'parameters', 'reclaimPolicy', 'volumeBindingMode', 'allowVolumeExpansion', 'mountOptions'], tab)
  return out
}
