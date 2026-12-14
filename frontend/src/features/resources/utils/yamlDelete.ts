/**
 * yamlDelete.ts - Utilities for extracting delete targets from YAML manifests.
 *
 * Provides:
 * - extractResourceRefs() - parse YAML and build ResourceRef[] for bulk delete,
 *   plus the subjects of every RoleBinding / ClusterRoleBinding (a
 *   binding that fails to delete keeps the ServiceAccounts it names, and their
 *   namespaces, from being deleted)
 * - checkResourcesExist() - dry-run via GetResource to verify resources exist
 *
 * Used by YamlEditor deleteManifest() operation.
 */
import { parseDocument } from 'yaml'
import type { ResourceRef } from '@/composables/keyboard/types'
import { validateYamlSyntax, kindToResourceType } from './yamlValidation'
import { injectNamespaceToManifest } from './yamlNamespace'
import { expandManifestLists } from './yamlListExpand'

// ============================================================
// Types
// ============================================================

/** Result of existence check for a single resource */
export interface ResourceExistenceResult {
  ref: ResourceRef
  exists: boolean
  error?: string
}

/** A subject of a RoleBinding / ClusterRoleBinding. */
export interface BindingSubject {
  kind: string
  name: string
  /** As written; for a RoleBinding's ServiceAccount without one, the binding's namespace. */
  namespace?: string
}

/** Result of extracting resources from YAML */
export interface ExtractResult {
  resources: ResourceRef[]
  invalidDocuments: Array<{ index: number; reason: string }>
  /** One entry per binding document among `resources`. */
  bindingSubjects: Array<{ ref: ResourceRef; subjects: BindingSubject[] }>
}

/** Resource types of RBAC bindings: deleted first, so access goes before anything else. */
export const BINDING_RESOURCE_TYPES: ReadonlySet<string> = new Set(['rolebindings', 'clusterrolebindings'])

/** Subjects of one binding document (best effort: a malformed list yields []). */
function readBindingSubjects(content: string, bindingNamespace: string | undefined): BindingSubject[] {
  try {
    const parsed = parseDocument(content).toJS() as { subjects?: unknown } | null
    if (!parsed || !Array.isArray(parsed.subjects)) return []
    const subjects: BindingSubject[] = []
    for (const s of parsed.subjects as Array<Record<string, unknown>>) {
      if (!s || typeof s.kind !== 'string' || typeof s.name !== 'string') continue
      const namespace = typeof s.namespace === 'string' && s.namespace
        ? s.namespace
        : s.kind === 'ServiceAccount' ? bindingNamespace : undefined
      subjects.push({ kind: s.kind, name: s.name, namespace })
    }
    return subjects
  } catch {
    return []
  }
}

// ============================================================
// Functions
// ============================================================

/**
 * Extract ResourceRef[] from YAML manifest.
 *
 * Flow:
 * 1. Expand Lists and JSON arrays into their items (as deploy does)
 * 2. Inject namespace (same logic as deploy)
 * 3. Validate YAML syntax
 * 4. Extract resource identity from each document
 * 5. Build ResourceRef for each valid document
 *
 * Invalid documents are collected in invalidDocuments array; their index is
 * the document's position after the expansion.
 */
export function extractResourceRefs(
  yaml: string,
  clusterId: string,
  contextNamespace: string | null,
  isNamespacedFn: (resourceType: string) => boolean
): ExtractResult {
  // What deploy applied: list items, namespace injected
  const yamlWithNs = injectNamespaceToManifest(expandManifestLists(yaml), contextNamespace, isNamespacedFn)
  const validationResult = validateYamlSyntax(yamlWithNs)

  const resources: ResourceRef[] = []
  const invalidDocuments: Array<{ index: number; reason: string }> = []
  const bindingSubjects: ExtractResult['bindingSubjects'] = []

  for (const doc of validationResult.documents) {
    if (doc.parseError) {
      invalidDocuments.push({ index: doc.index, reason: doc.parseError.message })
      continue
    }
    if (!doc.identity) {
      if (doc.content.trim() !== '') {
        invalidDocuments.push({ index: doc.index, reason: 'Missing kind or metadata.name' })
      }
      continue
    }

    const { kind, namespace, name } = doc.identity
    const resourceType = kindToResourceType(kind)
    const isNamespaced = isNamespacedFn(resourceType)

    if (isNamespaced && !namespace) {
      invalidDocuments.push({ index: doc.index, reason: `${kind}/${name} requires namespace` })
      continue
    }

    const ref: ResourceRef = {
      uid: '',
      name,
      namespace: isNamespaced ? namespace : undefined,
      resourceType,
      clusterId,
    }
    resources.push(ref)
    if (BINDING_RESOURCE_TYPES.has(resourceType)) {
      bindingSubjects.push({ ref, subjects: readBindingSubjects(doc.content, ref.namespace) })
    }
  }

  return { resources, invalidDocuments, bindingSubjects }
}

/**
 * Check which resources exist via GetResource.
 *
 * Uses chunked parallel requests with CONCURRENCY limit to avoid
 * overwhelming the API while still being faster than sequential.
 *
 * Returns existence status for each resource:
 * - exists: true if GetResource succeeded
 * - exists: false, error: undefined if "not found"
 * - exists: false, error: string for other errors (permission, network)
 */
export async function checkResourcesExist(
  resources: ResourceRef[],
  getResourceFn: (params: {
    clusterId: string
    namespace: string
    resourceType: string
    name: string
  }) => Promise<unknown>
): Promise<ResourceExistenceResult[]> {
  const CONCURRENCY = 5
  const results: ResourceExistenceResult[] = []

  for (let i = 0; i < resources.length; i += CONCURRENCY) {
    const chunk = resources.slice(i, i + CONCURRENCY)
    const chunkResults = await Promise.all(
      chunk.map(async (ref): Promise<ResourceExistenceResult> => {
        try {
          await getResourceFn({
            clusterId: ref.clusterId,
            namespace: ref.namespace || '',
            resourceType: ref.resourceType,
            name: ref.name,
          })
          return { ref, exists: true }
        } catch (err) {
          const message = err instanceof Error ? err.message : String(err)
          if (message.toLowerCase().includes('not found')) {
            return { ref, exists: false }
          }
          return { ref, exists: false, error: message }
        }
      })
    )
    results.push(...chunkResults)
  }

  return results
}

/**
 * Build display name for a resource.
 *
 * Format:
 * - Namespaced: "resourceType/namespace/name"
 * - Cluster-scoped: "resourceType/name"
 */
export function buildResourceDisplayName(ref: ResourceRef): string {
  if (ref.namespace) {
    return `${ref.resourceType}/${ref.namespace}/${ref.name}`
  }
  return `${ref.resourceType}/${ref.name}`
}
