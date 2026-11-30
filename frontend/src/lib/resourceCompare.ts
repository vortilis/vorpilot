/**
 * resourceCompare.ts — what the compare page needs besides the editor: the two
 * sides in the URL, and a manifest made comparable.
 *
 * - A side is cluster, resource type (the app's `group.resource` key),
 *   namespace ('' for cluster-scoped) and name; the page lives outside
 *   `/c/:cluster` because the sides may sit in different clusters.
 * - normalizeForCompare drops what differs between any two objects without
 *   meaning anything (the server fields the manifest export drops too, a
 *   Deployment's revision counter, owner uids) and, optionally, status; it
 *   sorts object keys, since clusters of different
 *   versions order fields differently, and keeps list order, which carries
 *   meaning (containers, args).
 */
import { stringifyManifest } from '@/lib/manifestYaml'
import type { LocationQueryRaw, LocationQuery } from 'vue-router'

/** actionDialogsStore id of "Compare with…" (context { source }, result CompareSide). */
export const COMPARE_WITH_DIALOG = 'action.compareWith'

/** One side of a comparison. */
export interface CompareSide {
  clusterId: string
  resourceType: string
  /** '' for a cluster-scoped resource. */
  namespace: string
  name: string
}

export interface CompareOptions {
  /** Drop uid, resourceVersion, managedFields and the like. */
  hideServerFields: boolean
  /** Drop status. */
  hideStatus: boolean
}

/** metadata fields the server sets (as the manifest export drops them). */
const SERVER_METADATA_FIELDS = [
  'uid', 'resourceVersion', 'creationTimestamp', 'deletionTimestamp', 'deletionGracePeriodSeconds',
  'managedFields', 'selfLink', 'generation',
]
const KUBECTL_ANNOTATION_PREFIX = 'kubectl.kubernetes.io/'
/**
 * Annotations a controller keeps counting (they differ between any two
 * clusters without the spec differing).
 */
const COUNTER_ANNOTATIONS = ['deployment.kubernetes.io/revision']

const QUERY_KEYS = {
  left: { clusterId: 'lc', resourceType: 'lt', namespace: 'lns', name: 'ln' },
  right: { clusterId: 'rc', resourceType: 'rt', namespace: 'rns', name: 'rn' },
} as const

/** The query of the compare page for two sides. */
export function compareQuery(left: CompareSide, right: CompareSide): LocationQueryRaw {
  const query: LocationQueryRaw = {}
  for (const [side, value] of [['left', left], ['right', right]] as const) {
    const keys = QUERY_KEYS[side]
    query[keys.clusterId] = value.clusterId
    query[keys.resourceType] = value.resourceType
    query[keys.name] = value.name
    if (value.namespace) query[keys.namespace] = value.namespace
  }
  return query
}

/** The two sides from the page's query; null when a side is incomplete. */
export function parseCompareQuery(query: LocationQuery): { left: CompareSide; right: CompareSide } | null {
  const one = (key: string): string => {
    const value = query[key]
    return typeof value === 'string' ? value : ''
  }
  const side = (keys: (typeof QUERY_KEYS)['left' | 'right']): CompareSide | null => {
    const value = {
      clusterId: one(keys.clusterId), resourceType: one(keys.resourceType),
      namespace: one(keys.namespace), name: one(keys.name),
    }
    return value.clusterId && value.resourceType && value.name ? value : null
  }
  const left = side(QUERY_KEYS.left)
  const right = side(QUERY_KEYS.right)
  return left && right ? { left, right } : null
}

function sortKeys(value: unknown): unknown {
  if (Array.isArray(value)) return value.map(sortKeys)
  if (value && typeof value === 'object') {
    const out: Record<string, unknown> = {}
    for (const key of Object.keys(value as Record<string, unknown>).sort()) {
      out[key] = sortKeys((value as Record<string, unknown>)[key])
    }
    return out
  }
  return value
}

/** A comparable copy of a manifest object; the input is left untouched. */
export function normalizeForCompare(object: Record<string, unknown>, options: CompareOptions): Record<string, unknown> {
  const copy = structuredClone(object)
  if (options.hideStatus) delete copy.status
  const metadata = copy.metadata as Record<string, unknown> | undefined
  if (options.hideServerFields && metadata && typeof metadata === 'object') {
    for (const field of SERVER_METADATA_FIELDS) delete metadata[field]
    const annotations = metadata.annotations as Record<string, unknown> | undefined
    if (annotations && typeof annotations === 'object') {
      for (const key of Object.keys(annotations)) {
        if (key.startsWith(KUBECTL_ANNOTATION_PREFIX) || COUNTER_ANNOTATIONS.includes(key)) delete annotations[key]
      }
      if (Object.keys(annotations).length === 0) delete metadata.annotations
    }
    // An owner's uid is per cluster; its kind and name say which owner.
    if (Array.isArray(metadata.ownerReferences)) {
      for (const owner of metadata.ownerReferences as Record<string, unknown>[]) {
        if (owner && typeof owner === 'object') delete owner.uid
      }
    }
  }
  return sortKeys(copy) as Record<string, unknown>
}

/**
 * The normalized manifest as YAML for the diff editor — YAML 1.1 like every
 * manifest the app shows (lib/manifestYaml.ts), so `"yes"` stays a quoted
 * string and text copied from the diff means what it meant in the cluster.
 */
export function compareYaml(object: Record<string, unknown>, options: CompareOptions): string {
  return stringifyManifest(normalizeForCompare(object, options), { lineWidth: 0 })
}

/** "cluster · namespace/name" (or "cluster · name") for a side's header. */
export function compareSideLabel(side: CompareSide, clusterLabel: string): string {
  return `${clusterLabel} · ${side.namespace ? `${side.namespace}/` : ''}${side.name}`
}
