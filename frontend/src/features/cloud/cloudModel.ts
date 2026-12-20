/**
 * cloudModel.ts — the add-from-cloud wizard's rules as pure functions: the
 * class of a refusal from Go ("<class>: <sentence>"), a job's snapshot kept
 * current by its events, the progress of a discovery by identity and by
 * stage, the marks of a listed cluster (one the person ignores included),
 * and the time a listing may take.
 *
 * A job's events carry a sequence number and whole records of what changed:
 * an event not newer than the snapshot is dropped, a newer one replaces the
 * units and clusters it names, so applying one twice changes nothing.
 */
import { backend } from '../../../wailsjs/go/models'

/** The class and sentence of a refusal from Go; class '' for an unexpected error. */
export function parseCloudError(error: unknown): { code: string; message: string } {
  const text = error instanceof Error ? error.message : String(error)
  const match = /^([a-z-]+): (.*)$/s.exec(text)
  return match ? { code: match[1], message: match[2] } : { code: '', message: text }
}

/**
 * A job's event on "cloud:job:<id>" (Go's CloudJobEvent, which no binding
 * returns, so Wails generates no model of it): what changed since the last one.
 */
export interface CloudJobEvent {
  seq: number
  state: string
  units: backend.CloudJobUnit[] | null
  clusters: backend.CloudCluster[] | null
  result: backend.CloudWriteResult | null
  /** A sync's whole finding; none while it runs (a retry finds anew). */
  sync?: backend.CloudSyncDiff | null
  estimateMs: number
}

/** snapshot with event applied; the snapshot itself when the event is not newer. */
export function applyJobEvent(snapshot: backend.CloudJobSnapshot, event: CloudJobEvent): backend.CloudJobSnapshot {
  if (event.seq <= snapshot.seq) return snapshot
  const units = upsert(snapshot.units ?? [], event.units ?? [], u => u.id)
  const clusters = upsert(snapshot.clusters ?? [], event.clusters ?? [], c => c.key)
  return backend.CloudJobSnapshot.createFrom({
    ...snapshot,
    seq: event.seq,
    state: event.state,
    units,
    clusters,
    result: event.result ?? snapshot.result,
    sync: event.state === 'running' ? undefined : event.sync ?? snapshot.sync,
    estimateMs: event.estimateMs,
  })
}

/**
 * snapshot as it ends when Go no longer holds its job (it expired, or the
 * next job replaced it): one still running is over, its open units with it.
 */
export function endedSnapshot(snapshot: backend.CloudJobSnapshot): backend.CloudJobSnapshot {
  if (snapshot.state !== 'running') return snapshot
  return backend.CloudJobSnapshot.createFrom({
    ...snapshot,
    state: 'cancelled',
    estimateMs: 0,
    units: snapshot.units.map(u => (u.state === 'pending' || u.state === 'running'
      ? backend.CloudJobUnit.createFrom({ ...u, state: 'cancelled', class: 'cancelled', message: 'no longer held by the app' })
      : u)),
  })
}

/** snapshot with the clusters of keys marked as added by the wizard for their identity. */
export function withAdded(snapshot: backend.CloudJobSnapshot, keys: readonly string[]): backend.CloudJobSnapshot {
  const added = new Set(keys)
  if (!snapshot.clusters.some(c => added.has(c.key))) return snapshot
  return backend.CloudJobSnapshot.createFrom({
    ...snapshot,
    clusters: snapshot.clusters.map(c => (added.has(c.key) ? backend.CloudCluster.createFrom({ ...c, added: 'marker' }) : c)),
  })
}

/** snapshot with provider's cluster id marked ignored or not, whatever identity listed it. */
export function withIgnored(snapshot: backend.CloudJobSnapshot, provider: string, id: string, on: boolean): backend.CloudJobSnapshot {
  const matches = (c: backend.CloudCluster) => c.provider === provider && c.id === id && c.ignored !== on
  if (!snapshot.clusters.some(matches)) return snapshot
  return backend.CloudJobSnapshot.createFrom({
    ...snapshot,
    clusters: snapshot.clusters.map(c => (matches(c) ? backend.CloudCluster.createFrom({ ...c, ignored: on }) : c)),
  })
}

function upsert<T>(items: readonly T[], changed: readonly T[], key: (item: T) => string): T[] {
  if (changed.length === 0) return items as T[]
  const next = [...items]
  const at = new Map(next.map((item, i) => [key(item), i]))
  for (const item of changed) {
    const i = at.get(key(item))
    if (i === undefined) {
      at.set(key(item), next.length)
      next.push(item)
    } else {
      next[i] = item
    }
  }
  return next
}

/** An identity's part of a discovery. */
export interface IdentityProgress {
  identity: string
  /** Its sign-in check. */
  signIn?: backend.CloudJobUnit
  /** The list of all its scopes, when they were asked for. */
  scopeList?: backend.CloudJobUnit
  /** Its scopes' cluster lists: finished (any way) of all. */
  finished: number
  total: number
  running: number
  /** Scopes skipped quickly (the API off, an AWS region not enabled): not a failure. */
  apiDisabled: backend.CloudJobUnit[]
  /** Failed or cancelled units, the sign-in check and the list of scopes included; they can run again. */
  failures: backend.CloudJobUnit[]
  /** Units skipped because the sign-in check did not succeed. */
  skipped: number
}

