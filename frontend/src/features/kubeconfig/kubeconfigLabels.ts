/**
 * kubeconfigLabels.ts — the words the kubeconfig page uses for what the model
 * says in codes: how a user signs in, how a cluster's TLS is checked, how an
 * exec plugin behaves, and the app's state of a context (from the live
 * cluster catalog, read with the same predicates as the cluster switcher).
 */
import type { backend } from '../../../wailsjs/go/models'
import type { ClusterInfo } from '@/services/adapters/types'
import { isHealthyStatus, isNeedsAuth } from '@/lib/clusterDisplay'

export type Severity = 'error' | 'warning' | 'info'
export type Tone = 'success' | 'danger' | 'neutral'

/**
 * A row's part in what is lit: the selected row, a row the selection links
 * to, a row the hover links to, a row neither does while one is active, or
 * nothing active at all. The selection stays lit while hovering elsewhere.
 */
export type RowTone = 'selected' | 'related' | 'hovered' | 'dimmed' | 'none'

/** The tone of row id given the selected rows and the selection's and the hover's lit sets. */
export function rowTone(id: string, selection: ReadonlySet<string>, selected: Set<string> | null, hovered: Set<string> | null): RowTone {
  if (selection.has(id)) return 'selected'
  if (selected?.has(id)) return 'related'
  if (hovered?.has(id)) return 'hovered'
  return selected || hovered ? 'dimmed' : 'none'
}

/** The last element of a command's path, whatever its separator. */
export function commandName(command: string): string {
  return command.slice(Math.max(command.lastIndexOf('/'), command.lastIndexOf('\\')) + 1)
}

/** One line on how a user signs in. */
export function authSummary(user: backend.KubeconfigViewUser): string {
  switch (user.auth) {
    case 'exec':
      return `exec · ${commandName(user.exec?.command ?? '')}`
    case 'auth-provider':
      return `auth-provider · ${user.authProvider?.name ?? ''}`
    case 'token':
      return user.token?.jwt ? 'token (JWT)' : 'token'
    case 'token-file':
      return 'token file'
    case 'client-certificate':
      return user.certificate?.commonName ? `client certificate · ${user.certificate.commonName}` : 'client certificate'
    case 'basic':
      return 'basic auth'
    default:
      return 'no credentials'
  }
}

const TLS_LABELS: Record<string, string> = {
  'ca-data': 'Certificate authority in the file',
  'ca-file': 'Certificate authority file',
  system: "System's trusted authorities",
  insecure: 'Not verified (insecure-skip-tls-verify)',
}

export function tlsLabel(tls: string): string {
  return TLS_LABELS[tls] ?? tls
}

const INTERACTION_LABELS: Record<string, string> = {
  silent: 'Signs in without asking',
  interactive: 'Prompts or opens a browser',
  unknown: 'May prompt or open a browser',
}

export function interactionLabel(interaction: string): string {
  return INTERACTION_LABELS[interaction] ?? interaction
}

/** The host of a server URL, or the URL itself when it does not parse. */
export function serverHost(server: string): string {
  try {
    return new URL(server).host || server
  } catch {
    return server
  }
}

export interface ContextState {
  label: string
  tone: Tone
}

/**
 * The app's state of a context in effect. A context Scout leaves out (no
 * cluster, or one no file defines) is never in the catalog; any other missing
 * from it is still being checked — Scout lists a cluster after its first check.
 */
export function contextState(cluster: ClusterInfo | undefined, leftOut: boolean): ContextState {
  if (!cluster) {
    return leftOut ? { label: 'Not shown in VorPilot', tone: 'neutral' } : { label: 'Checking…', tone: 'neutral' }
  }
  if (isHealthyStatus(cluster.status)) return { label: 'Connected', tone: 'success' }
  if (isNeedsAuth(cluster) || cluster.status === 'CLUSTER_STATUS_UNVERIFIED') return { label: 'Sign-in needed', tone: 'neutral' }
  if (cluster.status === 'CLUSTER_STATUS_UNHEALTHY') return { label: 'Unreachable', tone: 'danger' }
  return { label: 'Not checked yet', tone: 'neutral' }
}

/** Problem codes of a context Scout leaves out of the app. */
export const LEFT_OUT_CODES = new Set(['context-no-cluster', 'context-missing-cluster'])

const SEVERITY_RANK: Record<Severity, number> = { error: 0, warning: 1, info: 2 }

/** The worst severity of each entity's problems. */
export function worstSeverities(problems: readonly backend.KubeconfigViewProblem[]): Map<string, Severity> {
  const worst = new Map<string, Severity>()
  for (const problem of problems) {
    if (!problem.entityId) continue
    const severity = problem.severity as Severity
    const current = worst.get(problem.entityId)
    if (current === undefined || SEVERITY_RANK[severity] < SEVERITY_RANK[current]) worst.set(problem.entityId, severity)
  }
  return worst
}

/** Counts of problems by severity. */
export function severityCounts(problems: readonly backend.KubeconfigViewProblem[]): Record<Severity, number> {
  const counts: Record<Severity, number> = { error: 0, warning: 0, info: 0 }
  for (const problem of problems) counts[problem.severity as Severity]++
  return counts
}
