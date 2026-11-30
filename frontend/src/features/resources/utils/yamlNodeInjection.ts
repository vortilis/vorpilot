/**
 * yamlNodeInjection.ts — Node-targeting injection for multi-doc YAML manifests.
 *
 * Injects node selector, universal toleration, and optionally a default namespace
 * into Pod-spec-bearing resources when deploying debugPod from the Nodes table.
 *
 * Supported kinds:
 * - Pod (podSpec at spec)
 * - Deployment, StatefulSet (podSpec at spec.template.spec)
 *
 * Intentionally excluded: Job, ReplicaSet, DaemonSet, CronJob — debugPod templates
 * should only contain Pod, Deployment, or StatefulSet.
 *
 * Rules:
 * - nodeSelector: create if absent, merge if present (overwrite hostname key with warning)
 * - nodeAffinity: warning only, never touched
 * - tolerations: append { operator: "Exists" } only if no universal toleration present
 * - namespace: inject "default" only when injectDefaultNamespace === true
 *   AND metadata.namespace is absent AND document has a podSpec
 *   (Pod/Deployment/StatefulSet are always namespaced; cluster-scoped resources
 *   like ClusterRoleBinding are intentionally skipped)
 * - nameSuffix: 5-char hex hash of nodeName appended to metadata.name of podSpec-bearing
 *   resources (deterministic: same node → same suffix → idempotent apply)
 * - Documents without a podSpec path (Service, ConfigMap, etc.) are left untouched
 * - Parse errors → original document preserved
 *
 * Known limitations (consistent with yamlNamespace.ts):
 * - stringify() loses YAML comments, anchors/aliases, and custom formatting
 * - Documents parsing to null (e.g., comment-only) are silently dropped
 */
import { parseDocument } from 'yaml'
import { fnv1aHex } from '@/lib/fnv1a'
import { parseManifestDocument, stringifyManifest } from '@/lib/manifestYaml'
import { splitMultiDocYaml } from './yamlValidation'

// ============================================================
// Types
// ============================================================

export interface NodeInjectionResult {
  yaml: string
  /** Which fields were actually injected (at least one doc modified) */
  injected: {
    nodeSelector: boolean
    tolerations: boolean
    namespace: boolean
    nameSuffix: boolean
  }
  /** The 5-char suffix appended to resource names (for dialog display) */
  nameSuffix: string
  /** Human-readable warnings for the confirmation dialog */
  warnings: string[]
}

// ============================================================
// Constants
// ============================================================

/** Kubernetes kinds whose podSpec lives at spec.template.spec */
const TEMPLATE_SPEC_KINDS = new Set(['Deployment', 'StatefulSet'])

/** All kinds that carry a podSpec (used for pre-check) */
const INJECTABLE_KINDS = new Set(['Pod', 'Deployment', 'StatefulSet'])

const UNIVERSAL_TOLERATION = { operator: 'Exists' }

// ============================================================
// Helpers
// ============================================================

/** Return the podSpec object (mutably), or null if kind is not supported */
function resolvePodSpec(
  parsed: Record<string, unknown>
): Record<string, unknown> | null {
  const kind = parsed.kind as string | undefined
  if (!kind) return null

  if (kind === 'Pod') {
    return (parsed.spec as Record<string, unknown> | undefined) ?? null
  }

  if (TEMPLATE_SPEC_KINDS.has(kind)) {
    const tmpl = (parsed as Record<string, unknown> & {
      spec?: { template?: { spec?: Record<string, unknown> } }
    }).spec?.template?.spec
    return tmpl ?? null
  }

  return null
}

/** Deterministic 5-char hex hash from node name (same node → same suffix) */
export function nodeNameHash(nodeName: string): string {
  return fnv1aHex(nodeName).slice(0, 5)
}

/** Check whether a toleration array already contains a universal (key-less Exists) entry */
function hasUniversalToleration(
  tolerations: Array<Record<string, unknown>>
): boolean {
  return tolerations.some(
    (t) => t['operator'] === 'Exists' && !t['key']
  )
}

// ============================================================
// Pre-check
// ============================================================

/**
 * Check whether a YAML manifest contains at least one Pod, Deployment, or StatefulSet.
 * Used to decide whether to show the node injection dialog at all.
 *
 * @param yaml - Raw YAML string (single or multi-doc)
 * @returns true if at least one document has a supported kind
 */