const ENDED = new Set(['done', 'failed', 'skipped', 'cancelled'])
const RETRYABLE = new Set(['failed', 'cancelled'])

/**
 * A discovery's or a sync's progress by identity, in the order the units were
 * added. Only cluster lists count as its scopes; a sync's confirmations count
 * among its failures alone, and its list of a cloud's identities (no
 * identity) is no row (cloudIdentityLists).
 */
export function identityProgress(snapshot: backend.CloudJobSnapshot | null): IdentityProgress[] {
  const rows = new Map<string, IdentityProgress>()
  for (const unit of snapshot?.units ?? []) {
    if (unit.stage === 'identities') continue
    let row = rows.get(unit.identity)
    if (!row) {
      row = { identity: unit.identity, finished: 0, total: 0, running: 0, apiDisabled: [], failures: [], skipped: 0 }
      rows.set(unit.identity, row)
    }
    if (unit.stage === 'sign-in') {
      row.signIn = unit
    } else if (unit.stage === 'scopes') {
      row.scopeList = unit
    } else if (unit.stage === 'clusters') {
      row.total++
      if (ENDED.has(unit.state)) row.finished++
      if (unit.state === 'running') row.running++
      if (unit.state === 'skipped' && unit.class === 'api-disabled') row.apiDisabled.push(unit)
      else if (unit.state === 'skipped') row.skipped++
    }
    if (RETRYABLE.has(unit.state)) row.failures.push(unit)
  }
  return [...rows.values()]
}

/** A sync's lists of each cloud's identities, by cloud. */
export function cloudIdentityLists(snapshot: backend.CloudJobSnapshot | null): Map<string, backend.CloudJobUnit> {
  return new Map((snapshot?.units ?? []).filter(u => u.stage === 'identities').map(u => [u.provider, u]))
}

/** snapshot with only the units of provider: one cloud's part of a sync. */
export function providerPart(snapshot: backend.CloudJobSnapshot, provider: string): backend.CloudJobSnapshot {
  return backend.CloudJobSnapshot.createFrom({
    ...snapshot, units: snapshot.units.filter(u => u.provider === provider),
    clusters: snapshot.clusters.filter(c => c.provider === provider),
  })
}

/** A stage's units: ended of all. */
export interface StageProgress {
  stage: string
  ended: number
  total: number
}

/** A job's progress by stage, in the order the stages come. */
export function stageProgress(snapshot: backend.CloudJobSnapshot | null): StageProgress[] {
  const stages = new Map<string, StageProgress>()
  for (const unit of snapshot?.units ?? []) {
    const row = stages.get(unit.stage) ?? { stage: unit.stage, ended: 0, total: 0 }
    row.total++
    if (ENDED.has(unit.state)) row.ended++
    stages.set(unit.stage, row)
  }
  return [...stages.values()]
}

/** The units of a job that can run again. */
export function retryableUnits(snapshot: backend.CloudJobSnapshot | null): string[] {
  return (snapshot?.units ?? []).filter(u => RETRYABLE.has(u.state)).map(u => u.id)
}

/** "about 10 s left"; '' when unknown or done. */
export function formatEstimate(ms: number): string {
  if (ms <= 0) return ''
  const seconds = Math.max(1, Math.round(ms / 1000))
  if (seconds < 60) return `about ${seconds} s left`
  return `about ${Math.round(seconds / 60)} min left`
}

/** Listing time of one scope, from measurements: 24 projects in 10 s at three processes. */
const SECONDS_PER_SCOPE = 0.42

/** How long listing n scopes may take, as a phrase. */
export function listingTime(n: number): string {
  const seconds = Math.round(n * SECONDS_PER_SCOPE)
  return seconds < 60 ? `about ${Math.max(1, seconds)} s` : `about ${Math.round(seconds / 60)} min`
}

/** Scope counts above which the wizard asks before listing. */
export const CONFIRM_SCOPES = 100

/** Time after the last change of the write's choice before its preview is asked for. */
export const PREVIEW_DEBOUNCE_MS = 300

export type ClusterMark = 'ignored' | 'added' | 'same-address' | 'private' | 'not-ready' | 'newer-tool'

export const MARK_LABELS: Record<ClusterMark, string> = {
  'ignored': 'ignored',
  'added': 'already added',
  'same-address': 'same address as an existing entry',
  'private': 'private endpoint only',
  'not-ready': 'not ready',
  'newer-tool': 'needs a newer CLI',
}

/** A mark's words for a cluster: the CLI version it needs, when that is the mark. */
export function markLabel(cluster: backend.CloudCluster, mark: ClusterMark): string {
  return mark === 'newer-tool' && cluster.needsNewerTool ? `needs ${cluster.needsNewerTool}` : MARK_LABELS[mark]
}

