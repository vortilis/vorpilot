/**
 * grpcWeb-mappers.batch.test.ts -- Unit tests for batch metrics expansion.
 * Tests mapResourceEvents batch unpacking.
 */

import { describe, test, expect } from 'vitest'
import { mapResourceEvents } from '../grpcWeb-mappers-core'
import type { ResourceUpdate } from '@/gen/scout/v1/watch_pb.js'
import { ResourceUpdate_EventType } from '@/gen/scout/v1/watch_pb.js'

// Helper: minimal ResourceUpdate with batch metrics
function makeBatchUpdate(batchMetrics: ResourceUpdate['batchMetrics']): ResourceUpdate {
  return {
    eventType: ResourceUpdate_EventType.METRICS_UPDATE,
    batchMetrics,
    // Required fields with defaults
    cells: [],
    customResources: {},
    resourceUid: '',
    resourceName: '',
    resourceNamespace: '',
    structuredDataJson: new Uint8Array(),
  } as unknown as ResourceUpdate
}

describe('mapResourceEvents batch expansion', () => {
  test('expands batch_metrics into N events', () => {
    const event = makeBatchUpdate([
      {
        resourceUid: 'uid-1',
        resourceName: 'pod-1',
        resourceNamespace: 'default',
        usageMetrics: { cpuTotal: '100m', memoryTotal: '256Mi', containers: [] },
      },
      {
        resourceUid: 'uid-2',
        resourceName: 'pod-2',
        resourceNamespace: 'kube-system',
        usageMetrics: { cpuTotal: '200m', memoryTotal: '512Mi', containers: [] },
      },
    ] as any)

    const result = mapResourceEvents('cluster-1', 'pods', event)
    expect(result).toHaveLength(2)
    expect(result[0].resourceName).toBe('pod-1')
    expect(result[0].metrics?.cpuUsage).toBe('100m')
    expect(result[1].resourceName).toBe('pod-2')
    expect(result[1].metrics?.memoryUsage).toBe('512Mi')
  })

  test('falls back to single event when batchMetrics is empty', () => {
    const event = {
      ...makeBatchUpdate([]),
      usageMetrics: { cpuTotal: '50m', memoryTotal: '128Mi', containers: [] },
    } as unknown as ResourceUpdate

    const result = mapResourceEvents('cluster-1', 'pods', event)
    expect(result).toHaveLength(1)
    expect(result[0].metrics?.cpuUsage).toBe('50m')
  })

  test('falls back to single event when batchMetrics is undefined', () => {
    const event = makeBatchUpdate(undefined as any)
    event.usageMetrics = { cpuTotal: '75m', memoryTotal: '64Mi', containers: [] } as any

    const result = mapResourceEvents('cluster-1', 'pods', event)
    expect(result).toHaveLength(1)
  })

  test('maps container metrics in batch', () => {
    const event = makeBatchUpdate([
      {
        resourceName: 'pod-containers',
        resourceUid: 'uid-c',
        resourceNamespace: 'default',
        usageMetrics: {
          cpuTotal: '300m',
          memoryTotal: '1Gi',
          containers: [
            { name: 'nginx', cpu: '200m', memory: '512Mi' },
            { name: 'sidecar', cpu: '100m', memory: '512Mi' },
          ],
        },
      },
    ] as any)

    const result = mapResourceEvents('cluster-1', 'pods', event)
    expect(result).toHaveLength(1)
    expect(result[0].metrics?.containers).toHaveLength(2)
    expect(result[0].metrics?.containers?.[0].name).toBe('nginx')
  })

  test('sets eventType to METRICS_UPDATE for all batch events', () => {
    const event = makeBatchUpdate([
      { resourceName: 'p1', resourceUid: 'u1', resourceNamespace: 'ns' } as any,
      { resourceName: 'p2', resourceUid: 'u2', resourceNamespace: 'ns' } as any,
    ])

    const result = mapResourceEvents('cluster-1', 'pods', event)
    expect(result.every(e => e.eventType === 'METRICS_UPDATE')).toBe(true)
  })

  test('handles nil usageMetrics in batch entry', () => {
    // Pod exists in batch but metrics-server has not scraped it yet
    const event = makeBatchUpdate([
      {
        resourceUid: 'uid-no-metrics',
        resourceName: 'pod-no-metrics',
        resourceNamespace: 'default',
        usageMetrics: undefined,
      },
    ] as any)

    const result = mapResourceEvents('cluster-1', 'pods', event)
    expect(result).toHaveLength(1)
    expect(result[0].resourceName).toBe('pod-no-metrics')
    expect(result[0].metrics).toBeUndefined()
  })
})
