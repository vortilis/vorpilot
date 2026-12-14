/**
 * yamlListExpand.ts — a List or a JSON array in a manifest becomes one
 * document per item, before the deploy flows (editor, macros) or the delete
 * flows (editor Delete, macro Undeploy — extractResourceRefs) read it.
 *
 * `kubectl get … -o yaml` gives a `kind: List`, and a JSON array is a common
 * way to hand over several objects. Neither has a `metadata.name`, so the
 * editor's checks found "no valid Kubernetes resources" in them; expanded,
 * namespace injection, apply order, the dry-run notes, the history and a
 * later Undeploy each see every object. Scout expands lists the same way (apply_parse.go), which keeps
 * other API clients working; this is what makes the editor accept them.
 *
 * The rule is Scout's: kind "List" (no items: an empty list), or any "*List"
 * kind with an items array, or a JSON array; a list inside a list too. A
 * document whose items are not all objects stays as written — Scout then names
 * the bad item.
 *
 * Only an expanded document is written anew (through manifestYaml, so values
 * read back the same on Scout's side), and its comments are lost; a manifest
 * without lists comes back byte for byte. Like namespace injection, the
 * rewrite goes through JavaScript numbers: an integer beyond 2^53 in an
 * expanded document loses precision.
 */
import { parseManifestDocument, stringifyManifest } from '@/lib/manifestYaml'
import { splitMultiDocYaml } from './yamlValidation'

type ManifestObject = Record<string, unknown>

function isObject(value: unknown): value is ManifestObject {
  return typeof value === 'object' && value !== null && !Array.isArray(value)
}

/** The items a value stands for, or null when it is a single object (or not an object at all). */
function listItems(value: unknown): unknown[] | null {
  if (Array.isArray(value)) return value
  if (!isObject(value) || typeof value.kind !== 'string' || !value.kind.endsWith('List')) return null
  if (value.kind === 'List' && value.items == null) return []
  return Array.isArray(value.items) ? value.items : null
}

/** The objects a list stands for, nested lists flattened; null when an item is not an object. */
function flatten(items: unknown[]): ManifestObject[] | null {
  const out: ManifestObject[] = []
  for (const item of items) {
    const nested = listItems(item)
    if (nested) {
      const inner = flatten(nested)
      if (!inner) return null
      out.push(...inner)
    } else if (isObject(item)) {
      out.push(item)
    } else {
      return null
    }
  }
  return out
}

/**
 * Expand every List or JSON array document of a manifest into one document per
 * item. Returns the input unchanged when it has none.
 */
export function expandManifestLists(manifest: string): string {
  const blocks = splitMultiDocYaml(manifest)
  let expanded = false
  const docs: string[] = []
  for (const block of blocks) {
    if (block.content.trim() === '') continue
    const doc = parseManifestDocument(block.content)
    const items = doc.errors.length === 0 ? listItems(doc.toJS()) : null
    const objects = items ? flatten(items) : null
    if (objects) {
      expanded = true
      docs.push(...objects.map((o) => stringifyManifest(o)))
    } else {
      docs.push(block.content.endsWith('\n') ? block.content : `${block.content}\n`)
    }
  }
  return expanded ? docs.join('---\n') : manifest
}