/** What a listed cluster is marked with. */
export function clusterMarks(cluster: backend.CloudCluster): ClusterMark[] {
  const marks: ClusterMark[] = []
  if (cluster.ignored) marks.push('ignored')
  if (cluster.added === 'marker') marks.push('added')
  if (cluster.added === 'server') marks.push('same-address')
  if (cluster.privateOnly) marks.push('private')
  if (cluster.notReady) marks.push('not-ready')
  if (cluster.needsNewerTool) marks.push('newer-tool')
  return marks
}

/** Whether a listed cluster can be chosen: it is ready, and this machine's CLI can write its entry. */
export function selectable(cluster: backend.CloudCluster): boolean {
  return !cluster.notReady && !cluster.needsNewerTool
}

/**
 * Whether "choose all" takes a cluster: one the wizard added before for its
 * identity is left to a click of its own (written again, it replaces its
 * entries in their file, or adds one more in another), and so is one the
 * person ignores.
 */
export function chosenByAll(cluster: backend.CloudCluster): boolean {
  return selectable(cluster) && cluster.added !== 'marker' && !cluster.ignored
}

/** What a cloud calls itself, its identities and scopes. */
export interface ProviderTerms {
  label: string
  identity: string
  identities: string
  scope: string
  scopes: string
  /** The terminal command that gives the CLI an identity when it holds none ('' for none). */
  setUp: string
  /** What the CLI's configuration changes about every identity, said once ('' for nothing). */
  identityNote: string
  /** The title of the identities that sign in outside VorPilot, and the line each of them shows. */
  serviceGroup: string
  serviceNote: string
  /** What a scope typed by hand must look like. */
  scopeId: RegExp
  /** What a scope skipped quickly lacks ("{n} regions not enabled for the account"). */
  skippedScopes: string
  /** A cluster's usual state; any other is shown. */
  readyStatus: string
  /** The default name template, and the parts a template may use, in Go's spelling for this cloud. */
  nameTemplate: string
  templateParts: string[]
}

const TERMS: Record<string, ProviderTerms> = {
  aws: {
    label: 'AWS', identity: 'profile', identities: 'Profiles', scope: 'region', scopes: 'Regions',
    setUp: 'aws configure sso', identityNote: '',
    serviceGroup: 'Keys and roles', serviceNote: 'Signs in outside VorPilot: with keys, a role, a credential_process or aws login',
    // A region of any partition: us-east-1, us-gov-west-1, cn-north-1.
    scopeId: /^[a-z]{2,4}(-[a-z]+)+-[0-9]{1,2}$/,
    skippedScopes: 'not enabled for the account',
    readyStatus: 'ACTIVE',
    nameTemplate: '{provider}-{profile}-{region}-{name}',
    templateParts: ['{provider}', '{profile}', '{region}', '{name}', '{identity}'],
  },
  gcp: {
    label: 'Google Cloud', identity: 'account', identities: 'Accounts', scope: 'project', scopes: 'Projects',
    setUp: 'gcloud auth login',
    identityNote: 'The CLI\'s configuration properties, such as impersonation or a proxy, apply only while that configuration is the active one.',
    serviceGroup: 'Service accounts',
    serviceNote: 'Signs in with its key, outside VorPilot: gcloud auth activate-service-account --key-file=…',
    // A project id, the old domain-scoped ones too (example.com:project).
    scopeId: /^([a-z0-9][-a-z0-9.]*:)?[a-z][-a-z0-9]{4,28}[a-z0-9]$/,
    skippedScopes: 'without the Kubernetes API',
    readyStatus: 'RUNNING',
    nameTemplate: '{provider}-{project}-{region}-{name}',
    templateParts: ['{provider}', '{project}', '{region}', '{name}', '{identity}'],
  },
}

const GENERIC_TERMS: ProviderTerms = {
  label: 'Cloud', identity: 'identity', identities: 'Identities', scope: 'scope', scopes: 'Scopes', setUp: '', identityNote: '',
  serviceGroup: 'Signed in outside VorPilot', serviceNote: 'Signs in outside VorPilot',
  scopeId: /^[^\s-]\S*$/, skippedScopes: 'without the Kubernetes API', readyStatus: '',
  nameTemplate: '{provider}-{account}-{region}-{name}',
  templateParts: ['{provider}', '{account}', '{region}', '{name}', '{identity}'],
}

export function providerTerms(provider: string): ProviderTerms {
  return TERMS[provider] ?? GENERIC_TERMS
}

/** The labels of a job's stages; the list of scopes is named by the cloud (stageLabel). */
export const STAGE_LABELS: Record<string, string> = {
  'identities': 'Identity lists',
  'sign-in': 'Sign-in checks',
  'clusters': 'Cluster lists',
  'confirm': 'Confirmations',
  'credentials': 'Entries',
  'write': 'Write',
}

/** A stage's label in the cloud's terms: "Region lists" for AWS's list of scopes. */
export function stageLabel(stage: string, terms: ProviderTerms): string {
  if (stage === 'scopes') return `${terms.scope.charAt(0).toUpperCase()}${terms.scope.slice(1)} lists`
  return STAGE_LABELS[stage] ?? stage
}
