/**
 * variants.ts — fields where exactly one of several shapes may be set: an
 * environment variable's source (value, a ConfigMap key, a Secret key, a pod
 * field, a container resource), an envFrom's source, an update strategy, a
 * probe's or hook's handler, a seccomp profile's type, a volume's source.
 * Pure functions over the form's object.
 *
 * Which variant is chosen is read from the object — the key that is there —
 * never kept beside it, so a form rebuilt from an object (YAML, editing an
 * existing one) shows the same choice. Switching removes the other variants'
 * keys, with their drafts and errors: the server refuses an env var with both
 * value and valueFrom, a volume with two sources.
 */
import { getAt, type Path } from './objectPath'
import { removeField, writeValue, type FormDoc } from './formDoc'

// ─── environment variables ───────────────────────────────────────────────────

export type EnvSource = 'value' | 'configMapKeyRef' | 'secretKeyRef' | 'fieldRef' | 'resourceFieldRef'

const ENV_REFS: readonly EnvSource[] = ['configMapKeyRef', 'secretKeyRef', 'fieldRef', 'resourceFieldRef']

/** The source of the env var at path. */
export function envSourceOf(doc: FormDoc, path: Path): EnvSource {
  const valueFrom = getAt(doc.object, [...path, 'valueFrom'])
  if (typeof valueFrom === 'object' && valueFrom !== null) {
    for (const ref of ENV_REFS) if (ref in valueFrom) return ref
  }
  return 'value'
}

/** Switches the env var at path to another source, dropping the old one. */
export function setEnvSource(doc: FormDoc, path: Path, source: EnvSource): void {
  if (envSourceOf(doc, path) === source) return
  if (source === 'value') {
    removeField(doc, [...path, 'valueFrom'])
    return
  }
  removeField(doc, [...path, 'value'])
  removeField(doc, [...path, 'valueFrom'])
  writeValue(doc, [...path, 'valueFrom'], { [source]: {} })
}

export type EnvFromSource = 'configMapRef' | 'secretRef'

export function envFromSourceOf(doc: FormDoc, path: Path): EnvFromSource {
  const item = getAt(doc.object, path)
  return typeof item === 'object' && item !== null && 'secretRef' in item ? 'secretRef' : 'configMapRef'
}

/** Switches an envFrom entry between a ConfigMap and a Secret; the name and prefix stay. */
export function setEnvFromSource(doc: FormDoc, path: Path, source: EnvFromSource): void {
  const current = envFromSourceOf(doc, path)
  if (current === source) return
  const ref = getAt(doc.object, [...path, current])
  removeField(doc, [...path, current])
  writeValue(doc, [...path, source], typeof ref === 'object' && ref !== null ? { ...ref } : {})
}

// ─── update strategies ───────────────────────────────────────────────────────

/** The strategy type at path (strategy / updateStrategy), or the default when unset. */
export function strategyTypeOf(doc: FormDoc, path: Path, defaultType: string): string {
  const type = getAt(doc.object, [...path, 'type'])
  return typeof type === 'string' ? type : defaultType
}

/**
 * Switches an update strategy: its rollingUpdate settings go with the old
 * type (the server refuses them under Recreate or OnDelete); the default type
 * is left unset.
 */
export function setStrategyType(doc: FormDoc, path: Path, type: string, defaultType: string): void {
  if (strategyTypeOf(doc, path, defaultType) === type) return
  removeField(doc, path)
  if (type !== defaultType) writeValue(doc, [...path, 'type'], type)
}

// ─── probe and hook handlers ─────────────────────────────────────────────────

/** How a probe checks a container. */
export const PROBE_HANDLERS = ['httpGet', 'tcpSocket', 'exec', 'grpc'] as const
/** What a lifecycle hook does (tcpSocket is deprecated but still read). */
export const HOOK_HANDLERS = ['exec', 'httpGet', 'sleep', 'tcpSocket'] as const

export type Handler = (typeof PROBE_HANDLERS)[number] | (typeof HOOK_HANDLERS)[number]

/** What a hook may run, as offered: a pause only where the cluster runs it (sleep, on from 1.30). */
export function hookChoices(sleepSupported: boolean): { value: Handler; label: string }[] {
  return [
    { value: 'exec', label: 'Command' },
    { value: 'httpGet', label: 'HTTP GET' },
    ...(sleepSupported ? [{ value: 'sleep' as const, label: 'Pause' }] : []),
  ]
}

/** The handler of the probe or hook at path, or null when none is set. */
export function handlerOf(doc: FormDoc, path: Path, handlers: readonly Handler[]): Handler | null {
  const value = getAt(doc.object, path)
  if (typeof value !== 'object' || value === null) return null
  return handlers.find(handler => handler in value) ?? null
}

/** Switches a probe's or hook's handler, dropping the old one; its timings stay. */
export function setHandler(doc: FormDoc, path: Path, handlers: readonly Handler[], handler: Handler): void {
  if (handlerOf(doc, path, handlers) === handler) return
  for (const other of handlers) removeField(doc, [...path, other])
  writeValue(doc, [...path, handler], {})
}

// ─── seccomp ─────────────────────────────────────────────────────────────────

export type SeccompType = '' | 'RuntimeDefault' | 'Unconfined' | 'Localhost'

export function seccompTypeOf(doc: FormDoc, path: Path): SeccompType {
  const type = getAt(doc.object, [...path, 'type'])
  return type === 'RuntimeDefault' || type === 'Unconfined' || type === 'Localhost' ? type : ''
}

/** Sets a seccomp profile's type ("" removes the profile); localhostProfile goes with any type but Localhost. */
export function setSeccompType(doc: FormDoc, path: Path, type: SeccompType): void {
  if (type === '') {
    removeField(doc, path)
    return
  }
  if (type !== 'Localhost') removeField(doc, [...path, 'localhostProfile'])
  writeValue(doc, [...path, 'type'], type)
}

// ─── keeping a chosen variant ────────────────────────────────────────────────

/**
 * Whether an empty object at path is a chosen variant, kept when the object
 * is pruned: an env var's valueFrom and its source, an envFrom's source, a
 * volume's source. An emptyDir is meant empty; the others are not, and kept
 * they let the server say what they lack instead of dropping the choice.
 */
export function isChosenVariant(path: Path): boolean {
  const n = path.length
  const at = (back: number) => path[n - back]
  if (typeof at(2) === 'number' && (at(3) === 'volumes' || at(3) === 'envFrom')) return true
  if (at(1) === 'valueFrom' && typeof at(2) === 'number' && at(3) === 'env') return true
  if (at(2) === 'valueFrom' && typeof at(3) === 'number' && at(4) === 'env') return true
  return false
}

// ─── volume sources ──────────────────────────────────────────────────────────

/** The sources a volume may have apart from its name: every key but name. */
function sourceKeys(volume: unknown): string[] {
  return typeof volume === 'object' && volume !== null ? Object.keys(volume).filter(key => key !== 'name') : []
}

/**
 * Switches the volume at path to a hand-made source (an empty one: the user
 * picks its object), or to "other": no source until one is added in Other
 * fields. Every other source key goes.
 */
export function setVolumeSource(doc: FormDoc, path: Path, source: string | 'other'): void {
  const volume = getAt(doc.object, path)
  const keys = sourceKeys(volume)
  if (source !== 'other' && keys.length === 1 && keys[0] === source) return
  for (const key of keys) removeField(doc, [...path, key])
  if (source !== 'other') writeValue(doc, [...path, source], {})
}
