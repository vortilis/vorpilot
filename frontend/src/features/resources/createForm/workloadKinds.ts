/**
 * workloadKinds.ts — what the create page does with a workload kind
 * (createTargets.ts lists them): what a new object starts with, the values
 * that follow the object's name, the name rules, and which fields a cluster's
 * version can take. Pure; the ownership of fields per section is in
 * workloadOwnership.ts.
 *
 * Following the name: the container the object starts with takes the
 * object's name, and the selector of a Deployment, StatefulSet or DaemonSet
 * takes app: <name>, until the user edits them (a draft exists). The pod
 * template's labels are the selector plus the labels the user adds; on a key
 * both have, the selector wins — the template must match it or the server
 * refuses the object. Job and CronJob have no selector: the server makes one.
 */
import { toRaw } from 'vue'
import { getAt, setAt, deleteAt, type Path } from './objectPath'
import { hasDraft, moveElement, removeField, rowsToMap, type FormDoc, type Row } from './formDoc'
import { minorOf } from '@/features/clusters/lib/nodeFacts'
import { labelNameError, objectName, subdomainNameError } from './objectNames'
import type { WorkloadKind } from './createTargets'

export { WORKLOAD_KINDS, workloadFor, type WorkloadKind, type WorkloadKindName } from './createTargets'
/** Where the regular and the init containers are. */
export function containersPath(kind: WorkloadKind, init = false): Path {
  return [...kind.podSpec, init ? 'initContainers' : 'containers']
}

export function volumesPath(kind: WorkloadKind): Path {
  return [...kind.podSpec, 'volumes']
}

export function selectorPath(): Path {
  return ['spec', 'selector', 'matchLabels']
}

export function templateLabelsPath(kind: WorkloadKind): Path | null {
  return kind.podTemplate ? [...kind.podTemplate, 'metadata', 'labels'] : null
}

/** A new object of the kind: one container, the kind's restart policy, a replica. */
export function initialWorkload(kind: WorkloadKind, namespace: string): Record<string, unknown> {
  const apiVersion = kind.group ? `${kind.group}/${kind.version}` : kind.version
  const object: Record<string, unknown> = { apiVersion, kind: kind.name, metadata: namespace ? { namespace } : {} }
  setAt(object, containersPath(kind), [{}])
  // Deployment, StatefulSet and DaemonSet take only Always: the server's default.
  if (kind.restartPolicies.length > 1) setAt(object, [...kind.podSpec, 'restartPolicy'], kind.restartPolicy)
  if (kind.name === 'Deployment' || kind.name === 'StatefulSet') setAt(object, ['spec', 'replicas'], 1)
  return object
}

export { objectName }

/**
 * Keeps the values that follow the name in step (see the header): the first
 * container's name, the selector, the template's labels from the selector and
 * the user's pod label rows. Run after every edit that can change them.
 */
export function syncDerived(doc: FormDoc, kind: WorkloadKind, podLabelRows: readonly Row[], nameFollower: object | null): void {
  const name = objectName(doc)
  const firstName: Path = [...containersPath(kind), 0, 'name']
  const first = getAt(doc.object, [...containersPath(kind), 0])
  // Only the container the object started with follows the name: another one
  // that becomes first (the original removed or moved) keeps its own.
  const follows = typeof first === 'object' && first !== null && nameFollower !== null && toRaw(first) === toRaw(nameFollower)
  if (follows && !hasDraft(doc, firstName)) {
    if (name) setAt(doc.object, firstName, name)
    else deleteAt(doc.object, firstName)
  }

  let selector: Record<string, unknown> = {}
  if (kind.hasSelector) {
    if (!hasDraft(doc, selectorPath())) {
      if (name) writeSelector(doc, { app: name })
      else deleteAt(doc.object, selectorPath())
    }
    const current = getAt(doc.object, selectorPath())
    selector = typeof current === 'object' && current !== null ? (current as Record<string, unknown>) : {}
  }

  const labelsPath = templateLabelsPath(kind)
  if (!labelsPath) return
  const labels = { ...rowsToMap([...podLabelRows]).map, ...selector }
  if (Object.keys(labels).length > 0) setAt(doc.object, labelsPath, labels)
  else deleteAt(doc.object, labelsPath)
}

