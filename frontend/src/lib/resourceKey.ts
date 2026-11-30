/**
 * Resource Key Utilities
 *
 * Canonical cache keys for clusterCache in format:
 * "{group}/{version}/{resource}/{scope}"
 *
 * Scope variants:
 * - "ns:{namespace}" - specific namespace
 * - "ns:*" - all namespaces (for namespaced resources)
 * - "cluster" - cluster-scoped resources
 *
 * Examples:
 * - core/v1/pods/ns:default
 * - core/v1/pods/ns:*
 * - apps/v1/deployments/ns:kube-system
 * - core/v1/nodes/cluster
 * - rbac.authorization.k8s.io/v1/clusterroles/cluster
 */

import type { ResourceIdentifier } from '@/stores/discoveryStore'

// =============================================================================
// Types
// =============================================================================

/**
 * Scope for slot key - determines namespace filtering
 */
export type SlotScope =
  | { type: 'namespace'; namespace: string }  // Specific namespace
  | { type: 'allNamespaces' }                 // All namespaces (ns:*)
  | { type: 'cluster' }                       // Cluster-scoped resource

/**
 * Full slot key identifier - extends ResourceIdentifier with scope
 */
export interface SlotKeyParts extends ResourceIdentifier {
  scope: SlotScope
}

// =============================================================================
// Constants
// =============================================================================

/** Group name for core API (empty string in K8s, "core" in our keys) */
export const CORE_GROUP = 'core'

/** Scope suffix for cluster-scoped resources */
export const CLUSTER_SCOPE = 'cluster'

/** Prefix for namespace scope */
export const NS_PREFIX = 'ns:'

/** Wildcard for all namespaces */
export const ALL_NAMESPACES = '*'

// =============================================================================
// Builder Functions
// =============================================================================

/**
 * Build canonical slot key from parts
 *
 * @param parts - Resource identifier with scope
 * @returns Canonical key string
 *
 * @example
 * buildSlotKey({ group: '', version: 'v1', resource: 'pods', scope: { type: 'namespace', namespace: 'default' } })
 * // => 'core/v1/pods/ns:default'
 *
 * buildSlotKey({ group: 'apps', version: 'v1', resource: 'deployments', scope: { type: 'allNamespaces' } })
 * // => 'apps/v1/deployments/ns:*'
 *
 * buildSlotKey({ group: '', version: 'v1', resource: 'nodes', scope: { type: 'cluster' } })
 * // => 'core/v1/nodes/cluster'
 */
export function buildSlotKey(parts: SlotKeyParts): string {
  const group = parts.group || CORE_GROUP
  const scopeSuffix = formatScope(parts.scope)

  return `${group}/${parts.version}/${parts.resource}/${scopeSuffix}`
}

/**
 * Build slot key from ResourceIdentifier and namespace context
 *
 * Convenience function that determines scope from:
 * - namespace param (string = specific ns, null = all or cluster)
 * - isNamespaced flag (from Discovery API)
 *
 * @param gvr - Group/Version/Resource from Discovery
 * @param namespace - Namespace filter (null for all/cluster)
 * @param isNamespaced - Whether resource is namespaced
 */
export function buildSlotKeyFromGVR(
  gvr: ResourceIdentifier,
  namespace: string | null,
  isNamespaced: boolean
): string {
  const scope: SlotScope = isNamespaced
    ? namespace
      ? { type: 'namespace', namespace }
      : { type: 'allNamespaces' }
    : { type: 'cluster' }

  return buildSlotKey({ ...gvr, scope })
}

/**
 * Format scope to string suffix
 */
function formatScope(scope: SlotScope): string {
  switch (scope.type) {
    case 'namespace':
      return `${NS_PREFIX}${scope.namespace}`
    case 'allNamespaces':
      return `${NS_PREFIX}${ALL_NAMESPACES}`
    case 'cluster':
      return CLUSTER_SCOPE
  }
}

// =============================================================================
// Parser Functions
// =============================================================================

