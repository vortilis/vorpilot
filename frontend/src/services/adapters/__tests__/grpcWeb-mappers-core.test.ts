/**
 * grpcWeb-mappers-core.test.ts — cluster mappers of the gRPC-Web transport
 *
 * Catalog fields: id / provider / phase ride both paths; a remote record (context = id =
 * the provider's key, name ≠ context) comes out equal to the JSON the Wails transport
 * delivers (pinned on the Go side by backend/clusters_test.go); UNSPECIFIED and
 * unknown provider → DIRECT, unknown phase → UNSPECIFIED, unknown status → UNKNOWN.
 *
 * Reason: locks Desktop⇄Server parity: the typed `reason` must ride BOTH the
 * snapshot (mapClusterInfo) and the stream (mapClusterInfoFromUpdate via
 * mapClusterUpdate) gRPC-Web paths. Also locks the auto-clear base: any
 * non-1 reason normalises to UNSPECIFIED so the gray surfaces clear on re-heal.
 *
 * Updates: locks which WatchClusters updates may reach the store at all. An
 * unknown Action, or a cluster Action without its cluster, maps to null (the
 * adapter then never calls back); defaulting either to an ADDED of an empty
 * record is what put a nameless tile in the cluster switcher. VALIDATION_PROGRESS
 * must arrive in the shape the Wails transport produces — full proto enum names
 * for `kind`, every field carried — or the web store silently diverges (a
 * single missing field is enough).
 */
import { describe, it, expect } from 'vitest'
import { mapClusterInfo, mapClusterUpdate } from '../grpcWeb-mappers-core'
import type { ClusterInfo as ProtoClusterInfo } from '@/gen/scout/v1/common_pb.js'
import type { ClusterUpdate } from '@/gen/scout/v1/cluster_pb.js'

const baseProto = {
  name: 'c1',
  server: 'https://c1:6443',
  context: 'c1',
  namespace: '',
  status: 2, // UNHEALTHY — a needs-auth cluster carries UNHEALTHY status
  version: '',
  errorMessage: '',
}

const baseUpdate = {
  name: 'c1',
  server: 'https://c1:6443',
  context: 'c1',
  status: 2,
}

/** Proto-shaped update; the generated message type is not constructible by hand. */
function update(fields: Record<string, unknown>): ClusterUpdate {
  return { changeType: 0, ...fields } as unknown as ClusterUpdate
}

/** Distinct non-zero values, so a swapped or dropped field cannot pass. */
const progressFields = { done: 3, total: 49, finished: true, skipped: 9 }

describe('lastCheck mapping', () => {
  const checked = Date.UTC(2026, 9, 1, 12, 0, 0)
  const timestamp = { seconds: BigInt(checked / 1000), nanos: 0 }

  it('carries unix ms on the snapshot and the stream path (parity with backend/clusters.go)', () => {
    expect(mapClusterInfo({ ...baseProto, lastCheck: timestamp } as unknown as ProtoClusterInfo).lastCheck)
      .toBe(checked)
    const ev = mapClusterUpdate(update({ action: 1, cluster: { ...baseUpdate, lastCheck: timestamp } }))
    expect(ev?.cluster?.lastCheck).toBe(checked)
  })

  it('leaves it undefined when unset or the zero instant', () => {
    expect(mapClusterInfo(baseProto as unknown as ProtoClusterInfo).lastCheck).toBeUndefined()
    expect(mapClusterInfo({ ...baseProto, lastCheck: { seconds: 0n, nanos: 0 } } as unknown as ProtoClusterInfo).lastCheck)
      .toBeUndefined()
  })
})

