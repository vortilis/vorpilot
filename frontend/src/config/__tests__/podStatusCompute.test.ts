/**
 * podStatusCompute.test.ts — Unit tests for computePodUIStatus().
 *
 * Tests cover all 17 UI statuses + default, priority overrides,
 * multi-container worst-status-wins, Starting/NotReady threshold,
 * and edge cases with missing/empty data.
 *
 * @see config/podStatusCompute.ts
 */

import { describe, test, expect } from 'vitest'
import { computePodUIStatus, POD_STATUS_COLOR_MAP } from '../podStatusCompute'
import type {
  StructuredData,
  ContainerStatusInfo,
} from '@/services/adapters/types-core'

// =============================================================================
// Test Helpers
// =============================================================================

/** Minimal StructuredData for tests */
function makePodData(overrides?: Partial<StructuredData>): StructuredData {
  return {
    labels: {},
    status: { phase: 'Running' },
    ...overrides,
  }
}

/** Container with state */
function makeContainer(
  overrides?: Partial<ContainerStatusInfo>,
): ContainerStatusInfo {
  return {
    name: 'test-container',
    ready: true,
    restartCount: 0,
    ...overrides,
  }
}

// =============================================================================
// 1. Pod-level overrides (Group 1)
// =============================================================================

describe('Group 1: Pod-level overrides', () => {
  // --- #1 Terminating ---

  test('#1 Terminating — deletionTimestamp is set', () => {
    const data = makePodData({ deletionTimestamp: '2026-01-01T12:00:00Z' })
    const r = computePodUIStatus(data)
    expect(r.uiStatus).toBe('Terminating')
    expect(r.uiColor).toBe('info')
  })

  test('#1 Terminating overrides CrashLoopBackOff', () => {
    const data = makePodData({
      deletionTimestamp: '2026-01-01T12:00:00Z',
      status: {
        phase: 'Running',
        containerStatuses: [
          makeContainer({
            ready: false,
            state: { waiting: { reason: 'CrashLoopBackOff' } },
          }),
        ],
      },
    })
    expect(computePodUIStatus(data).uiStatus).toBe('Terminating')
  })

  test('#1 Terminating overrides Failed phase', () => {
    const data = makePodData({
      deletionTimestamp: '2026-01-01T12:00:00Z',
      status: { phase: 'Failed', reason: 'Evicted' },
    })
    expect(computePodUIStatus(data).uiStatus).toBe('Terminating')
  })

  // --- #2 Evicted ---

  test('#2 Evicted — reason Evicted', () => {
    const data = makePodData({
      status: { phase: 'Failed', reason: 'Evicted' },
    })
    const r = computePodUIStatus(data)
    expect(r.uiStatus).toBe('Evicted')
    expect(r.uiColor).toBe('error')
  })

  test('#2 Evicted — reason Preempting', () => {
    const data = makePodData({
      status: { phase: 'Failed', reason: 'Preempting' },
    })
    expect(computePodUIStatus(data).uiStatus).toBe('Evicted')
  })

  test('#2 Evicted — reason TerminatingByKubelet', () => {
    const data = makePodData({
      status: { phase: 'Failed', reason: 'TerminatingByKubelet' },
    })
    expect(computePodUIStatus(data).uiStatus).toBe('Evicted')
  })

  // --- #3 NodeShutdown ---

  test('#3 NodeShutdown — reason Shutdown', () => {
    const data = makePodData({
      status: { phase: 'Failed', reason: 'Shutdown' },
    })
    const r = computePodUIStatus(data)
    expect(r.uiStatus).toBe('NodeShutdown')
    expect(r.uiColor).toBe('muted')
  })

  test('#3 NodeShutdown — reason NodeAffinity', () => {
    const data = makePodData({
      status: { phase: 'Failed', reason: 'NodeAffinity' },
    })
    expect(computePodUIStatus(data).uiStatus).toBe('NodeShutdown')
  })

  // --- #4 Unknown ---

  test('#4 Unknown — phase Unknown', () => {
    const data = makePodData({ status: { phase: 'Unknown' } })
    const r = computePodUIStatus(data)
    expect(r.uiStatus).toBe('Unknown')
    expect(r.uiColor).toBe('muted')
  })

  // --- Failed with reason (Group 1 part) ---

  test('Failed — reason BackoffLimitExceeded', () => {
    const data = makePodData({
      status: {
        phase: 'Failed',
        reason: 'BackoffLimitExceeded',
        containerStatuses: [
          makeContainer({
            ready: false,
            state: { terminated: { reason: 'Error', exitCode: 1 } },
          }),
        ],
      },
    })
    const r = computePodUIStatus(data)
    expect(r.uiStatus).toBe('Failed')
    expect(r.uiColor).toBe('error')
  })

  test('Failed — reason DeadlineExceeded', () => {
    const data = makePodData({
      status: { phase: 'Failed', reason: 'DeadlineExceeded' },
    })
    expect(computePodUIStatus(data).uiStatus).toBe('Failed')
  })
})

