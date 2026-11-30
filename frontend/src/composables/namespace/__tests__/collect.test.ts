/**
 * Tests for collectResources and getSuspendedStats.
 *
 * Tests cover:
 * - Stats + names aggregation for all 5 workload types
 * - Filtering by replicas/status
 * - Resume mode (onlySuspended=true)
 * - Namespace annotation parsing
 */
import {
  mockListResources,
  mockGetManifest,
  mockApplyManifest,
  mockExecuteBulkAction,
  resetMocks,
  stats,
  mockAllListResources,
} from './helpers'

import { vi } from 'vitest'

vi.mock('@/services/scoutClient', () => ({
  useScoutClient: () => ({
    listResources: mockListResources,
    getManifest: mockGetManifest,
    applyManifest: mockApplyManifest,
    executeBulkAction: mockExecuteBulkAction,
  }),
}))

import { describe, test, expect, beforeEach } from 'vitest'
import { useNamespaceAction } from '../index'
import { ANN_ORIGINAL_REPLICAS, ANN_SUSPENDED, ANN_SUSPEND_STATS } from '@/constants/annotations'

describe('collectResources', () => {
  beforeEach(() => {
    resetMocks()
  })

  test('returns stats, names AND workloads for all 5 types', async () => {
    mockAllListResources(
      [
        { metadata: { name: 'deploy-1' }, spec: { replicas: 2 } },
        { metadata: { name: 'deploy-2' }, spec: { replicas: 1 } },
      ],
      [{ metadata: { name: 'sts-1' }, spec: { replicas: 3 } }],
      [{ metadata: { name: 'cron-1' }, spec: { suspend: false } }],
      [{ metadata: { name: 'ds-1' }, spec: {} }],
      [{ metadata: { name: 'rs-orphan', ownerReferences: [] }, spec: { replicas: 1 } }],
      [], // jobs
      [] // pods
    )

    const { collectResources } = useNamespaceAction()
    const result = await collectResources('cluster-1', 'my-namespace')

    expect(result.stats).toEqual(stats(2, 1, 1, 1, 1))
    expect(result.names).toEqual([
      'deployment/deploy-1',
      'deployment/deploy-2',
      'statefulset/sts-1',
      'cronjob/cron-1',
      'daemonset/ds-1',
      'replicaset/rs-orphan',
    ])
    expect(result.workloads).toHaveLength(6)
    expect(result.workloads[0]._type).toBe('deployments')
    expect(result.workloads[2]._type).toBe('statefulsets')
    expect(result.workloads[3]._type).toBe('cronjobs')
    expect(result.workloads[4]._type).toBe('daemonsets')
    expect(result.workloads[5]._type).toBe('replicasets')
  })

  test('excludes workloads with replicas = 0 by default', async () => {
    mockAllListResources(
      [
        { metadata: { name: 'deploy-active' }, spec: { replicas: 1 } },
        { metadata: { name: 'deploy-zero' }, spec: { replicas: 0 } },
      ],
      [],
      [],
      [],
      [],
      [], // jobs
      [] // pods
    )

    const { collectResources } = useNamespaceAction()
    const result = await collectResources('cluster-1', 'my-namespace')

    expect(result.stats).toEqual(stats(1, 0, 0, 0, 0))
    expect(result.names).toEqual(['deployment/deploy-active'])
  })

  test('same-named workloads of two kinds and a CronJob and Job alike are separate rows', async () => {
    mockAllListResources(
      [{ metadata: { name: 'redis' }, spec: { replicas: 1 } }],
      [{ metadata: { name: 'redis' }, spec: { replicas: 1 } }],
      [{ metadata: { name: 'backup' }, spec: {} }],
      [],
      [],
      [{ metadata: { name: 'backup', namespace: 'my-namespace' }, status: { active: 1 } }], // jobs
      [] // pods
    )

    const { collectResources } = useNamespaceAction()
    const result = await collectResources('cluster-1', 'my-namespace')

    expect(result.names).toEqual(['deployment/redis', 'statefulset/redis', 'cronjob/backup', 'job/backup'])
    expect(new Set(result.names).size).toBe(result.names.length)
  })

  test('skips already-suspended CronJobs (spec.suspend=true)', async () => {
    mockAllListResources(
      [],
      [],
      [
        { metadata: { name: 'cron-active' }, spec: { suspend: false } },
        { metadata: { name: 'cron-suspended' }, spec: { suspend: true } },
        { metadata: { name: 'cron-default' }, spec: {} }, // no suspend field = not suspended
      ],
      [],
      [],
      [], // jobs
      [] // pods
    )

    const { collectResources } = useNamespaceAction()
    const result = await collectResources('cluster-1', 'my-namespace')

    // Should include active and default, skip already-suspended
    expect(result.stats.cronjobs).toBe(2)
    expect(result.names).toContain('cronjob/cron-active')
    expect(result.names).toContain('cronjob/cron-default')
    expect(result.names).not.toContain('cronjob/cron-suspended')
  })

  test('skips non-orphan ReplicaSets (has ownerReferences)', async () => {
    mockAllListResources(
      [],
      [],
      [],
      [],
      [
        { metadata: { name: 'rs-orphan', ownerReferences: [] }, spec: { replicas: 1 } },
        {
          metadata: { name: 'rs-owned', ownerReferences: [{ kind: 'Deployment', name: 'foo' }] },
          spec: { replicas: 1 },
        },
        { metadata: { name: 'rs-no-refs' }, spec: { replicas: 1 } }, // undefined ownerRefs = orphan
      ],
      [], // jobs
      [] // pods
    )

    const { collectResources } = useNamespaceAction()
    const result = await collectResources('cluster-1', 'my-namespace')

    // Should include orphans only
    expect(result.stats.replicasets).toBe(2)
    expect(result.names).toContain('replicaset/rs-orphan')
    expect(result.names).toContain('replicaset/rs-no-refs')
    expect(result.names).not.toContain('replicaset/rs-owned')
  })

  test('returns what Suspend left when onlySuspended=true', async () => {
    // A recorded count (whoever suspended it), the never-match key of a
    // DaemonSet, the CronJob mark — not the old workload `suspended` mark
    mockAllListResources(
      [
        {
          metadata: { name: 'deploy-suspended', annotations: { [ANN_ORIGINAL_REPLICAS]: '3' } },
          spec: { replicas: 0 },
        },
        { metadata: { name: 'deploy-active' }, spec: { replicas: 2 } },
        { metadata: { name: 'deploy-old-mark-only', annotations: { [ANN_SUSPENDED]: 'true' } }, spec: { replicas: 0 } },
      ],
      [
        {
          metadata: { name: 'sts-suspended', annotations: { [ANN_ORIGINAL_REPLICAS]: '0' } },
          spec: { replicas: 0 },
        },
      ],
      [
        {
          metadata: { name: 'cron-suspended', annotations: { [ANN_SUSPENDED]: 'true' } },
          spec: { suspend: true },
        },
        { metadata: { name: 'cron-owner-suspended' }, spec: { suspend: true } },
      ],
      [
        {
          metadata: { name: 'ds-suspended' },
          spec: { template: { spec: { nodeSelector: { [ANN_SUSPENDED]: 'never-match' } } } },
        },
      ],
      [
        {
          metadata: {
            name: 'rs-suspended',
            ownerReferences: [],
            annotations: { [ANN_ORIGINAL_REPLICAS]: '1' },
          },
          spec: { replicas: 0 },
        },
      ],
      [], // jobs — never included in resume mode
      [] // pods — never included in resume mode
    )

    const { collectResources } = useNamespaceAction()
    const result = await collectResources('cluster-1', 'my-namespace', true)

    expect(result.stats).toEqual(stats(1, 1, 1, 1, 1, 0, 0))
    expect(result.names).toEqual([
      'deployment/deploy-suspended',
      'statefulset/sts-suspended',
      'cronjob/cron-suspended',
      'daemonset/ds-suspended',
      'replicaset/rs-suspended',
    ])
  })

  test('handles empty namespace', async () => {
    mockAllListResources([], [], [], [], [], [], [])

    const { collectResources } = useNamespaceAction()
    const result = await collectResources('cluster-1', 'empty-ns')

    expect(result.stats).toEqual(stats(0, 0, 0, 0, 0, 0, 0))
    expect(result.names).toEqual([])
    expect(result.workloads).toEqual([])
  })
})