/**
 * Parse canonical slot key to parts
 *
 * @param key - Canonical key string
 * @returns Parsed parts or null if invalid
 *
 * @example
 * parseSlotKey('core/v1/pods/ns:default')
 * // => { group: '', version: 'v1', resource: 'pods', scope: { type: 'namespace', namespace: 'default' } }
 */
export function parseSlotKey(key: string): SlotKeyParts | null {
  const parts = key.split('/')

  // Must have exactly 4 parts: group/version/resource/scope
  if (parts.length !== 4) {
    return null
  }

  const [groupPart, version, resource, scopePart] = parts

  // Validate parts are non-empty (except group can be 'core')
  if (!version || !resource || !scopePart) {
    return null
  }

  // Parse group (convert 'core' back to empty string)
  const group = groupPart === CORE_GROUP ? '' : groupPart

  // Parse scope
  const scope = parseScope(scopePart)
  if (!scope) {
    return null
  }

  return { group, version, resource, scope }
}

/**
 * Parse scope suffix to SlotScope
 */
function parseScope(scopePart: string): SlotScope | null {
  if (scopePart === CLUSTER_SCOPE) {
    return { type: 'cluster' }
  }

  if (scopePart.startsWith(NS_PREFIX)) {
    const namespace = scopePart.slice(NS_PREFIX.length)
    if (!namespace) {
      return null
    }
    if (namespace === ALL_NAMESPACES) {
      return { type: 'allNamespaces' }
    }
    return { type: 'namespace', namespace }
  }

  return null
}

// =============================================================================
// Utility Functions
// =============================================================================

/**
 * Check if key represents a cluster-scoped resource
 */
export function isClusterScoped(key: string): boolean {
  return key.endsWith(`/${CLUSTER_SCOPE}`)
}

/**
 * Check if key represents all namespaces
 */
export function isAllNamespaces(key: string): boolean {
  return key.endsWith(`/${NS_PREFIX}${ALL_NAMESPACES}`)
}

/**
 * Extract namespace from key (null if cluster-scoped or all-namespaces)
 */
export function extractNamespace(key: string): string | null {
  const parts = parseSlotKey(key)
  if (!parts) return null

  if (parts.scope.type === 'namespace') {
    return parts.scope.namespace
  }
  return null
}

/** Prefix used by embedded resource slot keys */
const EMBEDDED_PREFIX = '_embedded/'

/**
 * Extract resource type from key.
 * Handles both canonical keys (4 segments: "group/version/resource/scope")
 * and embedded keys (5 segments: "_embedded/group/version/resource/{ownerSuffix}").
 *
 * For embedded keys, uses direct string splitting (not parseSlotKey retry)
 * because ownerSuffix (e.g., "default.my-cron") is not a valid scope.
 * Follows same approach as isPodSlotKey() in resourceEventHandlers.ts.
 */
export function extractResourceType(key: string): string | null {
  const parts = parseSlotKey(key)
  if (parts) return parts.resource

  // Fallback: embedded keys have "_embedded/" prefix
  // Format: _embedded/{group}/{version}/{resource}/{ownerSuffix}
  // Extract resource directly from segments[3] (same pattern as isPodSlotKey)
  if (key.startsWith(EMBEDDED_PREFIX)) {
    const segments = key.split('/')
    // Must have exactly 5 segments: _embedded, group, version, resource, ownerSuffix
    if (segments.length === 5 && segments[3]) {
      return segments[3]
    }
  }

  return null
}

/**
 * Create key for same resource but different namespace
 */
export function withNamespace(key: string, namespace: string | null): string | null {
  const parts = parseSlotKey(key)
  if (!parts) return null

  // Can't change namespace for cluster-scoped
  if (parts.scope.type === 'cluster') {
    return key
  }

  const newScope: SlotScope = namespace
    ? { type: 'namespace', namespace }
    : { type: 'allNamespaces' }

  return buildSlotKey({ ...parts, scope: newScope })
}
