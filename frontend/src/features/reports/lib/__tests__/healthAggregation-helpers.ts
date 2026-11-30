/**
 * Shared test helpers for healthAggregation test files.
 * Domain-specific factories for health report testing.
 */
import type { NodeStatsResponse, EventEntry } from '@/services/adapters/types'
import type { RawPodData } from '../healthTypes'
import type { ResourceRow } from '@/services/adapters/types-core'

export function makeNodeStats(overrides: Partial<NodeStatsResponse> = {}): NodeStatsResponse {
  return {
    nodeName: 'node-1',
    cpu: { usageNanoCores: 1_000_000_000 },
    memory: { workingSetBytes: 4_000_000_000, availableBytes: 12_000_000_000 },
    fs: { usedBytes: 50_000_000_000, capacityBytes: 100_000_000_000, availableBytes: 50_000_000_000 },
    pods: [],
    ...overrides,
  }
}

export function makeEvent(overrides: Partial<EventEntry> = {}): EventEntry {
  return {
    type: 'Warning',
    reason: 'CrashLoopBackOff',
    message: 'Back-off restarting failed container',
    count: 1,
    involvedObjectKind: 'Pod',
    involvedObjectName: 'my-pod',
    involvedObjectNamespace: 'default',
    lastTimestamp: '2026-03-14T10:00:00Z',
    ...overrides,
  }
}

export function makePod(overrides: Partial<RawPodData> = {}): RawPodData {
  return {
    name: 'pod-1',
    namespace: 'default',
    phase: 'Running',
    containerStatuses: [{ name: 'app', restartCount: 0 }],
    ...overrides,
  }
}

export function makeService(overrides: Partial<ResourceRow> = {}): ResourceRow {
  return {
    uid: 'svc-uid',
    name: 'my-service',
    namespace: 'default',
    cells: [],
    structuredData: {
      selector: { app: 'web' },
      endpoints: [],
    },
    ...overrides,
  }
}

export function makeIngress(overrides: Partial<ResourceRow> = {}): ResourceRow {
  return {
    uid: 'ing-uid',
    name: 'my-ingress',
    namespace: 'default',
    cells: [],
    structuredData: {
      addresses: [],
      backends: [],
    },
    ...overrides,
  }
}

export function makeNetpol(overrides: Partial<ResourceRow> = {}): ResourceRow {
  return {
    uid: 'netpol-uid',
    name: 'my-netpol',
    namespace: 'default',
    cells: [],
    structuredData: {
      isSelectAll: false,
    },
    ...overrides,
  }
}
