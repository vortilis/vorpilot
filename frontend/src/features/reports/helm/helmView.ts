/**
 * helmView.ts — pure helpers of the Helm releases report and release page:
 * the tone of a Helm status, which revisions need a failure explanation, the
 * revision a stuck release goes back to, the values parse and the subchart
 * keys a parent-only upgrade refuses, the version a chart upgrade starts on,
 * a missing permission as text, the table filter, the statuses the status
 * filter offers, the resources grouped by subchart, the objects an
 * install preview lists, a chart search's results grouped by origin, and the
 * source a chart from Artifact Hub amounts to in a helm command. No Vue, no
 * client: unit-tested directly.
 */
import { parse as parseYaml } from 'yaml'
import type { HelmSourceRef } from '@/lib/helmEquivalent'
import type {
  HelmChartSearchResult, HelmChartSourceVersions, HelmHook, HelmPermissionGap, HelmReleaseSummary, HelmResource, HelmSubchart,
} from '@/services/adapters/types-helm'

export type HelmStatusTone = 'ok' | 'progress' | 'error' | 'muted'

/** The tone a Helm status is shown in. */
export function helmStatusTone(status: string): HelmStatusTone {
  if (status === 'deployed') return 'ok'
  if (status === 'failed') return 'error'
  if (status.startsWith('pending-') || status === 'uninstalling') return 'progress'
  return 'muted' // superseded, uninstalled, unknown
}

/** A revision whose operation failed or has not finished: it gets a Failure tab. */
export function needsFailureReason(status: string): boolean {
  return status === 'failed' || status.startsWith('pending-')
}

/** A release stuck mid-operation (a crashed client or server left it pending). */
export function isPending(status: string): boolean {
  return status.startsWith('pending-')
}

/**
 * The size of an upgrade dialog on its preview step: most of the window, as a
 * column whose diff takes the height left (the dialog is a grid otherwise);
 * a short window scrolls it rather than crushing the diff.
 */
export const PREVIEW_SIZE = 'flex flex-col w-[80vw] max-w-[80vw] h-[80vh] overflow-y-auto'

/** A missing permission as a line: "patch deployments.apps in apps". */
export function permissionGapText(gap: HelmPermissionGap): string {
  const resource = gap.group ? `${gap.resource}.${gap.group}` : gap.resource
  return `${gap.verb} ${resource}${gap.namespace ? ` in ${gap.namespace}` : ' (cluster-wide)'}`
}

/**
 * The revision a stuck or failed release can go back to: the newest earlier
 * revision that was deployed (now superseded or deployed); 0 when none.
 * revisions come newest first.
 */
export function lastGoodRevision(revisions: HelmReleaseSummary[], latest: number): number {
  return revisions.find(r => r.revision < latest && (r.status === 'superseded' || r.status === 'deployed'))?.revision ?? 0
}

/** One object of a rendered manifest, as an install preview lists it. */
export interface ManifestObjectRef {
  kind: string
  name: string
  /** '' when the template leaves it out (the release's, for a namespaced kind). */
  namespace: string
}

/** The objects of a rendered manifest, in its order; documents that do not parse are skipped. */
export function manifestObjects(manifest: string): ManifestObjectRef[] {
  const out: ManifestObjectRef[] = []
  for (const doc of manifest.split(/^---\s*$/m)) {
    try {
      const parsed = parseYaml(doc) as { kind?: unknown; metadata?: { name?: unknown; namespace?: unknown } } | null
      if (parsed && typeof parsed.kind === 'string') {
        out.push({ kind: parsed.kind, name: String(parsed.metadata?.name ?? ''), namespace: String(parsed.metadata?.namespace ?? '') })
      }
    } catch {
      // A template's broken document shows in the manifest itself.
    }
  }
  return out
}

/** The results of one origin in a chart search: a source, or Artifact Hub. */
export interface ChartSearchGroup {
  /** The source's name, or ARTIFACT_HUB_GROUP. */
  key: string
  artifactHub: boolean
  results: HelmChartSearchResult[]
}

/** The group key of the charts Artifact Hub lists (no source has an empty name). */
export const ARTIFACT_HUB_GROUP = ''

/**
 * A search's results grouped by where they come from: the sources by name,
 * then Artifact Hub; each group keeps the search's ranking.
 */
export function groupSearchResults(results: HelmChartSearchResult[]): ChartSearchGroup[] {
  const groups = new Map<string, ChartSearchGroup>()
  for (const r of results) {
    const key = r.source || ARTIFACT_HUB_GROUP
    let group = groups.get(key)
    if (!group) {
      group = { key, artifactHub: !r.source, results: [] }
      groups.set(key, group)
    }
    group.results.push(r)
  }
  return [...groups.values()].sort((a, b) => Number(a.artifactHub) - Number(b.artifactHub) || a.key.localeCompare(b.key))
}

/**
 * The source a chart from Artifact Hub amounts to in a helm command: the
 * registry repository when the catalog names an oci:// archive
 * ("oci://reg/path/chart:tag" → "oci://reg/path"), else the catalog's
 * repository under its name (helm repo add); null when neither is known.
 */
export function artifactHubSourceRef(repository: string, repositoryUrl: string, contentUrl: string): HelmSourceRef | null {
  if (contentUrl.startsWith('oci://')) {
    const slash = contentUrl.lastIndexOf('/')
    if (slash > 'oci://'.length) return { name: repository, kind: 'oci', url: contentUrl.slice(0, slash) }
  }
  if (repositoryUrl.startsWith('oci://')) return { name: repository, kind: 'oci', url: repositoryUrl }
  if (repositoryUrl) return { name: repository, kind: 'http', url: repositoryUrl }
  return null
}

