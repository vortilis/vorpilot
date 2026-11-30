/**
 * Namespace suspend/resume — Annotation operations
 *
 * Adds/removes annotations via RFC-7386 JSON Merge Patch (PatchResource).
 * Replaces the old SSA + force + full-manifest + conflict-retry workaround:
 * the patch is blind and minimal, so no Get → Modify → Apply
 * round-trip, no managedFields/resourceVersion scrubbing, and no retry loop.
 */
import { useScoutClient } from '@/services/scoutClient'

/**
 * Add annotations to a resource via a minimal merge-patch.
 *
 * RFC-7386: only the listed keys are set; unspecified keys are untouched
 * (minimal path). A returned response = success; a thrown error = failure.
 *
 * @param resourceType - 'deployments' | 'statefulsets' | 'namespaces' (plural)
 * @param annotations - key-value pairs to add
 */
export async function addAnnotations(
  clusterId: string,
  namespace: string, // '' for cluster-scoped (namespaces)
  resourceType: string,
  name: string,
  annotations: Record<string, string>
): Promise<void> {
  const client = useScoutClient()
  const patch = JSON.stringify({ metadata: { annotations } })
  await client.patchResource!({
    clusterId,
    namespace,
    resourceType,
    name,
    patchType: 'MERGE',
    patch,
  })
}

/**
 * Remove annotations from a resource via a minimal merge-patch.
 *
 * RFC-7386: a null value deletes the key. Unspecified keys are untouched.
 *
 * @param resourceType - 'deployments' | 'statefulsets' | 'namespaces' (plural)
 * @param keysToRemove - annotation keys to delete
 */
export async function removeAnnotations(
  clusterId: string,
  namespace: string, // '' for cluster-scoped (namespaces)
  resourceType: string,
  name: string,
  keysToRemove: string[]
): Promise<void> {
  if (keysToRemove.length === 0) return
  const client = useScoutClient()
  // RFC-7386: null deletes the key.
  const annotations = Object.fromEntries(keysToRemove.map((k) => [k, null]))
  const patch = JSON.stringify({ metadata: { annotations } })
  await client.patchResource!({
    clusterId,
    namespace,
    resourceType,
    name,
    patchType: 'MERGE',
    patch,
  })
}
