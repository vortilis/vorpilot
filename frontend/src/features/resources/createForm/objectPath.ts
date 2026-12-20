/**
 * objectPath.ts — paths into a Kubernetes object, as arrays of segments, and
 * the field-path text the API server reports errors in. Pure functions, no Vue.
 *
 * A form keeps paths as segments (a property name or a list index), so a map
 * key with "." or "/" in it ("app.kubernetes.io/name") is one segment, never
 * split. The text form ("spec.template.spec.containers[0].image") exists only
 * to meet the server: a validation cause names its field that way, and a map
 * key comes in brackets ("metadata.labels[app.kubernetes.io/name]").
 */

export type Segment = string | number
export type Path = readonly Segment[]

/** An object or list one can step into. */
type Container = Record<string | number, unknown>

function isContainer(value: unknown): value is Container {
  return typeof value === 'object' && value !== null
}

/** The value at path, or undefined when the path does not exist. */
export function getAt(root: unknown, path: Path): unknown {
  let node: unknown = root
  for (const segment of path) {
    if (!isContainer(node)) return undefined
    node = node[segment]
  }
  return node
}

/** Writes value at path, creating the objects and lists on the way. */
export function setAt(root: Record<string, unknown>, path: Path, value: unknown): void {
  if (path.length === 0) throw new Error('setAt: empty path')
  let node: Container = root
  for (let i = 0; i < path.length - 1; i++) {
    const segment = path[i]
    const next = node[segment]
    if (!isContainer(next)) node[segment] = typeof path[i + 1] === 'number' ? [] : {}
    node = node[segment] as Container
  }
  node[path[path.length - 1]] = value
}

/**
 * Removes what is at path: a property is deleted, a list element is spliced
 * out (the elements after it move up). A missing path is a no-op.
 */
export function deleteAt(root: unknown, path: Path): void {
  if (path.length === 0) return
  const parent = getAt(root, path.slice(0, -1))
  const last = path[path.length - 1]
  if (Array.isArray(parent) && typeof last === 'number') {
    if (last < parent.length) parent.splice(last, 1)
  } else if (isContainer(parent)) {
    delete parent[last]
  }
}

/** ['spec', 'containers', 0, 'image'] → "spec.containers[0].image". */
export function toFieldPath(path: Path): string {
  let text = ''
  for (const segment of path) {
    if (typeof segment === 'number') text += `[${segment}]`
    else text += text === '' ? segment : `.${segment}`
  }
  return text
}

/**
 * A field path as the server reports it → segments. A leading dot is dropped
 * (some causes carry one); "[3]" is an index, "[any.key]" a map key.
 */
export function parseFieldPath(text: string): Segment[] {
  const segments: Segment[] = []
  let i = text.startsWith('.') ? 1 : 0
  let name = ''
  while (i < text.length) {
    const ch = text[i]
    if (ch === '.') {
      if (name) segments.push(name)
      name = ''
      i++
    } else if (ch === '[') {
      if (name) segments.push(name)
      name = ''
      const end = text.indexOf(']', i)
      const inner = end === -1 ? text.slice(i + 1) : text.slice(i + 1, end)
      segments.push(/^\d+$/.test(inner) ? Number(inner) : inner)
      i = end === -1 ? text.length : end + 1
    } else {
      name += ch
      i++
    }
  }
  if (name) segments.push(name)
  return segments
}

/** Whether prefix is path or one of its parents. */
export function isPathPrefix(prefix: Path, path: Path): boolean {
  if (prefix.length > path.length) return false
  return prefix.every((segment, i) => segment === path[i])
}

/**
 * Whether prefix is path or one of its parents, in field-path text: a map key
 * ("spec.nodeSelector[foo]") and an index both continue a path.
 */
export function fieldPathCovers(prefix: string, path: string): boolean {
  if (path === prefix) return true
  return path.startsWith(prefix) && (path[prefix.length] === '.' || path[prefix.length] === '[')
}

/**
 * Of items with a field path, the one whose path is the longest that covers a
 * server cause's path (a leading dot ignored); null for none or an empty path.
 * On a tie the later item wins, so an item added after others can override.
 */
export function longestCovering<T extends { path: string }>(items: readonly T[], causePath: string): T | null {
  const normalized = causePath.replace(/^\./, '')
  if (!normalized) return null
  let best: T | null = null
  for (const item of items) {
    if (fieldPathCovers(item.path, normalized) && (!best || item.path.length >= best.path.length)) best = item
  }
  return best
}