function writeSelector(doc: FormDoc, map: Record<string, string>): void {
  const current = getAt(doc.object, selectorPath())
  if (JSON.stringify(current) !== JSON.stringify(map)) {
    setAt(doc.object, selectorPath(), map)
  }
}

/** The selector's pairs, for the read-only rows above the user's pod labels. */
export function selectorPairs(doc: FormDoc, kind: WorkloadKind): { key: string; value: string }[] {
  if (!kind.hasSelector) return []
  const selector = getAt(doc.object, selectorPath())
  if (typeof selector !== 'object' || selector === null) return []
  return Object.entries(selector).map(([key, value]) => ({ key, value: String(value) }))
}

/** A container name for a new container: container-2, container-3… free in the pod. */
export function nextContainerName(doc: FormDoc, kind: WorkloadKind): string {
  const taken = new Set<string>()
  for (const init of [false, true]) {
    const list = getAt(doc.object, containersPath(kind, init))
    if (Array.isArray(list)) for (const c of list) if (typeof c?.name === 'string') taken.add(c.name)
  }
  for (let n = 2; ; n++) if (!taken.has(`container-${n}`)) return `container-${n}`
}

/** Fields only a container that keeps running may have: an init container that is not a sidecar may not. */
export const RUNNING_ONLY_FIELDS = ['livenessProbe', 'readinessProbe', 'startupProbe', 'lifecycle'] as const
/** Fields only an init container may have (restartPolicy: Always makes it a sidecar). */
export const INIT_ONLY_FIELDS = ['restartPolicy', 'restartPolicyRules'] as const

/**
 * Moves a container between the init and the regular containers, dropping
 * what its new role may not have — the server refuses a regular container
 * with a restartPolicy, an init container (not a sidecar) with probes or
 * hooks — and the form hides those fields in the new role, so they could not
 * be fixed there. Returns the index in the new list.
 */
export function moveContainer(doc: FormDoc, kind: WorkloadKind, fromInit: boolean, index: number): number {
  const at = [...containersPath(kind, fromInit), index]
  for (const field of fromInit ? INIT_ONLY_FIELDS : RUNNING_ONLY_FIELDS) removeField(doc, [...at, field])
  return moveElement(doc, containersPath(kind, fromInit), index, containersPath(kind, !fromInit))
}

/** A new container, named. */
export function newContainer(doc: FormDoc, kind: WorkloadKind): Record<string, unknown> {
  return { name: nextContainerName(doc, kind) }
}

// ─── names ───────────────────────────────────────────────────────────────────

/**
 * What is wrong with the object's name, or null. While the name also names
 * the first container or is the selector's value, it must be a DNS label
 * (63, no dots). A CronJob's name is at most 52: its Jobs add a suffix.
 */
export function nameError(doc: FormDoc, kind: WorkloadKind): string | null {
  const name = objectName(doc).trim()
  if (!name) return 'Required'
  const firstName: Path = [...containersPath(kind), 0, 'name']
  const first = getAt(doc.object, [...containersPath(kind), 0]) as Record<string, unknown> | undefined
  const namesContainer = first !== undefined && !hasDraft(doc, firstName) && first.name === name
  const followed = namesContainer || (kind.hasSelector && !hasDraft(doc, selectorPath()))
  if (kind.name === 'CronJob' && name.length > 52) return 'At most 52 characters: the Jobs it starts add a suffix'
  return followed ? labelNameError(name) : subdomainNameError(name)
}

/** A hint under the name field, when the kind has a limit the server does not check at create. */
export function nameHint(kind: WorkloadKind): string | undefined {
  if (kind.name === 'StatefulSet') return 'Keep it at most 52 characters: longer names leave the pods unable to start.'
  return undefined
}

// ─── cluster versions ────────────────────────────────────────────────────────

/**
 * Whether the cluster's version is at least 1.minor. An unknown version counts
 * as older: a field the API server drops silently is worse than a missing one.
 */
export function atLeast(version: string | undefined, minor: number): boolean {
  const m = minorOf(version)
  return m !== undefined && m >= minor
}

/** Sidecar containers (an init container with restartPolicy: Always) are on by default from 1.29. */
export const SIDECAR_MINOR = 29
/** CronJob timeZone is GA from 1.27. */
export const TIME_ZONE_MINOR = 27
/** A lifecycle hook's sleep action is on by default from 1.30 (alpha, off, in 1.29). */
export const SLEEP_MINOR = 30