/** Parsed user values: a mapping, or an error to show (empty text = no values). */
export function parseValuesYaml(text: string): { values: Record<string, unknown> } | { error: string } {
  try {
    const parsed: unknown = parseYaml(text)
    if (parsed === null || parsed === undefined) return { values: {} }
    if (typeof parsed !== 'object' || Array.isArray(parsed)) return { error: 'Values must be a YAML mapping.' }
    return { values: parsed as Record<string, unknown> }
  } catch (err) {
    return { error: `Not valid YAML: ${(err as Error).message}` }
  }
}

function valueAt(values: Record<string, unknown>, path: string): unknown {
  let current: unknown = values
  for (const step of path.split('.')) {
    if (!current || typeof current !== 'object' || Array.isArray(current)) return undefined
    current = (current as Record<string, unknown>)[step]
  }
  return current
}

function same(a: unknown, b: unknown): boolean {
  return JSON.stringify(a ?? null) === JSON.stringify(b ?? null)
}

/**
 * The subchart keys and condition paths whose values differ — the client's
 * copy of Scout's check (core/helm/values_guard.go), which refuses them too:
 * a parent-only upgrade cannot change a subchart.
 */
export function subchartValueChanges(subcharts: HelmSubchart[], previous: Record<string, unknown>, next: Record<string, unknown>): string[] {
  const keys = new Set(subcharts.map(sub => sub.valuesKey || sub.name))
  const changed = new Set<string>()
  for (const key of keys) if (!same(previous[key], next[key])) changed.add(key)
  for (const sub of subcharts) {
    const paths = [...sub.condition.split(','), ...(sub.tags ?? []).map(tag => `tags.${tag.trim()}`)]
    for (const raw of paths) {
      const path = raw.trim()
      if (!path || path === 'tags.' || keys.has(path.split('.')[0])) continue
      if (!same(valueAt(previous, path), valueAt(next, path))) changed.add(path)
    }
  }
  return [...changed].sort()
}

/**
 * The source and version a chart upgrade starts on: the one asked for when a
 * source holds it, else the newest version above the installed one in the
 * first source that has one, else the first source's newest. holders list
 * versions newest first; empty strings when nothing is held.
 */
export function defaultChartVersion(
  holders: HelmChartSourceVersions[], wanted?: { source: string; version: string },
): { source: string; version: string } {
  const asked = wanted && holders.find(h => h.source === wanted.source)?.versions.some(v => v.version === wanted.version)
  if (wanted && asked) return { source: wanted.source, version: wanted.version }
  for (const holder of holders) {
    const newer = holder.versions.find(v => v.newer)
    if (newer) return { source: holder.source, version: newer.version }
  }
  const first = holders[0]
  return { source: first?.source ?? '', version: first?.versions[0]?.version ?? '' }
}

/** A hook whose last run failed: worth showing even on a deployed revision. */
export function hookFailed(hook: HelmHook): boolean {
  return hook.lastRun.phase === 'Failed'
}

/** The table's own filter; the namespace is the report's route, narrowed by Scout. */
export interface HelmFilter {
  search: string
  status: string // '' = all
}

/** The rows the table shows under filter; search matches name, chart and namespace. */
export function filterReleases(rows: HelmReleaseSummary[], filter: HelmFilter): HelmReleaseSummary[] {
  const term = filter.search.trim().toLowerCase()
  return rows.filter(row =>
    (!filter.status || row.status === filter.status) &&
    (!term ||
      row.name.toLowerCase().includes(term) ||
      row.chart.toLowerCase().includes(term) ||
      row.namespace.toLowerCase().includes(term)),
  )
}

/** The distinct statuses of rows, sorted, for the status filter's options. */
export function distinctStatuses(rows: HelmReleaseSummary[]): string[] {
  return [...new Set(rows.map(row => row.status))].filter(Boolean).sort()
}

export interface ResourceGroup {
  /** '' for the chart itself */
  subchart: string
  resources: HelmResource[]
}

/** The manifest's resources grouped by subchart, the chart's own first. */
export function groupBySubchart(resources: HelmResource[]): ResourceGroup[] {
  const groups = new Map<string, HelmResource[]>()
  for (const resource of resources) {
    const list = groups.get(resource.subchart) ?? []
    list.push(resource)
    groups.set(resource.subchart, list)
  }
  return [...groups.entries()]
    .sort(([a], [b]) => (a === '' ? -1 : b === '' ? 1 : a.localeCompare(b)))
    .map(([subchart, list]) => ({ subchart, resources: list }))
}

/** A short "3m", "2h", "5d" age of an ISO time; '' for none. */
export function shortAge(iso: string, now: number = Date.now()): string {
  if (!iso) return ''
  const seconds = Math.max(0, Math.floor((now - new Date(iso).getTime()) / 1000))
  if (seconds < 60) return `${seconds}s`
  if (seconds < 3600) return `${Math.floor(seconds / 60)}m`
  if (seconds < 86400) return `${Math.floor(seconds / 3600)}h`
  return `${Math.floor(seconds / 86400)}d`
}

/** "12m 5s" of a duration in seconds. */
export function durationText(seconds: number): string {
  if (seconds < 60) return `${seconds}s`
  const minutes = Math.floor(seconds / 60)
  if (minutes < 60) return `${minutes}m ${seconds % 60}s`
  const hours = Math.floor(minutes / 60)
  return `${hours}h ${minutes % 60}m`
}
