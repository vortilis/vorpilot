/**
 * kubeconfigEdit.ts — the kubeconfig page's edit rules as pure functions:
 * whether a file may be edited, which clusters and users a context may use
 * (its own file's, in effect), which overridden definition takes effect when
 * one is renamed or deleted, the warnings an edit's dialog shows, and the
 * code of a refusal from Go ("<code>: <sentence>").
 *
 * The warnings name what the edit costs in the app: a rename or delete of a
 * context hides its pinned views and leaves its cluster if it is open (a
 * delete whose overridden definition takes effect only reloads it); any
 * change to a context in use — rename, delete, namespace, cluster, user —
 * makes Scout drop the cluster's clients and close its terminals, log tabs
 * and port-forwards.
 */
import type { backend } from '../../../wailsjs/go/models'

export type EditKind = 'rename' | 'delete' | 'namespace' | 'repoint'

/** What a cluster has open in the app. */
export interface ClusterImpact {
  pinnedViews: number
  open: boolean
  panelTabs: number
  portForwards: number
}

/** Why the file at path may not be edited; '' when it may. */
export function fileEditBlock(view: backend.KubeconfigView, path: string): string {
  const file = view.files.find(f => f.path === path)
  if (!file || !file.exists) return 'The file is no longer there.'
  if (file.error) return 'The file does not load.'
  if (file.unsupported) return `The file ${file.unsupported}.`
  if (file.duplicateOf || view.files.some(f => f.duplicateOf === path)) return 'The file is listed twice (through a link).'
  if (!file.writable) return 'The file cannot be written.'
  return ''
}

/** The first existing file of the list: where kubectl writes current-context. */
export function firstExistingFile(view: backend.KubeconfigView): backend.KubeconfigViewFile | undefined {
  return view.files.find(f => f.exists)
}

/** Names of the clusters or users in effect defined in file — what a context of file may use. */
export function sameFileNames(view: backend.KubeconfigView, kind: 'cluster' | 'user', file: string): string[] {
  const entities = kind === 'cluster' ? view.clusters : view.users
  return entities.filter(e => !e.shadowedBy && e.file === file).map(e => e.name).sort((a, b) => a.localeCompare(b))
}

type Definition = { name: string; file: string; shadowedBy: string }

/**
 * The file whose overridden definition of name takes effect once the one in
 * effect (in file) is renamed or deleted: the earliest of the others; '' for
 * none.
 */
export function twinFile(view: backend.KubeconfigView, definitions: readonly Definition[], name: string, file: string): string {
  const orders = new Map(view.files.map(f => [f.path, f.order]))
  const twins = definitions.filter(d => d.name === name && d.shadowedBy === file)
  twins.sort((a, b) => (orders.get(a.file) ?? 0) - (orders.get(b.file) ?? 0))
  return twins[0]?.file ?? ''
}

function plural(n: number, word: string): string {
  return `${n} ${word}${n === 1 ? '' : 's'}`
}

/**
 * The warnings of an edit of context name in use, given what its cluster has
 * open; twin names the file whose overridden definition takes effect.
 */
export function editWarnings(kind: EditKind, name: string, impact: ClusterImpact, twin = ''): string[] {
  const warnings: string[] = []
  if ((kind === 'rename' || kind === 'delete') && impact.pinnedViews > 0) {
    warnings.push(`${plural(impact.pinnedViews, 'pinned view')} of ${name} will no longer show.`)
  }
  if (impact.open) {
    warnings.push(kind === 'rename' || kind === 'delete'
      ? `${name} is open: the app leaves it.`
      : `${name} is open: its views reload.`)
  }
  const sessions = [
    impact.panelTabs ? plural(impact.panelTabs, 'terminal or log tab') : '',
    impact.portForwards ? plural(impact.portForwards, 'port-forward') : '',
  ].filter(Boolean)
  if (sessions.length) warnings.push(`Scout closes ${sessions.join(' and ')} of ${name}.`)
  if (twin) warnings.push(`The definition of ${name} in ${twin} takes effect instead.`)
  return warnings
}

export interface EntryRef {
  kind: string
  name: string
  file: string
}

/**
 * The definitions a selection of rows names, for a delete: placeholders and
 * group headers name none.
 */
export function entryRefsOf(view: backend.KubeconfigView, ids: readonly string[]): EntryRef[] {
  const refs: EntryRef[] = []
  for (const id of ids) {
    const context = view.contexts.find(c => c.id === id)
    const cluster = context ? undefined : view.clusters.find(c => c.id === id)
    const user = context || cluster ? undefined : view.users.find(u => u.id === id)
    const entity = context ?? cluster ?? user
    if (entity) refs.push({ kind: context ? 'context' : cluster ? 'cluster' : 'user', name: entity.name, file: entity.file })
  }
  return refs
}

/**
 * The warnings of deleting the contexts in effect named, summed: the pinned
 * views and open cluster of those that go, the sessions Scout closes of all.
 * A context whose overridden definition takes effect (replacedBy: its name →
 * that file) stays in the app under the other definition: its pins still
 * show, an open one reloads, and kubectl's current context, if it is one,
 * now means that definition.
 */
export function deleteWarnings(
  names: readonly string[], impactOf: (name: string) => ClusterImpact, current: string,
  replacedBy: ReadonlyMap<string, string> = new Map(),
): string[] {
  const total: ClusterImpact = { pinnedViews: 0, open: false, panelTabs: 0, portForwards: 0 }
  let open = ''
  for (const name of names) {
    const impact = impactOf(name)
    if (!replacedBy.has(name)) total.pinnedViews += impact.pinnedViews
    total.panelTabs += impact.panelTabs
    total.portForwards += impact.portForwards
    if (impact.open) open = name
  }
  const subject = names.length === 1 ? names[0] : `these ${plural(names.length, 'context')}`
  const warnings = editWarnings('delete', subject, { ...total, open: false })
  if (open) {
    const leaves = replacedBy.has(open) ? `${open} is open: its views reload.` : `${open} is open: the app leaves it.`
    warnings.splice(total.pinnedViews > 0 ? 1 : 0, 0, leaves)
  }
  if (names.includes(current)) {
    const twin = replacedBy.get(current)
    warnings.push(twin
      ? `${current} is kubectl's current context; its definition in ${twin} takes effect.`
      : `${current} is kubectl's current context; it is left pointing at the deleted context, as kubectl leaves it.`)
  }
  return warnings
}

/** The code and sentence of a refusal from Go; code '' for an unexpected error. */
export function parseEditError(error: unknown): { code: string; message: string } {
  const text = error instanceof Error ? error.message : String(error)
  const match = /^([a-z-]+): (.*)$/s.exec(text)
  return match ? { code: match[1], message: match[2] } : { code: '', message: text }
}

/** The hashes of every file, as the page sees them now. */
export function fileHashes(view: backend.KubeconfigView): Record<string, string> {
  return Object.fromEntries(view.files.map(f => [f.path, f.hash]))
}

/** Whether any file's hash differs from a snapshot. */
export function hashesChanged(view: backend.KubeconfigView, snapshot: Record<string, string>): boolean {
  const now = fileHashes(view)
  const paths = new Set([...Object.keys(now), ...Object.keys(snapshot)])
  return [...paths].some(path => now[path] !== snapshot[path])
}
