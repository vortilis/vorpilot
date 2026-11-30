/**
 * yamlNamespace.ts — Namespace injection for multi-doc YAML manifests.
 *
 * Injects target namespace into namespaced resources that lack explicit namespace.
 * Used by MacroToolbar and YamlEditor before apply operations.
 *
 * Rules:
 * - If targetNamespace is null → return yaml as-is (All namespaces / cluster-scoped context)
 * - For each document: check if namespaced via isNamespacedFn
 * - If namespaced and no metadata.namespace → inject targetNamespace
 * - Cluster-scoped resources (ClusterRole, PV, etc.) are skipped
 */
import { parseManifestDocument, stringifyManifest } from '@/lib/manifestYaml'
import { splitMultiDocYaml, kindToResourceType } from './yamlValidation'

/**
 * Inject namespace into multi-doc YAML for namespaced resources without namespace.
 *
 * @param yaml - Raw YAML string (single or multi-doc)
 * @param targetNamespace - Namespace to inject (null = skip injection)
 * @param isNamespacedFn - Function to check if resource type is namespaced
 * @returns Modified YAML string with injected namespaces
 */
export function injectNamespaceToManifest(
  yaml: string,
  targetNamespace: string | null,
  isNamespacedFn: (resourceType: string) => boolean
): string {
  const rawDocs = splitMultiDocYaml(yaml)
  const modifiedDocs: string[] = []

  for (const rawDoc of rawDocs) {
    // Skip empty documents
    if (!rawDoc.content.trim()) {
      continue
    }

    try {
      const doc = parseManifestDocument(rawDoc.content)

      // Skip if parse errors
      if (doc.errors.length > 0) {
        modifiedDocs.push(rawDoc.content)
        continue
      }

      const parsed = doc.toJS() as Record<string, unknown> | null
      // Skip documents that parse to null (e.g., comment-only documents)
      if (!parsed || typeof parsed !== 'object') {
        continue
      }

      const kind = parsed.kind as string | undefined
      // If document has content but no kind, pass through (let server report the error)
      if (!kind) {
        modifiedDocs.push(rawDoc.content)
        continue
      }

      // If no target namespace, keep document as-is (no injection)
      if (!targetNamespace) {
        modifiedDocs.push(rawDoc.content)
        continue
      }

      // Check if this resource type is namespaced
      const resourceType = kindToResourceType(kind)
      if (!isNamespacedFn(resourceType)) {
        // Cluster-scoped resource, don't inject namespace
        modifiedDocs.push(rawDoc.content)
        continue
      }

      // Check if namespace already set
      const metadata = parsed.metadata as Record<string, unknown> | undefined
      if (metadata?.namespace) {
        // Already has namespace, don't override
        modifiedDocs.push(rawDoc.content)
        continue
      }

      // Inject namespace
      parsed.metadata = {
        ...metadata,
        namespace: targetNamespace,
      }

      // Serialize back to YAML (stringify adds trailing newline)
      modifiedDocs.push(stringifyManifest(parsed))
    } catch {
      // On any error, keep original content
      modifiedDocs.push(rawDoc.content)
    }
  }

  // Join with YAML document separator
  // Normalize: ensure trailing newline before separator (stringify adds it, rawDoc.content may not)
  const normalized = modifiedDocs.map(d => d.endsWith('\n') ? d : d + '\n')
  return normalized.join('---\n')
}