describe('tunnelReplicas mapping', () => {
  it('carries a partial loss on the snapshot and the stream path (parity with backend/clusters.go)', () => {
    const replicas = { expected: 3, connected: 2 }
    expect(mapClusterInfo({ ...baseProto, tunnelReplicas: replicas } as unknown as ProtoClusterInfo).tunnelReplicas)
      .toEqual({ expected: 3, connected: 2 })
    const ev = mapClusterUpdate(update({ action: 1, cluster: { ...baseUpdate, tunnelReplicas: replicas } }))
    expect(ev?.cluster?.tunnelReplicas).toEqual({ expected: 3, connected: 2 })
  })

  it('drops an absent census, no expected replica and a full set', () => {
    const mapped = (tunnelReplicas: { expected: number; connected: number }) =>
      mapClusterInfo({ ...baseProto, tunnelReplicas } as unknown as ProtoClusterInfo).tunnelReplicas
    expect(mapClusterInfo(baseProto as unknown as ProtoClusterInfo).tunnelReplicas).toBeUndefined()
    expect(mapped({ expected: 0, connected: 0 })).toBeUndefined()
    expect(mapped({ expected: 3, connected: 3 })).toBeUndefined()
    expect(mapped({ expected: 2, connected: 5 })).toBeUndefined()
    expect(mapped({ expected: 3, connected: 0 })).toEqual({ expected: 3, connected: 0 })
  })
})

describe('cluster reason mapping', () => {
  it('mapClusterInfo carries reason on snapshot path (NEEDS_AUTH)', () => {
    const out = mapClusterInfo({ ...baseProto, reason: 1 } as unknown as ProtoClusterInfo)
    expect(out.reason).toBe('CLUSTER_STATUS_REASON_NEEDS_AUTH')
  })

  it('mapClusterInfo maps reason 0 / unknown → UNSPECIFIED (auto-clear base)', () => {
    expect(mapClusterInfo({ ...baseProto, reason: 0 } as unknown as ProtoClusterInfo).reason)
      .toBe('CLUSTER_STATUS_REASON_UNSPECIFIED')
    expect(mapClusterInfo({ ...baseProto, reason: 99 } as unknown as ProtoClusterInfo).reason)
      .toBe('CLUSTER_STATUS_REASON_UNSPECIFIED')
  })

  it('mapClusterInfoFromUpdate carries reason on stream path (NEEDS_AUTH, parity)', () => {
    const ev = mapClusterUpdate({
      action: 1,
      cluster: { ...baseUpdate, reason: 1 },
    } as never)
    expect(ev).not.toBeNull()
    expect(ev!.cluster.reason).toBe('CLUSTER_STATUS_REASON_NEEDS_AUTH')
  })

  it('mapClusterInfoFromUpdate maps absent reason → UNSPECIFIED', () => {
    const ev = mapClusterUpdate({
      action: 1,
      cluster: { ...baseUpdate },
    } as never)
    expect(ev).not.toBeNull()
    expect(ev!.cluster.reason).toBe('CLUSTER_STATUS_REASON_UNSPECIFIED')
  })
})