export function hasNodeInjectableResources(yaml: string): boolean {
  const rawDocs = splitMultiDocYaml(yaml)

  for (const rawDoc of rawDocs) {
    if (!rawDoc.content.trim()) continue

    try {
      const doc = parseDocument(rawDoc.content)
      if (doc.errors.length > 0) continue

      const parsed = doc.toJS() as Record<string, unknown> | null
      if (!parsed || typeof parsed !== 'object') continue

      const kind = parsed.kind as string | undefined
      if (kind && INJECTABLE_KINDS.has(kind)) return true
    } catch {
      continue
    }
  }

  return false
}

// ============================================================
// Main export
// ============================================================

/**
 * Inject node-targeting fields into a (potentially multi-doc) YAML manifest.
 *
 * @param yaml                  - Raw YAML string (single or multi-doc)
 * @param nodeName              - Node hostname to target
 * @param injectDefaultNamespace - Inject metadata.namespace="default" when absent
 * @returns NodeInjectionResult with modified yaml, injection flags, and warnings
 */
export function injectNodeTargeting(
  yaml: string,
  nodeName: string,
  injectDefaultNamespace: boolean
): NodeInjectionResult {
  const rawDocs = splitMultiDocYaml(yaml)
  const modifiedDocs: string[] = []
  const warnings: string[] = []
  const injected = { nodeSelector: false, tolerations: false, namespace: false, nameSuffix: false }
  const suffix = nodeNameHash(nodeName)

  for (const rawDoc of rawDocs) {
    if (!rawDoc.content.trim()) continue

    try {
      const doc = parseManifestDocument(rawDoc.content)

      if (doc.errors.length > 0) {
        modifiedDocs.push(rawDoc.content)
        continue
      }

      const parsed = doc.toJS() as Record<string, unknown> | null
      if (!parsed || typeof parsed !== 'object') continue

      // ── podSpec-only injections ────────────────────────────────────────────
      const podSpec = resolvePodSpec(parsed)
      if (podSpec) {
        // namespace injection — only for podSpec-bearing kinds (Pod, Deployment, StatefulSet)
        // which are always namespaced. Cluster-scoped resources (ClusterRoleBinding, etc.)
        // are intentionally skipped.
        if (injectDefaultNamespace) {
          const meta = parsed.metadata as Record<string, unknown> | undefined
          if (!meta?.namespace) {
            parsed.metadata = { ...meta, namespace: 'default' }
            injected.namespace = true
          }
        }

        // name suffix — append node hash to metadata.name for uniqueness across nodes
        const metadata = parsed.metadata as Record<string, unknown> | undefined
        if (metadata?.name && typeof metadata.name === 'string' && !metadata.name.endsWith(`-${suffix}`)) {
          metadata.name = `${metadata.name}-${suffix}`
          injected.nameSuffix = true
        }

        // nodeAffinity warning
        const affinity = podSpec['affinity'] as Record<string, unknown> | undefined
        if (affinity?.nodeAffinity) {
          warnings.push(`nodeAffinity already present in ${parsed.kind} "${(parsed.metadata as Record<string, unknown>)?.name ?? '?'}" — not modified`)
        }

        // nodeSelector: merge with existing, overwrite hostname key if different
        const existingSelector = podSpec['nodeSelector'] as Record<string, unknown> | undefined
        if (existingSelector) {
          const currentHostname = existingSelector['kubernetes.io/hostname']
          if (currentHostname && currentHostname !== nodeName) {
            warnings.push(
              `nodeSelector kubernetes.io/hostname overwritten: "${currentHostname}" → "${nodeName}"`
            )
          }
          podSpec['nodeSelector'] = {
            ...existingSelector,
            'kubernetes.io/hostname': nodeName,
          }
        } else {
          podSpec['nodeSelector'] = { 'kubernetes.io/hostname': nodeName }
        }
        injected.nodeSelector = true

        // tolerations: append universal if not already present
        const raw = podSpec['tolerations']
        const existing = Array.isArray(raw) ? (raw as Array<Record<string, unknown>>) : []
        if (!hasUniversalToleration(existing)) {
          podSpec['tolerations'] = [...existing, { ...UNIVERSAL_TOLERATION }]
          injected.tolerations = true
        }
      }

      modifiedDocs.push(stringifyManifest(parsed))
    } catch {
      modifiedDocs.push(rawDoc.content)
    }
  }

  const normalized = modifiedDocs.map((d) => (d.endsWith('\n') ? d : d + '\n'))
  return {
    yaml: normalized.join('---\n'),
    injected,
    nameSuffix: suffix,
    warnings,
  }
}