// =============================================================================
// 2. Container-level states (Group 2)
// =============================================================================

describe('Group 2: Container-level states', () => {
  // --- #5 CrashLoopBackOff ---

  test('#5 CrashLoopBackOff — waiting with non-OOM lastState', () => {
    const data = makePodData({
      status: {
        phase: 'Running',
        containerStatuses: [
          makeContainer({
            ready: false,
            restartCount: 5,
            state: { waiting: { reason: 'CrashLoopBackOff' } },
            lastState: { terminated: { reason: 'Error', exitCode: 1 } },
          }),
        ],
      },
    })
    const r = computePodUIStatus(data)
    expect(r.uiStatus).toBe('CrashLoopBackOff')
    expect(r.uiColor).toBe('error')
  })

  test('#5 CrashLoopBackOff — waiting without lastState', () => {
    const data = makePodData({
      status: {
        phase: 'Running',
        containerStatuses: [
          makeContainer({
            ready: false,
            state: { waiting: { reason: 'CrashLoopBackOff' } },
          }),
        ],
      },
    })
    expect(computePodUIStatus(data).uiStatus).toBe('CrashLoopBackOff')
  })

  // --- #6 OOMKilled ---

  test('#6 OOMKilled — terminated reason OOMKilled', () => {
    const data = makePodData({
      status: {
        phase: 'Running',
        containerStatuses: [
          makeContainer({
            ready: false,
            state: { terminated: { reason: 'OOMKilled', exitCode: 137 } },
          }),
        ],
      },
    })
    const r = computePodUIStatus(data)
    expect(r.uiStatus).toBe('OOMKilled')
    expect(r.uiColor).toBe('error')
  })

  test('#6 OOMKilled — CrashLoopBackOff with OOM lastState', () => {
    const data = makePodData({
      status: {
        phase: 'Running',
        containerStatuses: [
          makeContainer({
            ready: false,
            state: { waiting: { reason: 'CrashLoopBackOff' } },
            lastState: {
              terminated: { reason: 'OOMKilled', exitCode: 137 },
            },
          }),
        ],
      },
    })
    expect(computePodUIStatus(data).uiStatus).toBe('OOMKilled')
  })

  // --- #7 ImageError ---

  test('#7 ImageError — ImagePullBackOff', () => {
    const data = makePodData({
      status: {
        phase: 'Pending',
        containerStatuses: [
          makeContainer({
            ready: false,
            state: { waiting: { reason: 'ImagePullBackOff' } },
          }),
        ],
      },
    })
    const r = computePodUIStatus(data)
    expect(r.uiStatus).toBe('ImageError')
    expect(r.uiColor).toBe('error')
  })

  test('#7 ImageError — ErrImagePull', () => {
    const data = makePodData({
      status: {
        phase: 'Pending',
        containerStatuses: [
          makeContainer({
            ready: false,
            state: { waiting: { reason: 'ErrImagePull' } },
          }),
        ],
      },
    })
    expect(computePodUIStatus(data).uiStatus).toBe('ImageError')
  })

  test('#7 ImageError — ErrImageNeverPull', () => {
    const data = makePodData({
      status: {
        phase: 'Pending',
        containerStatuses: [
          makeContainer({
            ready: false,
            state: { waiting: { reason: 'ErrImageNeverPull' } },
          }),
        ],
      },
    })
    expect(computePodUIStatus(data).uiStatus).toBe('ImageError')
  })

  test('#7 ImageError — InvalidImageName', () => {
    const data = makePodData({
      status: {
        phase: 'Pending',
        containerStatuses: [
          makeContainer({
            ready: false,
            state: { waiting: { reason: 'InvalidImageName' } },
          }),
        ],
      },
    })
    expect(computePodUIStatus(data).uiStatus).toBe('ImageError')
  })

  test('#7 ImageError — RegistryUnavailable', () => {
    const data = makePodData({
      status: {
        phase: 'Pending',
        containerStatuses: [
          makeContainer({
            ready: false,
            state: { waiting: { reason: 'RegistryUnavailable' } },
          }),
        ],
      },
    })
    expect(computePodUIStatus(data).uiStatus).toBe('ImageError')
  })

  // --- #8 ConfigError ---

  test('#8 ConfigError — CreateContainerConfigError', () => {
    const data = makePodData({
      status: {
        phase: 'Pending',
        containerStatuses: [
          makeContainer({
            ready: false,
            state: { waiting: { reason: 'CreateContainerConfigError' } },
          }),
        ],
      },
    })
    const r = computePodUIStatus(data)
    expect(r.uiStatus).toBe('ConfigError')
    expect(r.uiColor).toBe('error')
  })

  test('#8 ConfigError — CreateContainerError', () => {
    const data = makePodData({
      status: {
        phase: 'Pending',
        containerStatuses: [
          makeContainer({
            ready: false,
            state: { waiting: { reason: 'CreateContainerError' } },
          }),
        ],
      },
    })
    expect(computePodUIStatus(data).uiStatus).toBe('ConfigError')
  })

  // --- #9 StartError ---

  test('#9 StartError — RunContainerError', () => {
    const data = makePodData({
      status: {
        phase: 'Pending',
        containerStatuses: [
          makeContainer({
            ready: false,
            state: { waiting: { reason: 'RunContainerError' } },
          }),
        ],
      },
    })
    const r = computePodUIStatus(data)
    expect(r.uiStatus).toBe('StartError')
    expect(r.uiColor).toBe('error')
  })

  test('#9 StartError — PostStartHookError', () => {
    const data = makePodData({
      status: {
        phase: 'Pending',
        containerStatuses: [
          makeContainer({
            ready: false,
            state: { waiting: { reason: 'PostStartHookError' } },
          }),
        ],
      },
    })
    expect(computePodUIStatus(data).uiStatus).toBe('StartError')
  })

  // --- Error ---

  test('Error — terminated with reason Error', () => {
    const data = makePodData({
      status: {
        phase: 'Running',
        containerStatuses: [
          makeContainer({
            ready: false,
            state: { terminated: { reason: 'Error', exitCode: 1 } },
          }),
        ],
      },
    })
    const r = computePodUIStatus(data)
    expect(r.uiStatus).toBe('Error')
    expect(r.uiColor).toBe('error')
  })

  test('Error — terminated with non-zero exitCode (no reason)', () => {
    const data = makePodData({
      status: {
        phase: 'Running',
        containerStatuses: [
          makeContainer({
            ready: false,
            state: { terminated: { exitCode: 2 } },
          }),
        ],
      },
    })
    expect(computePodUIStatus(data).uiStatus).toBe('Error')
  })
})

