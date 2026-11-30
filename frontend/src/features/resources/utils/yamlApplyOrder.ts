/**
 * yamlApplyOrder.ts — Deterministic apply-order for multi-doc manifests.
 *
 * Reorders documents so cluster prerequisites (Namespace, CRD, RBAC, ...) apply
 * before the resources that depend on them, mirroring `kubectl apply` / Helm
 * InstallOrder. Scout applies documents best-effort in manifest order without
 * sorting (apply.go: `for i, resource := range resources`); a manifest that both
 * creates a Namespace and places resources into it therefore fails the first
 * apply if the namespaced resources appear before the Namespace document.
 *
 * Reorders RAW text blocks (never re-stringifies) so intra-document comments and
 * formatting survive. Returns the input verbatim when there are ≤1 documents or
 * the order is already correct — so already-ordered manifests (and single-doc
 * manifests) keep their exact formatting.
 */
import { parseDocument } from 'yaml'
import { splitMultiDocYaml } from './yamlValidation'

// ============================================================
// Apply-order table (Helm InstallOrder)
// ============================================================

/**
 * Kind → apply rank. Prerequisites first (Namespace, quotas, RBAC, CRDs),
 * workloads last. Mirrors Helm's InstallOrder / kubectl apply ordering so our
 * multi-doc behaviour matches what users expect from `kubectl apply -f`.
 */
const APPLY_ORDER: readonly string[] = [
  'Namespace',
  'NetworkPolicy',
  'ResourceQuota',
  'LimitRange',
  'PodSecurityPolicy',
  'PodDisruptionBudget',
  'ServiceAccount',
  'Secret',
  'SecretList',
  'ConfigMap',
  'StorageClass',
  'PersistentVolume',
  'PersistentVolumeClaim',
  'CustomResourceDefinition',
  'ClusterRole',
  'ClusterRoleList',
  'ClusterRoleBinding',
  'ClusterRoleBindingList',
  'Role',
  'RoleList',
  'RoleBinding',
  'RoleBindingList',
  'Service',
  'DaemonSet',
  'Pod',
  'ReplicationController',
  'ReplicaSet',
  'Deployment',
  'HorizontalPodAutoscaler',
  'StatefulSet',
  'Job',
  'CronJob',
  'Ingress',
  'APIService',
]

const PRIORITY: Record<string, number> = Object.fromEntries(
  APPLY_ORDER.map((kind, i) => [kind, i])
)

/** Unknown kinds (CRs, uncommon builtins) sort after all known kinds, keeping their relative order. */
const UNKNOWN_PRIORITY = APPLY_ORDER.length

// ============================================================
// Main export
// ============================================================

/**
 * Reorder a (potentially multi-doc) YAML manifest by apply priority.
 *
 * Guarantees:
 * - Stable within a priority group and among unknown kinds (original order kept).
 * - Byte-for-byte identity when ≤1 documents or the order is already correct.
 * - Parse errors → the block is treated as an unknown kind (sorts to the tail)
 *   but its raw text is preserved; the server still reports the real error.
 *
 * @param manifest - Raw YAML string (single or multi-doc)
 * @returns Reordered YAML, or the input unchanged when no reordering is needed
 */
export function sortDocsByApplyPriority(manifest: string): string {
  const blocks = splitMultiDocYaml(manifest).filter((d) => d.content.trim() !== '')

  // Nothing to reorder — preserve the input exactly (formatting, comments, separators).
  if (blocks.length <= 1) return manifest

  const decorated = blocks.map((block, origIndex) => {
    let kind: string | undefined
    try {
      const doc = parseDocument(block.content)
      if (doc.errors.length === 0) {
        const parsed = doc.toJS() as Record<string, unknown> | null
        if (parsed && typeof parsed === 'object' && typeof parsed.kind === 'string') {
          kind = parsed.kind
        }
      }
    } catch {
      kind = undefined
    }
    const priority = kind !== undefined && kind in PRIORITY ? PRIORITY[kind] : UNKNOWN_PRIORITY
    return { content: block.content, priority, origIndex }
  })

  // Primary: priority. Tie-break: original index — keeps intra-group order stable
  // and preserves the relative order of unknown kinds.
  decorated.sort((a, b) => a.priority - b.priority || a.origIndex - b.origIndex)

  // If the sort was a no-op, return the input verbatim so formatting is untouched.
  const reordered = decorated.some((d, i) => d.origIndex !== i)
  if (!reordered) return manifest

  const normalized = decorated.map((d) => (d.content.endsWith('\n') ? d.content : d.content + '\n'))
  return normalized.join('---\n')
}
