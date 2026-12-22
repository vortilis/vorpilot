/**
 * podSecurity.ts — Pod Security admission on a new Namespace: the three
 * level labels (pod-security.kubernetes.io/enforce, warn, audit), the preset,
 * and the checks of all six labels (with the -version ones) before any call,
 * as the admission plugin parses them (ParseLevel, ParseVersion). Pure.
 *
 * The labels are written through the Labels field's rows (setMapKey), so a
 * label typed there shows in the choice and the other way
 * round. The version labels are not offered (no label means "latest"); typed
 * in Labels they are checked too.
 *
 * Where errors land: a level label's at its choice, under its own key in the
 * bracket form the server uses (metadata.labels[pod-security.kubernetes.io/enforce]);
 * a version label's on the Labels field, named in the text — from the checks
 * and from the server alike (the bracket path lands on metadata.labels there).
 */
import { setMapKey, type FormDoc } from './formDoc'
import { getAt, type Path } from './objectPath'
import type { DocTarget } from '../composables/useCreateDoc'

export type PsaMode = 'enforce' | 'warn' | 'audit'
export type PsaLevel = 'privileged' | 'baseline' | 'restricted'

export const PSA_MODES: readonly PsaMode[] = ['enforce', 'warn', 'audit']
const PSA_LEVELS: readonly PsaLevel[] = ['privileged', 'baseline', 'restricted']

const LABELS_PATH: Path = ['metadata', 'labels']
const PREFIX = 'pod-security.kubernetes.io/'

const levelLabel = (mode: PsaMode): string => `${PREFIX}${mode}`
const versionLabel = (mode: PsaMode): string => `${PREFIX}${mode}-version`

/** Where a level label's error is kept (the server's cause path, bracket form). */
export const levelErrorKey = (mode: PsaMode): string => `metadata.labels[${levelLabel(mode)}]`

/** The choices of a mode: '' is "Not set". */
export const LEVEL_CHOICES: readonly { value: PsaLevel | ''; label: string }[] = [
  { value: '', label: 'Not set' },
  { value: 'privileged', label: 'privileged' },
  { value: 'baseline', label: 'baseline' },
  { value: 'restricted', label: 'restricted' },
]

export const MODE_TITLES: Record<PsaMode, string> = { enforce: 'Enforce', warn: 'Warn', audit: 'Audit' }

/** What each mode does with a pod that breaks the level. */
export const MODE_HINTS: Record<PsaMode, string> = {
  enforce: 'Pods that break the level are refused.',
  warn: 'The user who creates such a pod gets a warning; the pod is created.',
  audit: 'Such pods are recorded in the audit log; the pod is created.',
}

/** What "Not set" means for each mode. */
export const NOT_SET_HINTS: Record<PsaMode, string> = {
  enforce: "Not set: the cluster's default level (privileged unless the administrator set another).",
  warn: 'Not set: follows Enforce when Enforce is stricter.',
  audit: "Not set: the cluster's default level.",
}

export const LEVEL_HINTS: Record<PsaLevel, string> = {
  privileged: 'No limits.',
  baseline: 'Blocks known privilege escalations: privileged containers, host namespaces, hostPath.',
  restricted: 'Baseline plus hardening: non-root, no privilege escalation, dropped capabilities, a seccomp profile.',
}

export const PRESET_TEXT = 'Enforce baseline, warn and audit restricted'

function labels(object: Record<string, unknown>): Record<string, unknown> {
  const map = getAt(object, LABELS_PATH)
  return typeof map === 'object' && map !== null && !Array.isArray(map) ? map as Record<string, unknown> : {}
}

/** A mode's level label as the object holds it ('' when it has none; any text typed in Labels). */
export function levelOf(doc: FormDoc, mode: PsaMode): string {
  const value = labels(doc.object)[levelLabel(mode)]
  return typeof value === 'string' ? value : ''
}

/** Sets or removes a mode's level label, through the Labels rows. */
export function setLevel(doc: FormDoc, mode: PsaMode, level: PsaLevel | ''): void {
  setMapKey(doc, LABELS_PATH, levelLabel(mode), level || undefined)
  delete doc.errors[levelErrorKey(mode)]
}

/** The preset: enforce baseline, warn and audit restricted. */
export function applyPodSecurityPreset(doc: FormDoc): void {
  setLevel(doc, 'enforce', 'baseline')
  setLevel(doc, 'warn', 'restricted')
  setLevel(doc, 'audit', 'restricted')
}

const VERSION = /^v1\.([0-9]|[1-9][0-9]*)$/

/** The admission plugin's check of a level (ParseLevel). */
export function levelError(value: string): string | null {
  return (PSA_LEVELS as readonly string[]).includes(value) ? null : 'Must be privileged, baseline or restricted'
}

/** The admission plugin's check of a version (ParseVersion). */
export function versionError(value: string): string | null {
  return value === 'latest' || VERSION.test(value) ? null : 'must be "latest" or "v1.x" (v1.30)'
}

/** The checks of the six labels, by error key: a level at its choice, a version on Labels with its name. */
export function podSecurityChecks(doc: FormDoc): Record<string, string> {
  const map = labels(doc.object)
  const errors: Record<string, string> = {}
  for (const mode of PSA_MODES) {
    const level = map[levelLabel(mode)]
    if (level !== undefined) {
      const error = levelError(String(level))
      if (error) errors[levelErrorKey(mode)] = error
    }
    const version = map[versionLabel(mode)]
    if (version !== undefined && !errors['metadata.labels']) {
      const error = versionError(String(version))
      if (error) errors['metadata.labels'] = `${versionLabel(mode)}: ${error}`
    }
  }
  return errors
}

/** The level choices' targets: a server cause on a level label lands on its choice. */
export function podSecurityTargets<Tab extends string>(tab: Tab): DocTarget<Tab>[] {
  return PSA_MODES.map(mode => ({ path: levelErrorKey(mode), tab }))
}