// =============================================================================
// 3. Phase-based fallbacks (Group 3)
// =============================================================================

describe('Group 3: Phase-based fallbacks', () => {
  // --- Initializing ---

  test('Initializing — Initialized condition is False', () => {
    const data = makePodData({
      status: {
        phase: 'Pending',
        conditions: [{ type: 'Initialized', status: 'False' }],
      },
    })
    const r = computePodUIStatus(data)
    expect(r.uiStatus).toBe('Initializing')
    expect(r.uiColor).toBe('info')
  })

  // --- Starting ---

  test('Starting — ContainerCreating', () => {
    const data = makePodData({
      status: {
        phase: 'Pending',
        containerStatuses: [
          makeContainer({
            ready: false,
            state: { waiting: { reason: 'ContainerCreating' } },
          }),
        ],
      },
    })
    expect(computePodUIStatus(data).uiStatus).toBe('Starting')
  })

  test('Starting — PodInitializing', () => {
    const data = makePodData({
      status: {
        phase: 'Pending',
        containerStatuses: [
          makeContainer({
            ready: false,
            state: { waiting: { reason: 'PodInitializing' } },
          }),
        ],
      },
    })
    expect(computePodUIStatus(data).uiStatus).toBe('Starting')
  })

  test('Starting — running less than 30s', () => {
    const now = new Date('2026-01-01T12:00:30Z')
    const data = makePodData({
      status: {
        phase: 'Running',
        containerStatuses: [
          makeContainer({
            ready: false,
            state: {
              running: { startedAt: '2026-01-01T12:00:10Z' }, // 20s ago
            },
          }),
        ],
      },
    })
    expect(computePodUIStatus(data, now).uiStatus).toBe('Starting')
  })

  // --- Pending ---

  test('Pending — phase Pending, no containers', () => {
    const data = makePodData({ status: { phase: 'Pending' } })
    const r = computePodUIStatus(data)
    expect(r.uiStatus).toBe('Pending')
    expect(r.uiColor).toBe('warning')
  })

  // --- Completed ---

  test('Completed — phase Succeeded', () => {
    const data = makePodData({ status: { phase: 'Succeeded' } })
    const r = computePodUIStatus(data)
    expect(r.uiStatus).toBe('Completed')
    expect(r.uiColor).toBe('muted')
  })

  // --- Failed fallback ---

  test('Failed fallback — phase Failed without reason', () => {
    const data = makePodData({ status: { phase: 'Failed' } })
    const r = computePodUIStatus(data)
    expect(r.uiStatus).toBe('Failed')
    expect(r.uiColor).toBe('error')
  })

  // --- Running ---

  test('Running — phase Running, all containers ready', () => {
    const data = makePodData({
      status: {
        phase: 'Running',
        containerStatuses: [
          makeContainer({ ready: true }),
          makeContainer({ name: 'sidecar', ready: true }),
        ],
      },
    })
    const r = computePodUIStatus(data)
    expect(r.uiStatus).toBe('Running')
    expect(r.uiColor).toBe('success')
  })

  test('Running — phase Running, no containerStatuses', () => {
    const data = makePodData({ status: { phase: 'Running' } })
    expect(computePodUIStatus(data).uiStatus).toBe('Running')
  })
})

