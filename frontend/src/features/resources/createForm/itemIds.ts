/**
 * itemIds.ts — stable identities for list elements of a form's object
 * (containers, volumes, ports, env rows), kept outside the object.
 *
 * A form keeps state about an element that is not part of the object: what the
 * user typed but is not valid yet, the optional fields they added, the tab that
 * shows it. Keyed by index, that state would move to another element when one
 * before it is removed, or when a container moves between init and regular
 * containers. So each object element gets an id, held in a WeakMap keyed by the
 * raw object (reactive proxies of one object differ; the raw object does not):
 * the id never reaches the manifest, and a removed element takes its id with
 * it. Elements must be moved, never cloned — a clone is a new element.
 *
 * A stable key is a path whose indexes of object elements are replaced by their
 * ids ("spec·template·spec·containers·#4·image"): it names the same field after
 * the list changes. Scalar list elements (args) have no id; their index stays.
 */
import { toRaw } from 'vue'
import { getAt, type Path, type Segment } from './objectPath'

const ids = new WeakMap<object, string>()
let counter = 0

/** The id of an object element, assigned on first use. */
export function itemId(item: object): string {
  const raw = toRaw(item)
  let id = ids.get(raw)
  if (!id) {
    id = `#${++counter}`
    ids.set(raw, id)
  }
  return id
}

/**
 * The elements of a list with their ids, for a v-for key: a row's component
 * (and what it holds: an open menu, a read under way) follows its element
 * when one before it is removed. A non-object element keeps its index.
 */
export function keyedElements(list: unknown): { key: string; index: number }[] {
  return Array.isArray(list)
    ? list.map((item, index) => ({ key: isObject(item) ? itemId(item) : `@${index}`, index }))
    : []
}

const SEPARATOR = '·'

function isObject(value: unknown): value is object {
  return typeof value === 'object' && value !== null
}

/** The stable key of path in root (see the header). */
export function stableKey(root: unknown, path: Path): string {
  const parts: string[] = []
  let node: unknown = root
  for (const segment of path) {
    const next = isObject(node) ? (node as Record<Segment, unknown>)[segment] : undefined
    if (typeof segment === 'number' && isObject(next)) parts.push(itemId(next))
    else parts.push(String(segment))
    node = next
  }
  return parts.join(SEPARATOR)
}

/**
 * The current path of a stable key, or null when an element on it is gone.
 * Numbers in the key are indexes of scalar elements; "#n" are element ids.
 */
export function resolveStableKey(root: unknown, key: string): Path | null {
  if (key === '') return []
  const path: Segment[] = []
  for (const part of key.split(SEPARATOR)) {
    const node = getAt(root, path)
    if (part.startsWith('#') && Array.isArray(node)) {
      const index = node.findIndex(item => isObject(item) && itemId(item) === part)
      if (index === -1) return null
      path.push(index)
    } else if (/^\d+$/.test(part) && Array.isArray(node)) {
      path.push(Number(part))
    } else {
      path.push(part)
    }
  }
  return path
}

/** Whether key is prefix or under it (stable keys of one root). */
export function isKeyUnder(prefix: string, key: string): boolean {
  return key === prefix || key.startsWith(prefix + SEPARATOR) || prefix === ''
}
