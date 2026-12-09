/**
 * affinityPatch.ts — the JSON merge patch the Affinity dialog applies: the
 * three pod spec fields the form owns, nested at the kind's pod spec path,
 * and nothing else of the workload.
 *
 * Merge patch semantics shape it: an object merges key by key, so every part
 * the form leaves empty is sent as `null` (removed), and a nodeSelector key the
 * form dropped is sent as `null` too; an array (tolerations, terms) replaces
 * the whole array.
 */
import { obj, podSpecFieldsFromForm, podSpecPath, type AffinityForm, type Obj } from './affinityModel'

/** The merge patch for `form`, given the pod spec it was read from. */
export function affinityMergePatch(resourceType: string, original: Obj | undefined, form: AffinityForm): Obj {
  const path = podSpecPath(resourceType)
  if (!path) throw new Error(`Affinity is not edited for ${resourceType}`)
  const fields = podSpecFieldsFromForm(form)
  let nodeSelector: Obj | null = fields.nodeSelector
  const before = obj(original?.nodeSelector)
  if (nodeSelector && before) {
    nodeSelector = { ...nodeSelector }
    for (const key of Object.keys(before)) if (!(key in nodeSelector)) nodeSelector[key] = null
  }
  let patch: Obj = { nodeSelector, affinity: fields.affinity, tolerations: fields.tolerations }
  for (const key of [...path].reverse()) patch = { [key]: patch }
  return patch
}