describe('getSuspendedStats', () => {
  beforeEach(() => {
    resetMocks()
  })

  test('parses stats from namespace annotation and merges with defaults', async () => {
    // Old annotation format — missing new fields
    mockGetManifest.mockResolvedValue({
      manifest: JSON.stringify({
        metadata: {
          annotations: {
            [ANN_SUSPEND_STATS]: JSON.stringify({
              deployments: 3,
              statefulsets: 1,
            }),
          },
        },
      }),
    })

    const { getSuspendedStats } = useNamespaceAction()
    const result = await getSuspendedStats('cluster-1', 'my-namespace')

    // Should merge with defaults for missing fields (backwards compat)
    expect(result).toEqual(stats(3, 1, 0, 0, 0))
  })

  test('returns full stats with all 5 types', async () => {
    mockGetManifest.mockResolvedValue({
      manifest: JSON.stringify({
        metadata: {
          annotations: {
            [ANN_SUSPEND_STATS]: JSON.stringify({
              deployments: 2,
              statefulsets: 1,
              cronjobs: 3,
              daemonsets: 1,
              replicasets: 2,
            }),
          },
        },
      }),
    })

    const { getSuspendedStats } = useNamespaceAction()
    const result = await getSuspendedStats('cluster-1', 'my-namespace')

    expect(result).toEqual(stats(2, 1, 3, 1, 2))
  })

  test('returns zeros when no annotation', async () => {
    mockGetManifest.mockResolvedValue({
      manifest: JSON.stringify({ metadata: {} }),
    })

    const { getSuspendedStats } = useNamespaceAction()
    const result = await getSuspendedStats('cluster-1', 'my-namespace')

    expect(result).toEqual(stats(0, 0, 0, 0, 0))
  })

  test('returns zeros on invalid JSON', async () => {
    mockGetManifest.mockResolvedValue({
      manifest: JSON.stringify({
        metadata: {
          annotations: { [ANN_SUSPEND_STATS]: 'invalid json' },
        },
      }),
    })

    const { getSuspendedStats } = useNamespaceAction()
    const result = await getSuspendedStats('cluster-1', 'my-namespace')

    expect(result).toEqual(stats(0, 0, 0, 0, 0))
  })
})
