/**
 * remoteClusterStatus.ts — the one projection of a remote cluster's list
 * record (CLUSTER_PROVIDER_REMOTE: a cluster an extension serves outside the
 * kubeconfig) into what the UI shows. The cluster switcher chip, the working
 * views (table footers, Cluster Dashboard, exec, port-forward) and an
 * extension's own pages all read this function, so they cannot disagree.
 *
 * Inputs are the record's own fields only — `phase`, `status`, `reason`,
 * `tunnelReplicas` — never the text of an error: a remote cluster's health is
 * the server's check of its connection with the cluster's own credential, and
 * a user's failed request says nothing about it.
 *
 * Phase and health are separate axes. Outside ACTIVE scout always publishes
 * UNKNOWN without a reason, so health is then `inactive` and the phase names
 * the cause. READY is ACTIVE + HEALTHY.
 *
 * A partial loss of serving replicas comes as its own field, `tunnelReplicas`,
 * not as a status: requests go to a replica that holds the connection, so a
 * cluster connected to some replicas still serves. It adds a note to the
 * summary ("Healthy · 2/3 replicas") and leaves the tone.
 *
 * The WORDS are the extension's (extensions/types.ts RemoteClusters): the
 * reason labels, the replicas note, the hints and how a cluster is connected.
 * Without an extension the neutral texts below stand in. They are read on
 * every call, as lib/signOut.ts reads beforeSignOut. Extending the contract
 * means one row in a table below, one case in remoteClusterStatus.test.ts and
 * the extension's words.
 */
import { extension } from '@/extensions/registry'
import type { ClusterInfo, ClusterPhase, ClusterStatus, ClusterStatusReason } from '@/services/adapters/types'

export type RemotePhase = 'pending' | 'active' | 'revoked' | 'error' | 'unspecified'
export type RemoteHealth = 'healthy' | 'degraded' | 'unhealthy' | 'unknown' | 'inactive'
/** Colour family of a state; surfaces map it to their own classes. */
export type RemoteTone = 'success' | 'warning' | 'danger' | 'neutral'

export interface RemoteClusterState {
  phase: RemotePhase
  phaseLabel: string
  health: RemoteHealth
  healthLabel: string
  /** Short reason of a failing check; only for degraded / unhealthy. */
  reasonLabel?: string
  /**
   * The replicas note while an ACTIVE cluster holds a connection on only some
   * of the replicas it should; absent when on all or unknown.
   */
  replicasLabel?: string
  /** One line for chips and footers: "Degraded · connection unavailable". */
  summary: string
  tone: RemoteTone
  /** ACTIVE + HEALTHY. */
  ready: boolean
}

const PHASES: Record<ClusterPhase, { phase: RemotePhase; label: string; tone: RemoteTone }> = {
  CLUSTER_PHASE_PENDING: { phase: 'pending', label: 'Pending', tone: 'neutral' },
  CLUSTER_PHASE_ACTIVE: { phase: 'active', label: 'Active', tone: 'success' },
  CLUSTER_PHASE_REVOKED: { phase: 'revoked', label: 'Revoked', tone: 'neutral' },
  CLUSTER_PHASE_ERROR: { phase: 'error', label: 'Error', tone: 'danger' },
  // A record without a phase (placeholder events, an older scout): its status
  // is still the server's verdict, so health is projected from it.
  CLUSTER_PHASE_UNSPECIFIED: { phase: 'unspecified', label: 'Unknown', tone: 'neutral' },
}

const HEALTH: Record<ClusterStatus, { health: RemoteHealth; label: string; tone: RemoteTone }> = {
  CLUSTER_STATUS_HEALTHY: { health: 'healthy', label: 'Healthy', tone: 'success' },
  CLUSTER_STATUS_DEGRADED: { health: 'degraded', label: 'Degraded', tone: 'warning' },
  CLUSTER_STATUS_UNHEALTHY: { health: 'unhealthy', label: 'Unhealthy', tone: 'danger' },
  CLUSTER_STATUS_UNKNOWN: { health: 'unknown', label: 'Unknown', tone: 'neutral' },
  // Desktop exec-auth state; scout never gives it to a remote cluster.
  CLUSTER_STATUS_UNVERIFIED: { health: 'unknown', label: 'Unknown', tone: 'neutral' },
}

