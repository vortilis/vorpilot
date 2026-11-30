/**
 * resourceEventHandlers.degraded.test.ts
 * Tests the METRICS_DEGRADED handling for nodes:
 * - isNodeSlotKey helper
 * - cpu_usage / memory_usage cleared in structuredData.metrics
 * - requests / allocatable NOT cleared
 */

import { describe, test, expect, vi, beforeEach } from 'vitest'
import { isNodeSlotKey } from '../resourceEventHandlers'

// =============================================================================
// Mock Setup
// =============================================================================

type MockRow = {
  uid: string
  name: string
  cells: string[]
  structuredData?: {
    metrics?: Record<string, string | number>
  }
}

let mockSlotData: MockRow[]
let mockSlot: {
  tableDefinition: { columns: Array<{ name: string }> } | null
  data: MockRow[]
}

const mockCache = {
  getSlotIfExists: vi.fn(() => mockSlot),
  updateSlotData: vi.fn((_cid: string, _sk: string, fn: (data: MockRow[]) => void) => {
    fn(mockSlot.data) // apply immediately
  }),
  setSlotTableDefinition: vi.fn(),
  startBulkSync: vi.fn(),
  markSlotSyncCompleted: vi.fn(),
  addBulkSyncItem: vi.fn(),
  removeBulkSyncItem: vi.fn(),
  bumpCacheVersion: vi.fn(),
  forceRefreshSlot: vi.fn(),
}

vi.mock('@/stores/clusterCache', () => ({
  useClusterCacheStore: () => mockCache,
}))

vi.mock('@/stores/subscriptionDebugStore', () => ({
  useSubscriptionDebugStore: () => ({
    reportEvent: vi.fn(),
  }),
}))

// =============================================================================
// isNodeSlotKey helper tests
// =============================================================================

describe('isNodeSlotKey', () => {
  test('core/v1/nodes → true', () => {
    expect(isNodeSlotKey('core/v1/nodes')).toBe(true)
  })

  test('core/v1/pods → false', () => {
    expect(isNodeSlotKey('core/v1/pods')).toBe(false)
  })

  test('core/v1/nodes/ns:default → true (namespace context)', () => {
    expect(isNodeSlotKey('core/v1/nodes/ns:default')).toBe(true)
  })

  test('core/v1/pods/ns:default → false', () => {
    expect(isNodeSlotKey('core/v1/pods/ns:default')).toBe(false)
  })
})

// =============================================================================
// handleMetricsDegraded for nodes (integration)
// =============================================================================

describe('handleMetricsDegraded for nodes (integration)', () => {
  beforeEach(() => {
    vi.clearAllMocks()

    mockSlotData = [
      {
        uid: 'node-1', name: 'node-1', cells: ['node-1', 'Ready'],
        structuredData: {
          metrics: {
            cpu_usage: '2500m', memory_usage: '4Gi',
            cpu_requests: '1000m', memory_requests: '2Gi',
            cpu_allocatable: '8000m', memory_allocatable: '16Gi',
            pod_count: 42, pods_capacity: 110,
          },
        },
      },
      {
        uid: 'node-2', name: 'node-2', cells: ['node-2', 'Ready'],
        structuredData: {
          metrics: {
            cpu_usage: '500m', memory_usage: '1Gi',
            cpu_requests: '200m', memory_requests: '512Mi',
            cpu_allocatable: '4000m', memory_allocatable: '8Gi',
            pod_count: 10, pods_capacity: 110,
          },
        },
      },
    ]

    mockSlot = {
      tableDefinition: { columns: [{ name: 'NAME' }, { name: 'STATUS' }] }, // no CPU/MEM columns
      data: mockSlotData,
    }

    mockCache.getSlotIfExists.mockReturnValue(mockSlot)
  })

  test('clears cpu_usage and memory_usage to "-" for all rows', async () => {
    const { handleGenericCellsEvent } = await import('../resourceEventHandlers')
    handleGenericCellsEvent('cluster-1', 'core/v1/nodes', { eventType: 'METRICS_DEGRADED' })

    // Path 2 should have been called (isNodeSlotKey match)
    expect(mockCache.updateSlotData).toHaveBeenCalled()

    // Verify usage fields cleared
    for (const row of mockSlot.data) {
      expect(row.structuredData!.metrics!.cpu_usage).toBe('-')
      expect(row.structuredData!.metrics!.memory_usage).toBe('-')
    }
  })

  test('preserves requests, allocatable, and pod count', async () => {
    const { handleGenericCellsEvent } = await import('../resourceEventHandlers')
    handleGenericCellsEvent('cluster-1', 'core/v1/nodes', { eventType: 'METRICS_DEGRADED' })

    const m0 = mockSlot.data[0].structuredData!.metrics!
    expect(m0.cpu_requests).toBe('1000m')
    expect(m0.memory_requests).toBe('2Gi')
    expect(m0.cpu_allocatable).toBe('8000m')
    expect(m0.memory_allocatable).toBe('16Gi')
    expect(m0.pod_count).toBe(42)
    expect(m0.pods_capacity).toBe(110)
  })

  test('skips rows without structuredData.metrics', async () => {
    // Add a row without metrics
    mockSlot.data.push({
      uid: 'node-3', name: 'node-3', cells: ['node-3', 'NotReady'],
      structuredData: undefined,
    })

    const { handleGenericCellsEvent } = await import('../resourceEventHandlers')
    // Should not throw
    expect(() => {
      handleGenericCellsEvent('cluster-1', 'core/v1/nodes', { eventType: 'METRICS_DEGRADED' })
    }).not.toThrow()

    expect(mockSlot.data[2].structuredData).toBeUndefined()
  })
})