describe('cluster catalog fields', () => {
  const remoteId = 'remote-3f2a9c1e-7b4d-4e8a-9c2f-1d5e6a7b8c9d'

  // What scout's catalog projection publishes for a remote cluster: context = id =
  // the provider's key, a display name that differs from it, status UNKNOWN, no server.
  const remoteProto = {
    name: 'spoke',
    server: '',
    context: remoteId,
    id: remoteId,
    provider: 2, // REMOTE
    phase: 1, // PENDING
    namespace: '',
    status: 0, // UNKNOWN
    version: '',
    errorMessage: '',
    reason: 0,
  }

  // The JSON the Wails transport delivers for the same record — kept equal to
  // wantRemote in backend/clusters_test.go TestClusterInfo_JSONShape. Both
  // transports must hand the store this exact record (parity).
  const remoteOnWails = {
    name: 'spoke',
    server: '',
    context: remoteId,
    id: remoteId,
    provider: 'CLUSTER_PROVIDER_REMOTE',
    phase: 'CLUSTER_PHASE_PENDING',
    status: 'CLUSTER_STATUS_UNKNOWN',
    reason: 'CLUSTER_STATUS_REASON_UNSPECIFIED',
  }

  it('snapshot path carries a remote record in the Wails shape, keyed by context', () => {
    expect(mapClusterInfo(remoteProto as unknown as ProtoClusterInfo)).toEqual(remoteOnWails)
  })

  it('stream path carries the same remote record', () => {
    const ev = mapClusterUpdate(update({ action: 0, cluster: { ...remoteProto } }))
    expect(ev).not.toBeNull()
    expect(ev!.cluster).toEqual(remoteOnWails)
  })

  it('direct record with name ≠ context keeps context as the key and id = context', () => {
    const context = 'arn:aws:eks:eu-west-1:123456789012:cluster/prod'
    const direct = { ...baseProto, name: 'prod', context, id: context, provider: 1, phase: 0, status: 1 }

    const snapshot = mapClusterInfo(direct as unknown as ProtoClusterInfo)
    const stream = mapClusterUpdate(update({ action: 1, cluster: direct }))!.cluster

    for (const out of [snapshot, stream]) {
      expect(out).toMatchObject({
        name: 'prod',
        context,
        id: context,
        provider: 'CLUSTER_PROVIDER_DIRECT',
        phase: 'CLUSTER_PHASE_UNSPECIFIED',
        status: 'CLUSTER_STATUS_HEALTHY',
      })
    }
  })

  it('older scout — provider UNSPECIFIED / absent → DIRECT, id absent', () => {
    // Snapshot: the generated message always has the field, set to 0.
    const snapshot = mapClusterInfo({ ...baseProto, id: '', provider: 0, phase: 0 } as unknown as ProtoClusterInfo)
    // Stream: the structural input may lack the fields altogether.
    const stream = mapClusterUpdate(update({ action: 1, cluster: { ...baseUpdate } }))!.cluster

    for (const out of [snapshot, stream]) {
      expect(out.provider).toBe('CLUSTER_PROVIDER_DIRECT')
      expect(out.phase).toBe('CLUSTER_PHASE_UNSPECIFIED')
      expect(out.id).toBeUndefined()
    }
  })

  it('values newer than this client → DIRECT / UNSPECIFIED / UNKNOWN on both paths', () => {
    const future = { ...remoteProto, provider: 99, phase: 99, status: 99, reason: 99 }

    const snapshot = mapClusterInfo(future as unknown as ProtoClusterInfo)
    const stream = mapClusterUpdate(update({ action: 1, cluster: future }))!.cluster

    for (const out of [snapshot, stream]) {
      expect(out).toMatchObject({
        provider: 'CLUSTER_PROVIDER_DIRECT',
        phase: 'CLUSTER_PHASE_UNSPECIFIED',
        status: 'CLUSTER_STATUS_UNKNOWN',
        reason: 'CLUSTER_STATUS_REASON_UNSPECIFIED',
      })
    }
  })

  it.each([
    [0, 'CLUSTER_PHASE_UNSPECIFIED'],
    [1, 'CLUSTER_PHASE_PENDING'],
    [2, 'CLUSTER_PHASE_ACTIVE'],
    [3, 'CLUSTER_PHASE_REVOKED'],
    [4, 'CLUSTER_PHASE_ERROR'],
  ])('phase %i maps to %s', (phase, expected) => {
    expect(mapClusterInfo({ ...remoteProto, phase } as unknown as ProtoClusterInfo).phase).toBe(expected)
  })
})

describe('remote-cluster health', () => {
  const remote = {
    ...baseProto, name: 'orb-spoke', context: 'remote-1', id: 'remote-1', provider: 2, phase: 2,
  }

  it('DEGRADED rides both paths', () => {
    const snapshot = mapClusterInfo({ ...remote, status: 4, reason: 2 } as unknown as ProtoClusterInfo)
    const stream = mapClusterUpdate(update({ action: 1, cluster: { ...remote, status: 4, reason: 2 } }))!.cluster
    for (const out of [snapshot, stream]) {
      expect(out.status).toBe('CLUSTER_STATUS_DEGRADED')
      expect(out.reason).toBe('CLUSTER_STATUS_REASON_TUNNEL_UNAVAILABLE')
    }
  })

  // Kept equal to the ClusterStatusReason table of backend/clusters_test.go.
  it.each([
    [2, 'CLUSTER_STATUS_REASON_TUNNEL_UNAVAILABLE'],
    [3, 'CLUSTER_STATUS_REASON_GATEWAY_UNAVAILABLE'],
    [4, 'CLUSTER_STATUS_REASON_API_UNAVAILABLE'],
    [5, 'CLUSTER_STATUS_REASON_AUTH_REJECTED'],
    [6, 'CLUSTER_STATUS_REASON_RBAC_MISSING'],
    [7, 'CLUSTER_STATUS_REASON_ACCESS_REVOKED'],
    [8, 'CLUSTER_STATUS_REASON_ACCESS_UNAVAILABLE'],
    [9, 'CLUSTER_STATUS_REASON_UNSPECIFIED'],
  ])('reason %i maps to %s', (reason, expected) => {
    expect(mapClusterInfo({ ...remote, status: 2, reason } as unknown as ProtoClusterInfo).reason).toBe(expected)
  })
})