/** Reason labels without an extension. */
const NEUTRAL_REASON_LABELS: Partial<Record<ClusterStatusReason, string>> = {
  CLUSTER_STATUS_REASON_TUNNEL_UNAVAILABLE: 'connection unavailable',
  CLUSTER_STATUS_REASON_GATEWAY_UNAVAILABLE: 'serving replica unreachable',
  CLUSTER_STATUS_REASON_API_UNAVAILABLE: 'Kubernetes API unavailable',
  CLUSTER_STATUS_REASON_AUTH_REJECTED: 'credential rejected',
  CLUSTER_STATUS_REASON_RBAC_MISSING: 'cannot act as users',
  CLUSTER_STATUS_REASON_ACCESS_REVOKED: 'access revoked',
  CLUSTER_STATUS_REASON_ACCESS_UNAVAILABLE: 'access credential unavailable',
}

/** Hints of an inactive registration's chip without an extension. */
const NEUTRAL_PHASE_HINTS: Record<'pending' | 'revoked' | 'error', string> = {
  pending: 'Registered; waiting for its connection to be verified. Click to open.',
  revoked: 'Access to this cluster was revoked.',
  error: 'The cluster\'s registration is in an error state.',
}

/** The words for remote clusters: the extension's, or the neutral ones. */
export interface RemoteClusterWords {
  connectedLabel: string
  phaseHint(phase: 'pending' | 'revoked' | 'error'): string
  degradedHint: string
  replicasHint: string
}

/** The words in force now (read on every call). */
export function remoteClusterWords(): RemoteClusterWords {
  const words = extension().remoteClusters
  return {
    connectedLabel: words?.connectedLabel ?? 'Remote cluster',
    phaseHint: phase => words?.phaseHints?.[phase] ?? NEUTRAL_PHASE_HINTS[phase],
    degradedHint: words?.degradedHint ?? 'Scout keeps checking the cluster. Click to open.',
    replicasHint: words?.replicasHint
      ?? 'The connection is missing on some server replicas. Requests go through the others. Click to open.',
  }
}

/**
 * Whether a cluster id the live list does not hold may still join it later
 * (the extension's answer); false without an extension.
 */
export function remoteClusterMayJoinLate(clusterId: string): boolean {
  return extension().remoteClusters?.mayJoinLate?.(clusterId) ?? false
}

/** Short English label of a remote cluster's health reason, if it is one. */
export function remoteHealthReasonLabel(reason: ClusterStatusReason | undefined): string | undefined {
  if (!reason) return undefined
  return extension().remoteClusters?.reasonLabels?.[reason] ?? NEUTRAL_REASON_LABELS[reason]
}

/**
 * Text of a working view (table footer, Cluster Dashboard, exec, port-forward)
 * while its remote cluster is DEGRADED. Nothing is closed in that state
 * (by design), so the text says data may lag, not that it stopped.
 */
export function degradedConnectionText(summary: string | undefined): string {
  return `${summary ?? 'Degraded'} — data may lag; open sessions stay open`
}

/** Health, label and tone of a list status (unknown for anything unexpected). */
export function remoteHealthOf(status: ClusterStatus): { health: RemoteHealth; label: string; tone: RemoteTone } {
  return HEALTH[status] ?? HEALTH.CLUSTER_STATUS_UNKNOWN
}

/** The note of a partial loss; scout sends the counts for ACTIVE clusters only. */
function replicasLabel(replicas: ClusterInfo['tunnelReplicas']): string | undefined {
  if (!replicas || replicas.expected <= 0 || replicas.connected >= replicas.expected) return undefined
  return extension().remoteClusters?.replicasNote?.(replicas.connected, replicas.expected)
    ?? `${replicas.connected}/${replicas.expected} replicas`
}

export function remoteClusterState(c: Pick<ClusterInfo, 'phase' | 'status' | 'reason' | 'tunnelReplicas'>): RemoteClusterState {
  const phase = PHASES[c.phase ?? 'CLUSTER_PHASE_UNSPECIFIED'] ?? PHASES.CLUSTER_PHASE_UNSPECIFIED
  if (phase.phase === 'pending' || phase.phase === 'revoked' || phase.phase === 'error') {
    return {
      phase: phase.phase, phaseLabel: phase.label,
      health: 'inactive', healthLabel: '—',
      summary: phase.label, tone: phase.tone, ready: false,
    }
  }
  const health = HEALTH[c.status] ?? HEALTH.CLUSTER_STATUS_UNKNOWN
  const failing = health.health === 'degraded' || health.health === 'unhealthy'
  const reasonLabel = failing ? remoteHealthReasonLabel(c.reason) : undefined
  const replicas = phase.phase === 'active' ? replicasLabel(c.tunnelReplicas) : undefined
  return {
    phase: phase.phase, phaseLabel: phase.label,
    health: health.health, healthLabel: health.label, reasonLabel, replicasLabel: replicas,
    summary: [health.label, reasonLabel, replicas].filter(Boolean).join(' · '),
    tone: health.tone,
    ready: phase.phase === 'active' && health.health === 'healthy',
  }
}
