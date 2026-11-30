/**
 * remoteClusterStatus.test.ts — the one projection of a remote cluster's list
 * record. Table-driven: a new reason, status or field from scout (like
 * tunnelReplicas) is a new row here and one entry in lib/remoteClusterStatus.ts.
 * Without an extension the neutral words stand; with one, its words reach the
 * projection and the hints.
 */
import { describe, it, expect } from 'vitest'
import {
  remoteClusterMayJoinLate, remoteClusterState, remoteClusterWords, remoteHealthReasonLabel,
} from '@/lib/remoteClusterStatus'
import type { TunnelReplicas, ClusterPhase, ClusterStatus, ClusterStatusReason } from '@/services/adapters/types'
import { useExtension } from '@/test/extension'

interface Row {
  phase: ClusterPhase
  status: ClusterStatus
  reason?: ClusterStatusReason
  tunnelReplicas?: TunnelReplicas
  health: string
  summary: string
  tone: string
  ready: boolean
}

const rows: Row[] = [
  { phase: 'CLUSTER_PHASE_ACTIVE', status: 'CLUSTER_STATUS_HEALTHY', health: 'healthy', summary: 'Healthy', tone: 'success', ready: true },
  {
    phase: 'CLUSTER_PHASE_ACTIVE', status: 'CLUSTER_STATUS_DEGRADED', reason: 'CLUSTER_STATUS_REASON_TUNNEL_UNAVAILABLE',
    health: 'degraded', summary: 'Degraded · connection unavailable', tone: 'warning', ready: false,
  },
  {
    phase: 'CLUSTER_PHASE_ACTIVE', status: 'CLUSTER_STATUS_UNHEALTHY', reason: 'CLUSTER_STATUS_REASON_ACCESS_REVOKED',
    health: 'unhealthy', summary: 'Unhealthy · access revoked', tone: 'danger', ready: false,
  },
  // A failing status without a known reason still reads as the status alone.
  { phase: 'CLUSTER_PHASE_ACTIVE', status: 'CLUSTER_STATUS_DEGRADED', health: 'degraded', summary: 'Degraded', tone: 'warning', ready: false },
  { phase: 'CLUSTER_PHASE_ACTIVE', status: 'CLUSTER_STATUS_UNKNOWN', health: 'unknown', summary: 'Unknown', tone: 'neutral', ready: false },
  // Outside ACTIVE the phase is the state; health is not projected.
  { phase: 'CLUSTER_PHASE_PENDING', status: 'CLUSTER_STATUS_UNKNOWN', health: 'inactive', summary: 'Pending', tone: 'neutral', ready: false },
  { phase: 'CLUSTER_PHASE_REVOKED', status: 'CLUSTER_STATUS_UNKNOWN', health: 'inactive', summary: 'Revoked', tone: 'neutral', ready: false },
  { phase: 'CLUSTER_PHASE_ERROR', status: 'CLUSTER_STATUS_UNKNOWN', health: 'inactive', summary: 'Error', tone: 'danger', ready: false },
  // Even a stray HEALTHY outside ACTIVE is not READY.
  { phase: 'CLUSTER_PHASE_PENDING', status: 'CLUSTER_STATUS_HEALTHY', health: 'inactive', summary: 'Pending', tone: 'neutral', ready: false },
  // No phase: the status is still the server's verdict, but never READY.
  { phase: 'CLUSTER_PHASE_UNSPECIFIED', status: 'CLUSTER_STATUS_HEALTHY', health: 'healthy', summary: 'Healthy', tone: 'success', ready: false },
  // A partial loss of serving replicas is a note, not a status — still
  // READY and green, because requests go to a replica that holds the connection.
  {
    phase: 'CLUSTER_PHASE_ACTIVE', status: 'CLUSTER_STATUS_HEALTHY', tunnelReplicas: { expected: 3, connected: 2 },
    health: 'healthy', summary: 'Healthy · 2/3 replicas', tone: 'success', ready: true,
  },
  {
    phase: 'CLUSTER_PHASE_ACTIVE', status: 'CLUSTER_STATUS_DEGRADED', reason: 'CLUSTER_STATUS_REASON_TUNNEL_UNAVAILABLE', tunnelReplicas: { expected: 3, connected: 0 },
    health: 'degraded', summary: 'Degraded · connection unavailable · 0/3 replicas', tone: 'warning', ready: false,
  },
  // On every replica, or counts unknown: nothing to say.
  { phase: 'CLUSTER_PHASE_ACTIVE', status: 'CLUSTER_STATUS_HEALTHY', tunnelReplicas: { expected: 3, connected: 3 }, health: 'healthy', summary: 'Healthy', tone: 'success', ready: true },
  { phase: 'CLUSTER_PHASE_ACTIVE', status: 'CLUSTER_STATUS_HEALTHY', tunnelReplicas: { expected: 0, connected: 0 }, health: 'healthy', summary: 'Healthy', tone: 'success', ready: true },
  // Outside ACTIVE the counts are not shown (scout does not send them there).
  { phase: 'CLUSTER_PHASE_REVOKED', status: 'CLUSTER_STATUS_UNKNOWN', tunnelReplicas: { expected: 3, connected: 1 }, health: 'inactive', summary: 'Revoked', tone: 'neutral', ready: false },
]

