/**
 * deployPreview.ts — what a deploy does to objects besides writing the file's
 * values, read from the dry-run's per-document previews (removeMissing) and
 * turned into what the confirmation shows (DeployPreviewBlock.vue):
 * - removed — the lines the file no longer has, which leave the cluster;
 * - kept — fields the file lacks that stay, because others hold them;
 * - changed — values the cluster itself changes.
 *
 * Used by every path that applies a manifest: Deploy, the YAML editor's save
 * and overwrite of several documents, the macro toolbar, the built-in pod sets.
 * Paths only: the hub sends no values, the object may be a Secret.
 */
import type { ConfirmedPreview, DeployPreview, ResourceApplyResult } from '@/services/adapters/types-actions'
import { resourceNamer, type ApplyWarnings } from '@/lib/applyWarnings'

/** The lines of one object */
export interface PreviewGroup {
  resource: string
  lines: string[]
}

/** The fields of one object one manager holds */
export interface KeptGroup {
  /** "Deployment/web: 3 fields stay, managed by hpa" */
  summary: string
  lines: string[]
}

export interface DeployPreviewView {
  removed: PreviewGroup[]
  kept: KeptGroup[]
  changed: PreviewGroup[]
}

/** The owner actions of the UI write under; a server recorded "scout" before it had a name. */
export const ACTION_MANAGERS: ReadonlySet<string> = new Set(['vorpilot', 'scout'])

/** The owner of a field in a conflict, for people. */
export function ownerName(manager: string): string {
  if (!manager) return 'another controller'
  return ACTION_MANAGERS.has(manager) ? 'an action in VorPilot' : manager
}

const more = (count: number) => (count > 0 ? [`and ${count} more`] : [])

function removedLines(p: DeployPreview): string[] {
  return [
    ...(p.replicas ? [`replicas: ${p.replicas.from} → ${p.replicas.to}`] : []),
    ...p.changedLists.map((l) => `${l.path}: ${l.from} → ${l.to} items`),
    ...p.removedFields,
    ...more(p.removedOmitted),
  ]
}

/** The owner a deploy writes under: fields it "keeps" are lines the file dropped and the cluster did not. */
const DEPLOY_MANAGER = 'kubectl-client-side-apply'

function keptSummary(resource: string, manager: string, count: number): string {
  if (manager === DEPLOY_MANAGER) {
    return `${resource}: ${count === 1 ? '1 line' : `${count} lines`} removed from the file ${count === 1 ? 'stays' : 'stay'}, the cluster keeps ${count === 1 ? 'it' : 'them'}`
  }
  const fields = count === 1 ? '1 field not in the file stays' : `${count} fields not in the file stay`
  if (!manager) return `${resource}: ${fields}, no owner recorded`
  if (ACTION_MANAGERS.has(manager)) return `${resource}: ${fields}, set by an action in VorPilot`
  return `${resource}: ${fields}, managed by ${manager}`
}

/** What the confirmation shows of the results; undefined when there is nothing to tell. */
export function deployPreviewView(results: ResourceApplyResult[]): DeployPreviewView | undefined {
  const nameOf = resourceNamer(results)
  const view: DeployPreviewView = { removed: [], kept: [], changed: [] }
  for (const r of results) {
    const p = r.preview
    if (!p) continue
    const resource = nameOf(r)
    const removed = removedLines(p)
    if (removed.length > 0) view.removed.push({ resource, lines: removed })
    const changed = [...p.overriddenFields, ...more(p.overriddenOmitted)]
    if (changed.length > 0) view.changed.push({ resource, lines: changed })
    for (const k of p.keptFields) {
      view.kept.push({ summary: keptSummary(resource, k.manager, k.count), lines: [...k.paths, ...more(k.count - k.paths.length)] })
    }
  }
  return view.removed.length + view.kept.length + view.changed.length > 0 ? view : undefined
}

/** True when the deploy takes something away. */
export function removesFields(view: DeployPreviewView | undefined): boolean {
  return (view?.removed.length ?? 0) > 0
}

/**
 * The previews the user agreed to, for the write. results are of the documents
 * that will be sent, in their order: a dropped document shifts the next ones.
 */
export function confirmedPreviews(results: ResourceApplyResult[]): ConfirmedPreview[] {
  return results.flatMap((r, documentIndex) => (r.preview ? [{ documentIndex, digest: r.preview.digest }] : []))
}

/**
 * A note for a hub that predates removeMissing: it says nothing of what it
 * leaves behind. Empty for a hub that knows it.
 */
export function olderHubNote(results: ResourceApplyResult[]): string[] {
  // A conflict comes with a preview too, from a hub that knows it
  const older = results.some((r) => !r.preview && (r.status !== 'FAILED' || (r.conflicts?.length ?? 0) > 0))
  return older ? ['⚠ This hub is older than this page: lines removed from the file stay in the cluster.'] : []
}

/**
 * The warnings with the values the cluster changed added, for the notice after
 * a write: a webhook may answer a write otherwise than its dry-run.
 */
export function withChangedValues(warnings: ApplyWarnings, results: ResourceApplyResult[] | undefined): ApplyWarnings {
  const nameOf = resourceNamer(results ?? [])
  const rows = (results ?? []).flatMap((r) => {
    const docKey = `${r.kind}/${r.namespace ?? ''}/${r.name}`
    return (r.preview?.overriddenFields ?? []).map((path) => {
      const text = `the cluster changed ${path}`
      return { key: `${docKey}/${text}`, docKey, resource: nameOf(r), text }
    })
  })
  return rows.length > 0 ? { rows: [...warnings.rows, ...rows], omitted: warnings.omitted } : warnings
}