// =============================================================================
// 4. Edge cases
// =============================================================================

describe('Edge cases', () => {
  test('undefined structuredData → Unknown', () => {
    const r = computePodUIStatus(undefined)
    expect(r.uiStatus).toBe('Unknown')
    expect(r.uiColor).toBe('muted')
  })

  test('empty structuredData (no status) → Unknown', () => {
    const r = computePodUIStatus({})
    expect(r.uiStatus).toBe('Unknown')
  })

  test('structuredData with only labels → Unknown', () => {
    const r = computePodUIStatus({ labels: { app: 'test' } })
    expect(r.uiStatus).toBe('Unknown')
  })

  test('status with no phase → Unknown', () => {
    const data = makePodData({ status: { podIP: '10.0.0.1' } })
    expect(computePodUIStatus(data).uiStatus).toBe('Unknown')
  })

  test('empty containerStatuses array → falls to phase', () => {
    const data = makePodData({
      status: { phase: 'Running', containerStatuses: [] },
    })
    expect(computePodUIStatus(data).uiStatus).toBe('Running')
  })

  test('container with no state → falls through', () => {
    const data = makePodData({
      status: {
        phase: 'Running',
        containerStatuses: [makeContainer({ ready: true })],
      },
    })
    expect(computePodUIStatus(data).uiStatus).toBe('Running')
  })
})

// =============================================================================
// 5. Multi-container (worst status wins)
// =============================================================================