describe('ClusterUpdate action mapping', () => {
  describe('VALIDATION_PROGRESS', () => {
    it.each([
      [0, 'VALIDATION_PASS_KIND_UNSPECIFIED'],
      [1, 'VALIDATION_PASS_KIND_INITIAL'],
      [2, 'VALIDATION_PASS_KIND_PERIODIC'],
      [3, 'VALIDATION_PASS_KIND_FORCED'],
      [7, 'VALIDATION_PASS_KIND_UNSPECIFIED'], // a kind newer than this client
    ])('kind %i maps to %s and the whole progress is carried', (kind, expectedKind) => {
      const ev = mapClusterUpdate(update({
        action: 4,
        progress: { ...progressFields, kind },
      }))

      expect(ev).toEqual({
        action: 'VALIDATION_PROGRESS',
        cluster: { name: '', server: '', context: '', status: 'CLUSTER_STATUS_UNKNOWN' },
        progress: { ...progressFields, kind: expectedKind },
      })
    })

    it('is dropped when it carries no progress — no zeroes posing as a real pass', () => {
      expect(mapClusterUpdate(update({ action: 4 }))).toBeNull()
    })
  })

  describe('unknown action', () => {
    it('is dropped without a cluster — never an ADDED of an empty record', () => {
      expect(mapClusterUpdate(update({ action: 99 }))).toBeNull()
    })

    it('is dropped even WITH a cluster — the client cannot know what it means', () => {
      expect(mapClusterUpdate(update({ action: 99, cluster: { ...baseUpdate } }))).toBeNull()
    })
  })

  describe('cluster-bearing actions', () => {
    it.each([
      [0, 'ADDED', 0, 'UNSPECIFIED'],
      [1, 'MODIFIED', 1, 'STATUS_ONLY'],
      [2, 'REMOVED', 3, 'CONFIGURATION'],
    ])('action %i maps to %s with its cluster and changeType', (action, expectedAction, changeType, expectedChangeType) => {
      const ev = mapClusterUpdate(update({
        action,
        changeType,
        cluster: { ...baseUpdate, reason: 1 },
      }))

      expect(ev).not.toBeNull()
      expect(ev!.action).toBe(expectedAction)
      expect(ev!.changeType).toBe(expectedChangeType)
      expect(ev!.cluster).toMatchObject({
        name: 'c1',
        context: 'c1',
        status: 'CLUSTER_STATUS_UNHEALTHY',
        reason: 'CLUSTER_STATUS_REASON_NEEDS_AUTH',
      })
      expect(ev!.progress).toBeUndefined()
    })

    it.each([
      [0, 'ADDED'],
      [1, 'MODIFIED'],
      [2, 'REMOVED'],
    ])('action %i (%s) without a cluster is dropped — the phantom nameless tile', (action) => {
      expect(mapClusterUpdate(update({ action }))).toBeNull()
    })
  })

  describe('HEARTBEAT', () => {
    it('still reaches the store — it is what resets the zombie-stream timer', () => {
      // Whole-object match on purpose: it also pins what must be ABSENT. Go
      // omits changeType and progress for HEARTBEAT (omitempty), and a
      // property-by-property check would stay green if either leaked in here.
      expect(mapClusterUpdate(update({ action: 3 }))).toEqual({
        action: 'HEARTBEAT',
        cluster: { name: '', server: '', context: '', status: 'CLUSTER_STATUS_UNKNOWN' },
      })
    })
  })
})
