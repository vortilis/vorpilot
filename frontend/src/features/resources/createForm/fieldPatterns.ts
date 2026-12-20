/**
 * fieldPatterns.ts — the fields a create page's hand-made sections draw, and
 * those they require, written as dotted patterns relative to where a section
 * edits: "*" stands for every element of a list (or child of an object) the
 * object holds now. Pure; shared by the create pages.
 *
 * Targets: a field a cause names that is not in the object yet still counts
 * (only "*" needs the object), so a server error finds its field by the
 * longest covering path (useCreateDoc).
 *
 * Required fields: "guard|field" — the field is required wherever the guard
 * exists in the object now (a chosen source, a row the user added); an empty
 * guard means the base itself.
 */
import { getAt, toFieldPath, type Path } from './objectPath'
import type { DocTarget } from '../composables/useCreateDoc'

/** Patterns under a prefix ("" stands for the prefix itself). */
export function prefixed(prefix: string, patterns: readonly string[]): string[] {
  return patterns.map(pattern => (pattern ? `${prefix}.${pattern}` : prefix))
}

/** The concrete paths a pattern names in the object now. */
export function expand(object: Record<string, unknown>, base: Path, pattern: string): Path[] {
  let paths: Path[] = [base]
  for (const part of pattern.split('.')) {
    if (part === '') continue
    if (part !== '*') {
      paths = paths.map(path => [...path, part])
      continue
    }
    paths = paths.flatMap(path => {
      const value = getAt(object, path)
      if (Array.isArray(value)) return value.map((_, index) => [...path, index])
      if (typeof value === 'object' && value !== null) return Object.keys(value).map(key => [...path, key])
      return []
    })
  }
  return paths
}

/** Adds the targets the patterns name under base, on one tab. */
export function pushTargets<Tab extends string>(
  out: DocTarget<Tab>[], object: Record<string, unknown>, base: Path, patterns: readonly string[], tab: Tab,
): void {
  for (const pattern of patterns) {
    for (const path of expand(object, base, pattern)) out.push({ path: toFieldPath(path), tab })
  }
}

export function isBlank(value: unknown): boolean {
  return value === undefined || value === null || (typeof value === 'string' && value.trim() === '')
}

/** Adds the field paths of required fields left empty ("guard|field" patterns). */
export function missingIn(object: Record<string, unknown>, base: Path, patterns: readonly string[], out: string[]): void {
  for (const pattern of patterns) {
    const [guard, field] = pattern.split('|')
    const guards = guard ? expand(object, base, guard) : [base]
    for (const at of guards) {
      if (getAt(object, at) === undefined) continue
      const path = [...at, ...field.split('.')]
      if (isBlank(getAt(object, path))) out.push(toFieldPath(path))
    }
  }
}