const remoteReasons: ClusterStatusReason[] = [
  'CLUSTER_STATUS_REASON_TUNNEL_UNAVAILABLE', 'CLUSTER_STATUS_REASON_GATEWAY_UNAVAILABLE',
  'CLUSTER_STATUS_REASON_API_UNAVAILABLE', 'CLUSTER_STATUS_REASON_AUTH_REJECTED',
  'CLUSTER_STATUS_REASON_RBAC_MISSING', 'CLUSTER_STATUS_REASON_ACCESS_REVOKED',
  'CLUSTER_STATUS_REASON_ACCESS_UNAVAILABLE',
]

describe('remoteClusterState without an extension', () => {
  it.each(rows)('$phase + $status + $reason → $summary', (row) => {
    const state = remoteClusterState({ phase: row.phase, status: row.status, reason: row.reason, tunnelReplicas: row.tunnelReplicas })
    expect(state.health).toBe(row.health)
    expect(state.summary).toBe(row.summary)
    expect(state.tone).toBe(row.tone)
    expect(state.ready).toBe(row.ready)
  })

  it('ignores a reason on a healthy or unknown record', () => {
    const state = remoteClusterState({
      phase: 'CLUSTER_PHASE_ACTIVE', status: 'CLUSTER_STATUS_HEALTHY', reason: 'CLUSTER_STATUS_REASON_TUNNEL_UNAVAILABLE',
    })
    expect(state.reasonLabel).toBeUndefined()
    expect(state.summary).toBe('Healthy')
  })

  it('treats an absent phase as unspecified', () => {
    expect(remoteClusterState({ status: 'CLUSTER_STATUS_DEGRADED' }).phase).toBe('unspecified')
  })

  it('labels every remote health reason and nothing else', () => {
    for (const reason of remoteReasons) expect(remoteHealthReasonLabel(reason)).toBeTruthy()
    expect(remoteHealthReasonLabel('CLUSTER_STATUS_REASON_NEEDS_AUTH')).toBeUndefined()
    expect(remoteHealthReasonLabel('CLUSTER_STATUS_REASON_UNSPECIFIED')).toBeUndefined()
    expect(remoteHealthReasonLabel(undefined)).toBeUndefined()
  })

  it('has neutral words and lets no id join late', () => {
    const words = remoteClusterWords()
    expect(words.connectedLabel).toBe('Remote cluster')
    expect(words.phaseHint('revoked')).toBe('Access to this cluster was revoked.')
    expect(words.degradedHint).toContain('Scout keeps checking the cluster')
    expect(words.replicasHint).toContain('server replicas')
    expect(remoteClusterMayJoinLate('remote-x')).toBe(false)
  })
})

describe('remoteClusterState with an extension\'s words', () => {
  useExtension({
    remoteClusters: {
      connectedLabel: 'Ext-connected',
      reasonLabels: { CLUSTER_STATUS_REASON_TUNNEL_UNAVAILABLE: 'ext link down' },
      phaseHints: { revoked: 'Ext revoked hint' },
      degradedHint: 'Ext degraded hint',
      replicasHint: 'Ext replicas hint',
      replicasNote: (connected, expected) => `${connected} of ${expected} ext replicas`,
      mayJoinLate: id => id.startsWith('ext-'),
    },
  })

  it('uses the extension\'s reason labels and replicas note, neutral ones for the rest', () => {
    expect(remoteClusterState({
      phase: 'CLUSTER_PHASE_ACTIVE', status: 'CLUSTER_STATUS_DEGRADED', reason: 'CLUSTER_STATUS_REASON_TUNNEL_UNAVAILABLE',
      tunnelReplicas: { expected: 3, connected: 1 },
    }).summary).toBe('Degraded · ext link down · 1 of 3 ext replicas')
    expect(remoteHealthReasonLabel('CLUSTER_STATUS_REASON_ACCESS_REVOKED')).toBe('access revoked')
  })

  it('uses the extension\'s hints and answers mayJoinLate', () => {
    const words = remoteClusterWords()
    expect(words.connectedLabel).toBe('Ext-connected')
    expect(words.phaseHint('revoked')).toBe('Ext revoked hint')
    expect(words.phaseHint('pending')).toContain('waiting for its connection')
    expect(words.degradedHint).toBe('Ext degraded hint')
    expect(words.replicasHint).toBe('Ext replicas hint')
    expect(remoteClusterMayJoinLate('ext-1')).toBe(true)
    expect(remoteClusterMayJoinLate('prod')).toBe(false)
  })
})
