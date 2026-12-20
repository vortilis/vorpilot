/**
 * objectBuild.ts — the object a form sends: a copy of its state with the empty
 * parts it should not send left out, and the preview's copy with secret values
 * masked. Pure.
 *
 * What goes: null and undefined; an object or list that ended up empty after
 * its children were pruned ({} once its last field was cleared). What stays,
 * always: 0, false and "" (the editors never write "" by accident — an emptied
 * field is removed at once — so a "" in the object is meant: a label value,
 * storageClassName "" for "no class"); every list element (a row the user
 * added, so the server's error on it has somewhere to land); and the empty
 * objects and lists the caller's keep() names: those the schema requires, a
 * chosen variant that is empty on purpose (emptyDir: {}), and what a kind
 * keeps (CreateKindSpec.keep): a selector where {} means "all".
 */
import { toRaw } from 'vue'
import { setAt, getAt, type Path, type Segment } from './objectPath'

/** Whether an empty object or list at path stays in the object. */
export type KeepEmpty = (path: Path, value: Record<string, unknown> | unknown[]) => boolean

/** A deep copy of plain JSON data (the form's object holds nothing else). */
export function cloneObject<T>(value: T): T {
  return JSON.parse(JSON.stringify(toRaw(value))) as T
}

function isEmptyContainer(value: unknown): value is Record<string, unknown> | unknown[] {
  if (Array.isArray(value)) return value.length === 0
  return typeof value === 'object' && value !== null && Object.keys(value).length === 0
}

function pruneInto(value: unknown, path: Segment[], keep: KeepEmpty): unknown {
  if (Array.isArray(value)) {
    // Elements stay, even empty: the user added them.
    return value.map((item, index) => {
      const pruned = pruneInto(item, [...path, index], keep)
      return pruned === undefined ? {} : pruned
    })
  }
  if (typeof value === 'object' && value !== null) {
    const out: Record<string, unknown> = {}
    for (const [key, child] of Object.entries(value)) {
      if (child === null || child === undefined) continue
      const childPath = [...path, key]
      const pruned = pruneInto(child, childPath, keep)
      if (pruned === undefined) continue
      if (isEmptyContainer(pruned) && !keep(childPath, pruned)) continue
      out[key] = pruned
    }
    return out
  }
  return value
}

/** A pruned copy of object (see the header). The root itself always stays. */
export function pruneObject(object: Record<string, unknown>, keep: KeepEmpty): Record<string, unknown> {
  return pruneInto(cloneObject(object), [], keep) as Record<string, unknown>
}

export const MASK = '••••'

/** Replaces the values at the given paths (scalars or whole maps' values) with MASK, in place. */
export function maskPaths(object: Record<string, unknown>, paths: readonly Path[]): void {
  for (const path of paths) {
    const value = getAt(object, path)
    if (value === undefined) continue
    if (typeof value === 'object' && value !== null && !Array.isArray(value)) {
      for (const key of Object.keys(value)) (value as Record<string, unknown>)[key] = MASK
    } else {
      setAt(object, path, MASK)
    }
  }
}