describe('Multi-container: worst status wins', () => {
  test('CrashLoopBackOff wins over ImageError', () => {
    const data = makePodData({
      status: {
        phase: 'Running',
        containerStatuses: [
          makeContainer({
            name: 'main',
            ready: false,
            state: { waiting: { reason: 'CrashLoopBackOff' } },
            lastState: { terminated: { reason: 'Error', exitCode: 1 } },
          }),
          makeContainer({
            name: 'sidecar',
            ready: false,
            state: { waiting: { reason: 'ImagePullBackOff' } },
          }),
        ],
      },
    })
    expect(computePodUIStatus(data).uiStatus).toBe('CrashLoopBackOff')
  })

  test('OOMKilled wins over Error', () => {
    const data = makePodData({
      status: {
        phase: 'Running',
        containerStatuses: [
          makeContainer({
            name: 'main',
            ready: false,
            state: { terminated: { reason: 'Error', exitCode: 1 } },
          }),
          makeContainer({
            name: 'sidecar',
            ready: false,
            state: { terminated: { reason: 'OOMKilled', exitCode: 137 } },
          }),
        ],
      },
    })
    expect(computePodUIStatus(data).uiStatus).toBe('OOMKilled')
  })

  test('init container error wins over main container Starting', () => {
    const data = makePodData({
      status: {
        phase: 'Pending',
        initContainerStatuses: [
          makeContainer({
            name: 'init',
            ready: false,
            state: { waiting: { reason: 'ImagePullBackOff' } },
          }),
        ],
        containerStatuses: [
          makeContainer({
            name: 'main',
            ready: false,
            state: { waiting: { reason: 'PodInitializing' } },
          }),
        ],
      },
    })
    expect(computePodUIStatus(data).uiStatus).toBe('ImageError')
  })

  test('all containers ready → Running', () => {
    const data = makePodData({
      status: {
        phase: 'Running',
        containerStatuses: [
          makeContainer({ name: 'main', ready: true }),
          makeContainer({ name: 'sidecar', ready: true }),
          makeContainer({ name: 'proxy', ready: true }),
        ],
      },
    })
    expect(computePodUIStatus(data).uiStatus).toBe('Running')
  })
})

// =============================================================================
// 6. Starting/NotReady threshold (30 seconds)
// =============================================================================

describe('Starting vs NotReady threshold', () => {
  const now = new Date('2026-01-01T12:00:30Z')

  test('running < 30s → Starting', () => {
    const data = makePodData({
      status: {
        phase: 'Running',
        containerStatuses: [
          makeContainer({
            ready: false,
            state: {
              running: { startedAt: '2026-01-01T12:00:10Z' }, // 20s ago
            },
          }),
        ],
      },
    })
    const r = computePodUIStatus(data, now)
    expect(r.uiStatus).toBe('Starting')
    expect(r.uiColor).toBe('info')
  })

  test('running > 30s → NotReady', () => {
    const data = makePodData({
      status: {
        phase: 'Running',
        containerStatuses: [
          makeContainer({
            ready: false,
            state: {
              running: { startedAt: '2026-01-01T11:59:50Z' }, // 40s ago
            },
          }),
        ],
      },
    })
    const r = computePodUIStatus(data, now)
    expect(r.uiStatus).toBe('NotReady')
    expect(r.uiColor).toBe('warning')
  })

  test('running exactly 30s → Starting (<=30s threshold)', () => {
    const data = makePodData({
      status: {
        phase: 'Running',
        containerStatuses: [
          makeContainer({
            ready: false,
            state: {
              running: { startedAt: '2026-01-01T12:00:00Z' }, // exactly 30s ago
            },
          }),
        ],
      },
    })
    const r = computePodUIStatus(data, now)
    expect(r.uiStatus).toBe('Starting')
  })
})

// =============================================================================
// 7. POD_STATUS_COLOR_MAP completeness
// =============================================================================

describe('POD_STATUS_COLOR_MAP', () => {
  test('covers all 17 statuses', () => {
    const allStatuses: string[] = [
      'Terminating',
      'Evicted',
      'NodeShutdown',
      'Unknown',
      'CrashLoopBackOff',
      'OOMKilled',
      'ImageError',
      'ConfigError',
      'StartError',
      'Error',
      'Failed',
      'NotReady',
      'Initializing',
      'Starting',
      'Pending',
      'Completed',
      'Running',
    ]
    for (const status of allStatuses) {
      expect(POD_STATUS_COLOR_MAP).toHaveProperty(status)
    }
    expect(Object.keys(POD_STATUS_COLOR_MAP)).toHaveLength(allStatuses.length)
  })
})
