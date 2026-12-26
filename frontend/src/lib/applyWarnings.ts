/**
 * applyWarnings.ts — the API server's warnings of an apply (Pod Security
 * "warn", deprecated APIs and fields, a policy or webhook that warns), read
 * from the per-document results and turned into the lines a dialog shows.
 *
 * Three steps, used by every apply path (Deploy, the YAML editor's save, the
 * macro toolbar, the built-in pod sets, the create form):
 * - applyWarnings(results) — one row per document and text, plus each
 *   document's count of warnings Scout left out;
 * - unseenWarnings(before, after) — what the write added to what the dry-run
 *   already showed, so the notice after a write repeats nothing;
 * - groupWarnings(w) — the rows as display lines, one text once with the
 *   resources that drew it ("Deployment/a, Deployment/b: text").
 *
 * The texts are the server's: show them interpolated, never as HTML.
 */
import type { ResourceApplyResult } from '@/services/adapters/types-actions'

/** One warning of one document */
export interface WarningRow {
  /** kind + namespace + name + text: the same warning of the same object */
  key: string
  /** kind + namespace + name */
  docKey: string
  /** "Kind/name", plus " in ns" when the documents span namespaces */
  resource: string
  text: string
}

/** A document whose warnings Scout did not all send */
export interface OmittedRow {
  docKey: string
  resource: string
  /** Warnings left out */
  count: number
  /** Warnings sent plus left out: what the document drew in all */
  total: number
}

export interface ApplyWarnings {
  rows: WarningRow[]
  omitted: OmittedRow[]
}

/** Title of the notice after an apply (Deploy, a save, the macro toolbar) */
export const APPLY_WARNED_TITLE = 'The cluster warned while applying'
/** Title of the notice after the create form's write */
export const CREATE_WARNED_TITLE = 'The cluster warned while creating'

/** Above this many resources on one text, the rest are counted ("and 98 more") */
const MAX_NAMED_RESOURCES = 3

export const NO_WARNINGS: ApplyWarnings = Object.freeze({
  rows: Object.freeze([]),
  omitted: Object.freeze([]),
}) as unknown as ApplyWarnings

function docKeyOf(r: Pick<ResourceApplyResult, 'kind' | 'namespace' | 'name'>): string {
  return `${r.kind}/${r.namespace ?? ''}/${r.name}`
}

/** Names a document of the results: "Kind/name", plus " in ns" when they span namespaces. */
export function resourceNamer(results: ResourceApplyResult[]): (r: ResourceApplyResult) => string {
  // A cluster-scoped document (a Namespace, a CRD) is in no namespace: it does
  // not make the namespaced ones span several.
  const namespaces = new Set(results.map((r) => r.namespace ?? '').filter(Boolean))
  return (r) => (namespaces.size > 1 && r.namespace ? `${r.kind}/${r.name} in ${r.namespace}` : `${r.kind}/${r.name}`)
}

/** The warnings of one apply's results; none → NO_WARNINGS */
export function applyWarnings(results: ResourceApplyResult[] | undefined): ApplyWarnings {
  if (!results?.length) return NO_WARNINGS
  const nameOf = resourceNamer(results)
  const rows: WarningRow[] = []
  const omitted: OmittedRow[] = []
  for (const r of results) {
    const texts = r.warnings ?? []
    const count = r.warningsOmitted ?? 0
    if (texts.length === 0 && count === 0) continue
    const docKey = docKeyOf(r)
    const resource = nameOf(r)
    for (const text of texts) rows.push({ key: `${docKey}/${text}`, docKey, resource, text })
    if (count > 0) omitted.push({ docKey, resource, count, total: texts.length + count })
  }
  if (rows.length === 0 && omitted.length === 0) return NO_WARNINGS
  return { rows, omitted }
}

/** True when there is anything to show */
export function hasWarnings(w: ApplyWarnings): boolean {
  return w.rows.length > 0 || w.omitted.length > 0
}

/**
 * Several applies' warnings as one, each row once (by key) and each
 * document's omitted count once (the largest).
 */
export function mergeWarnings(...all: ApplyWarnings[]): ApplyWarnings {
  const rows = new Map<string, WarningRow>()
  const omitted = new Map<string, OmittedRow>()
  for (const w of all) {
    for (const row of w.rows) if (!rows.has(row.key)) rows.set(row.key, row)
    for (const o of w.omitted) {
      const seen = omitted.get(o.docKey)
      if (!seen || o.total > seen.total) omitted.set(o.docKey, o)
    }
  }
  if (rows.size === 0 && omitted.size === 0) return NO_WARNINGS
  return { rows: [...rows.values()], omitted: [...omitted.values()] }
}

/**
 * What after adds to before: rows whose key before lacks — by kind, namespace,
 * name and text, never by document index (a built-in set drops a document
 * between its dry-run and its write). A document's "N more" stays only when
 * the document has a new text or drew more warnings in all than before.
 */
export function unseenWarnings(before: ApplyWarnings | undefined, after: ApplyWarnings): ApplyWarnings {
  if (!before || !hasWarnings(before)) return after
  const seenKeys = new Set(before.rows.map((r) => r.key))
  const beforeTotals = new Map<string, number>()
  for (const r of before.rows) beforeTotals.set(r.docKey, (beforeTotals.get(r.docKey) ?? 0) + 1)
  for (const o of before.omitted) beforeTotals.set(o.docKey, o.total)
  const rows = after.rows.filter((r) => !seenKeys.has(r.key))
  const newDocs = new Set(rows.map((r) => r.docKey))
  const omitted = after.omitted.filter((o) => newDocs.has(o.docKey) || o.total > (beforeTotals.get(o.docKey) ?? 0))
  if (rows.length === 0 && omitted.length === 0) return NO_WARNINGS
  return { rows, omitted }
}

function namedList(resources: string[]): string {
  if (resources.length <= MAX_NAMED_RESOURCES) {
    if (resources.length === 1) return resources[0]
    return `${resources.slice(0, -1).join(', ')} and ${resources[resources.length - 1]}`
  }
  const rest = resources.length - (MAX_NAMED_RESOURCES - 1)
  return `${resources.slice(0, MAX_NAMED_RESOURCES - 1).join(', ')} and ${rest} more`
}

/** "3 more warnings not shown" / "1 more warning not shown" */
export function moreWarningsText(count: number): string {
  return `${count} more ${count === 1 ? 'warning' : 'warnings'} not shown`
}

/**
 * Display lines: one per distinct text, in the order first drawn, with the
 * resources that drew it; then one line per document with warnings left out.
 */
export function groupWarnings(w: ApplyWarnings): string[] {
  const byText = new Map<string, string[]>()
  for (const row of w.rows) {
    const resources = byText.get(row.text)
    if (!resources) byText.set(row.text, [row.resource])
    else if (!resources.includes(row.resource)) resources.push(row.resource)
  }
  const lines = [...byText].map(([text, resources]) => `${namedList(resources)}: ${text}`)
  for (const o of w.omitted) lines.push(`${o.resource}: ${moreWarningsText(o.count)}`)
  return lines
}

/** The lines of a confirmation's warning block; none → undefined */
export function confirmWarningLines(w: ApplyWarnings): string[] | undefined {
  return hasWarnings(w) ? groupWarnings(w) : undefined
}
