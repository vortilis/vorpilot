/**
 * statusKpiUtils.test.ts - Unit tests for workload status KPI utilities
 *
 * Tests pure functions for KPI computation: color logic, selector extraction,
 * duration formatting, and per-workload KPI card generation.
 * No Vue dependencies — all logic tested in isolation.
 */

import { describe, test, expect, vi } from 'vitest'
import {
  computeReadyColor,
  computeSelectorChips,
  formatDuration,
  computeDeploymentKpis,
  computeStatefulSetKpis,
  computeDaemonSetKpis,
  computeReplicaSetKpis,
  computeJobKpis,
  computeCronJobKpis,
} from '../statusKpiUtils'

/**
 * Mock formatRelativeTime for CronJob tests.
 * Returns predictable values for testing relative time display.
 */
vi.mock('@/utils/formatRelativeTime', () => ({
  formatRelativeTime: (iso: string) => {
    if (iso === '2026-03-19T10:28:00Z') return '2m ago'
    if (iso === '2026-03-19T09:30:00Z') return '1h ago'
    return 'unknown'
  },
}))

// =============================================================================
// computeReadyColor tests
// =============================================================================

describe('computeReadyColor', () => {
  test('returns error when ready=0, desired>0', () => {
    expect(computeReadyColor(0, 1)).toBe('text-status-error')
    expect(computeReadyColor(0, 10)).toBe('text-status-error')
  })

  test('returns warning when ready<desired', () => {
    expect(computeReadyColor(1, 3)).toBe('text-status-warning')
    expect(computeReadyColor(5, 10)).toBe('text-status-warning')
  })

  test('returns success when ready>=desired', () => {
    expect(computeReadyColor(3, 3)).toBe('text-status-success')
    expect(computeReadyColor(5, 3)).toBe('text-status-success')
  })

  test('returns success when both zero', () => {
    expect(computeReadyColor(0, 0)).toBe('text-status-success')
  })
})

// =============================================================================
// computeSelectorChips tests
// =============================================================================

describe('computeSelectorChips', () => {
  test('returns key=value strings from matchLabels', () => {
    const spec = {
      selector: {
        matchLabels: {
          app: 'nginx',
          tier: 'frontend',
        },
      },
    }
    const chips = computeSelectorChips(spec)
    expect(chips).toContain('app=nginx')
    expect(chips).toContain('tier=frontend')
    expect(chips).toHaveLength(2)
  })

  test('returns empty array when matchLabels absent', () => {
    const spec = {
      selector: {},
    }
    expect(computeSelectorChips(spec)).toEqual([])
  })

  test('returns empty array when spec undefined', () => {
    expect(computeSelectorChips(undefined)).toEqual([])
  })

  test('handles single label', () => {
    const spec = {
      selector: {
        matchLabels: {
          app: 'myapp',
        },
      },
    }
    expect(computeSelectorChips(spec)).toEqual(['app=myapp'])
  })

  test('returns empty array when selector is missing', () => {
    const spec = {}
    expect(computeSelectorChips(spec)).toEqual([])
  })
})

// =============================================================================
// formatDuration tests
// =============================================================================

describe('formatDuration', () => {
  test('formats completed job as "Xm Ys"', () => {
    const start = new Date('2026-01-01T10:00:00Z').toISOString()
    const end = new Date('2026-01-01T10:05:30Z').toISOString()
    expect(formatDuration(start, end)).toBe('5m 30s')
  })

  test('formats short duration as "Xs"', () => {
    const start = new Date('2026-01-01T10:00:00Z').toISOString()
    const end = new Date('2026-01-01T10:00:42Z').toISOString()
    expect(formatDuration(start, end)).toBe('42s')
  })

  test('formats long duration as "Xh Ym"', () => {
    const start = new Date('2026-01-01T10:00:00Z').toISOString()
    const end = new Date('2026-01-01T13:45:00Z').toISOString()
    expect(formatDuration(start, end)).toBe('3h 45m')
  })

  test('appends (running) when endISO absent', () => {
    const now = Date.now()
    vi.spyOn(Date, 'now').mockReturnValue(now)
    const start = new Date(now - 5 * 60 * 1000).toISOString()
    const result = formatDuration(start)
    expect(result).toBe('5m 0s (running)')
    vi.restoreAllMocks()
  })

  test('returns 0s for negative duration', () => {
    const start = new Date('2026-01-01T10:00:00Z').toISOString()
    const end = new Date('2026-01-01T09:00:00Z').toISOString()
    expect(formatDuration(start, end)).toBe('0s')
  })

  test('handles exactly 1 hour', () => {
    const start = new Date('2026-01-01T10:00:00Z').toISOString()
    const end = new Date('2026-01-01T11:00:00Z').toISOString()
    expect(formatDuration(start, end)).toBe('1h 0m')
  })

  test('handles exactly 1 minute', () => {
    const start = new Date('2026-01-01T10:00:00Z').toISOString()
    const end = new Date('2026-01-01T10:01:00Z').toISOString()
    expect(formatDuration(start, end)).toBe('1m 0s')
  })
})

// =============================================================================
// computeDeploymentKpis tests
// =============================================================================

describe('computeDeploymentKpis', () => {
  test('ready/desired with correct color', () => {
    const spec = { replicas: 3 }
    const status = { readyReplicas: 3 }
    const items = computeDeploymentKpis(spec, status)
    const readyCard = items.find(i => i.label === 'Ready')
    expect(readyCard?.value).toBe('3/3')
    expect(readyCard?.valueClass).toBe('text-status-success')
  })

  test('unavailable card absent when 0', () => {
    const spec = { replicas: 3 }
    const status = { readyReplicas: 3, unavailableReplicas: 0 }
    const items = computeDeploymentKpis(spec, status)
    expect(items.find(i => i.label === 'Unavailable')).toBeUndefined()
  })

  test('unavailable card present with alert when > 0', () => {
    const spec = { replicas: 3 }
    const status = { readyReplicas: 2, unavailableReplicas: 1 }
    const items = computeDeploymentKpis(spec, status)
    const unavailCard = items.find(i => i.label === 'Unavailable')
    expect(unavailCard?.value).toBe('1')
    expect(unavailCard?.alert).toBe(true)
    expect(unavailCard?.valueClass).toBe('text-status-error')
  })

  test('rollingUpdate sub-text for RollingUpdate strategy', () => {
    const spec = {
      replicas: 3,
      strategy: {
        type: 'RollingUpdate',
        rollingUpdate: { maxSurge: '1', maxUnavailable: '0' },
      },
    }
    const status = { readyReplicas: 3 }
    const items = computeDeploymentKpis(spec, status)
    const strategyCard = items.find(i => i.label === 'Strategy')
    expect(strategyCard?.value).toBe('RollingUpdate')
    expect(strategyCard?.sub).toBe('1 / 0')
  })

  test('no sub-text for Recreate strategy', () => {
    const spec = {
      replicas: 3,
      strategy: { type: 'Recreate' },
    }
    const status = { readyReplicas: 3 }
    const items = computeDeploymentKpis(spec, status)
    const strategyCard = items.find(i => i.label === 'Strategy')
    expect(strategyCard?.value).toBe('Recreate')
    expect(strategyCard?.sub).toBeUndefined()
  })

  test('no sub-text for Recreate strategy even with rollingUpdate field present', () => {
    const spec = {
      replicas: 3,
      strategy: {
        type: 'Recreate',
        rollingUpdate: { maxSurge: '1', maxUnavailable: '0' },
      },
    }
    const status = { readyReplicas: 3 }
    const items = computeDeploymentKpis(spec, status)
    const strategyCard = items.find(i => i.label === 'Strategy')
    expect(strategyCard?.sub).toBeUndefined()
  })

  test('selector chips from matchLabels', () => {
    const spec = {
      replicas: 3,
      selector: {
        matchLabels: { app: 'nginx' },
      },
    }
    const status = { readyReplicas: 3 }
    const items = computeDeploymentKpis(spec, status)
    const selectorCard = items.find(i => i.label === 'Selector')
    expect(selectorCard?.chips).toEqual(['app=nginx'])
  })

  test('returns default values when spec/status undefined', () => {
    const items = computeDeploymentKpis(undefined, undefined)
    const readyCard = items.find(i => i.label === 'Ready')
    expect(readyCard?.value).toBe('0/1') // defaults to 1
  })
})

// =============================================================================
// computeStatefulSetKpis tests
// =============================================================================

describe('computeStatefulSetKpis', () => {
  test('revision diff card appears when revisions differ', () => {
    const spec = { replicas: 3 }
    const status = {
      readyReplicas: 3,
      currentRevision: 'sts-abc1234567890def',
      updateRevision: 'sts-xyz9876543210fed',
    }
    const items = computeStatefulSetKpis(spec, status)
    const revisionCard = items.find(i => i.label === 'Revision')
    expect(revisionCard).toBeDefined()
    expect(revisionCard?.value).toBe('→')
    expect(revisionCard?.sub).toBe('67890def → 43210fed')
    expect(revisionCard?.valueClass).toBe('text-status-warning')
  })

  test('revision diff card absent when revisions equal', () => {
    const spec = { replicas: 3 }
    const status = {
      readyReplicas: 3,
      currentRevision: 'sts-abc1234567890def',
      updateRevision: 'sts-abc1234567890def',
    }
    const items = computeStatefulSetKpis(spec, status)
    expect(items.find(i => i.label === 'Revision')).toBeUndefined()
  })

  test('podManagementPolicy displayed', () => {
    const spec = {
      replicas: 3,
      podManagementPolicy: 'Parallel',
    }
    const status = { readyReplicas: 3 }
    const items = computeStatefulSetKpis(spec, status)
    const podMgmtCard = items.find(i => i.label === 'Pod Mgmt')
    expect(podMgmtCard?.value).toBe('Parallel')
  })

  test('serviceName card absent when empty', () => {
    const spec = { replicas: 3, serviceName: '' }
    const status = { readyReplicas: 3 }
    const items = computeStatefulSetKpis(spec, status)
    expect(items.find(i => i.label === 'Service')).toBeUndefined()
  })

  test('serviceName card present when specified', () => {
    const spec = { replicas: 3, serviceName: 'my-svc' }
    const status = { readyReplicas: 3 }
    const items = computeStatefulSetKpis(spec, status)
    const svcCard = items.find(i => i.label === 'Service')
    expect(svcCard?.value).toBe('my-svc')
  })

  test('returns default podManagementPolicy when absent', () => {
    const spec = { replicas: 3 }
    const status = { readyReplicas: 3 }
    const items = computeStatefulSetKpis(spec, status)
    const podMgmtCard = items.find(i => i.label === 'Pod Mgmt')
    expect(podMgmtCard?.value).toBe('OrderedReady')
  })
})

// =============================================================================
// computeDaemonSetKpis tests
// =============================================================================

describe('computeDaemonSetKpis', () => {
  test('misscheduled card absent when 0', () => {
    const spec = {}
    const status = { desiredNumberScheduled: 5, numberReady: 5, numberMisscheduled: 0 }
    const items = computeDaemonSetKpis(spec, status)
    expect(items.find(i => i.label === 'Misscheduled')).toBeUndefined()
  })

  test('misscheduled card present with alert when > 0', () => {
    const spec = {}
    const status = {
      desiredNumberScheduled: 5,
      numberReady: 4,
      numberMisscheduled: 1,
    }
    const items = computeDaemonSetKpis(spec, status)
    const miscCard = items.find(i => i.label === 'Misscheduled')
    expect(miscCard?.value).toBe('1')
    expect(miscCard?.alert).toBe(true)
    expect(miscCard?.valueClass).toBe('text-status-error')
  })

  test('desired from status.desiredNumberScheduled, not spec', () => {
    const spec = { replicas: 100 } // should be ignored
    const status = { desiredNumberScheduled: 5, numberReady: 5 }
    const items = computeDaemonSetKpis(spec, status)
    const nodesCard = items.find(i => i.label === 'Nodes Ready')
    expect(nodesCard?.value).toBe('5/5')
  })

  test('unavailable card present with alert when > 0', () => {
    const spec = {}
    const status = {
      desiredNumberScheduled: 5,
      numberReady: 3,
      numberUnavailable: 2,
    }
    const items = computeDaemonSetKpis(spec, status)
    const unavailCard = items.find(i => i.label === 'Unavailable')
    expect(unavailCard?.value).toBe('2')
    expect(unavailCard?.alert).toBe(true)
  })
})

// =============================================================================
// computeReplicaSetKpis tests
// =============================================================================

describe('computeReplicaSetKpis', () => {
  test('fullyLabeled shown', () => {
    const spec = { replicas: 3 }
    const status = { readyReplicas: 3, fullyLabeledReplicas: 3 }
    const items = computeReplicaSetKpis(spec, status)
    const fullyCard = items.find(i => i.label === 'Fully Labeled')
    expect(fullyCard?.value).toBe('3')
  })

  test('no owner card', () => {
    const spec = { replicas: 3 }
    const status = { readyReplicas: 3 }
    const items = computeReplicaSetKpis(spec, status)
    expect(items.find(i => i.label === 'Owner')).toBeUndefined()
    expect(items.find(i => i.label === 'OwnerReferences')).toBeUndefined()
  })

  test('includes Ready and Available cards', () => {
    const spec = { replicas: 3 }
    const status = { readyReplicas: 2, availableReplicas: 2 }
    const items = computeReplicaSetKpis(spec, status)
    expect(items.find(i => i.label === 'Ready')).toBeDefined()
    expect(items.find(i => i.label === 'Available')).toBeDefined()
  })
})

// =============================================================================
// computeJobKpis tests
// =============================================================================

describe('computeJobKpis', () => {
  test('failed > 0 produces alert card', () => {
    const spec = { parallelism: 2 }
    const status = { active: 0, succeeded: 8, failed: 1 }
    const items = computeJobKpis(spec, status)
    const failedCard = items.find(i => i.label === 'Failed')
    expect(failedCard?.value).toBe('1')
    expect(failedCard?.alert).toBe(true)
    expect(failedCard?.valueClass).toBe('text-status-error')
  })

  test('failed=0 produces non-alert card', () => {
    const spec = { parallelism: 2 }
    const status = { active: 0, succeeded: 9, failed: 0 }
    const items = computeJobKpis(spec, status)
    const failedCard = items.find(i => i.label === 'Failed')
    expect(failedCard?.value).toBe('0')
    expect(failedCard?.alert).toBeUndefined()
  })

  test('completions absent when spec.completions null', () => {
    const spec = { parallelism: 2, completions: null }
    const status = { active: 0, succeeded: 5, startTime: '2026-01-01T10:00:00Z', completionTime: '2026-01-01T10:01:00Z' }
    const items = computeJobKpis(spec, status)
    expect(items.find(i => i.label === 'Completions')).toBeUndefined()
  })

  test('completions present when spec.completions set', () => {
    const spec = { parallelism: 2, completions: 10 }
    const status = { active: 0, succeeded: 10 }
    const items = computeJobKpis(spec, status)
    const completionCard = items.find(i => i.label === 'Completions')
    expect(completionCard?.value).toBe('10/10')
  })

  test('duration shows (running) when completionTime absent', () => {
    const now = Date.now()
    vi.spyOn(Date, 'now').mockReturnValue(now)
    const spec = { parallelism: 2 }
    const startTime = new Date(now - 2 * 60 * 1000).toISOString()
    const status = { active: 1, succeeded: 0, startTime }
    const items = computeJobKpis(spec, status)
    const durationCard = items.find(i => i.label === 'Duration')
    expect(durationCard?.value).toBe('2m 0s (running)')
    expect(durationCard?.small).toBe(true)
    vi.restoreAllMocks()
  })

  test('duration formats correctly for completed job', () => {
    const spec = { parallelism: 2 }
    const status = {
      active: 0,
      succeeded: 5,
      startTime: '2026-01-01T10:00:00Z',
      completionTime: '2026-01-01T10:05:30Z',
    }
    const items = computeJobKpis(spec, status)
    const durationCard = items.find(i => i.label === 'Duration')
    expect(durationCard?.value).toBe('5m 30s')
    expect(durationCard?.small).toBe(true)
  })

  test('activeDeadline card absent when not set', () => {
    const spec = { parallelism: 2 }
    const status = { active: 0, succeeded: 5 }
    const items = computeJobKpis(spec, status)
    expect(items.find(i => i.label === 'Deadline')).toBeUndefined()
  })

  test('activeDeadline card present when set', () => {
    const spec = { parallelism: 2, activeDeadlineSeconds: 600 }
    const status = { active: 0, succeeded: 5 }
    const items = computeJobKpis(spec, status)
    const deadlineCard = items.find(i => i.label === 'Deadline')
    expect(deadlineCard?.value).toBe('600s')
    expect(deadlineCard?.small).toBe(true)
  })

  test('includes backoffLimit when set', () => {
    const spec = { parallelism: 2, backoffLimit: 3 }
    const status = { active: 0, succeeded: 5 }
    const items = computeJobKpis(spec, status)
    const backoffCard = items.find(i => i.label === 'Backoff Limit')
    expect(backoffCard?.value).toBe('3')
  })

  test('backoffLimit absent when not set', () => {
    const spec = { parallelism: 2 }
    const status = { active: 0, succeeded: 5 }
    const items = computeJobKpis(spec, status)
    expect(items.find(i => i.label === 'Backoff Limit')).toBeUndefined()
  })

  test('always includes Parallelism', () => {
    const spec = { parallelism: 4 }
    const status = { active: 0, succeeded: 0 }
    const items = computeJobKpis(spec, status)
    const parallelCard = items.find(i => i.label === 'Parallelism')
    expect(parallelCard?.value).toBe('4')
  })

  test('defaults parallelism to 1', () => {
    const spec = {}
    const status = { active: 0, succeeded: 0 }
    const items = computeJobKpis(spec, status)
    const parallelCard = items.find(i => i.label === 'Parallelism')
    expect(parallelCard?.value).toBe('1')
  })
})

// =============================================================================
// computeCronJobKpis tests
// =============================================================================

describe('computeCronJobKpis', () => {
  test('suspend=true uses warning color', () => {
    const spec = { suspend: true }
    const status = {}
    const items = computeCronJobKpis(spec, status)
    const suspendCard = items.find(i => i.label === 'Suspend')
    expect(suspendCard?.value).toBe('Yes')
    expect(suspendCard?.valueClass).toBe('text-status-warning')
  })

  test('suspend=false uses success color', () => {
    const spec = { suspend: false }
    const status = {}
    const items = computeCronJobKpis(spec, status)
    const suspendCard = items.find(i => i.label === 'Suspend')
    expect(suspendCard?.value).toBe('No')
    expect(suspendCard?.valueClass).toBe('text-status-success')
  })

  test('lastSuccessful card absent when missing', () => {
    const spec = {}
    const status = {}
    const items = computeCronJobKpis(spec, status)
    expect(items.find(i => i.label === 'Last Successful')).toBeUndefined()
  })

  test('lastSuccessful card present when provided', () => {
    const spec = {}
    const status = { lastSuccessfulTime: '2026-03-19T09:30:00Z' }
    const items = computeCronJobKpis(spec, status)
    const lastSuccessCard = items.find(i => i.label === 'Last Successful')
    expect(lastSuccessCard?.value).toBe('1h ago')
    expect(lastSuccessCard?.small).toBe(true)
  })

  test('schedule renders as chip not scalar value', () => {
    const spec = { schedule: '*/15 * * * *' }
    const status = {}
    const items = computeCronJobKpis(spec, status)
    const scheduleCard = items.find(i => i.label === 'Schedule')
    expect(scheduleCard?.chips).toEqual(['*/15 * * * *'])
    expect(scheduleCard?.value).toBeUndefined()
  })

  test('schedule absent when empty', () => {
    const spec = { schedule: '' }
    const status = {}
    const items = computeCronJobKpis(spec, status)
    expect(items.find(i => i.label === 'Schedule')).toBeUndefined()
  })

  test('active jobs from status.active array length', () => {
    const spec = {}
    const status = { active: [{ name: 'job1' }, { name: 'job2' }] }
    const items = computeCronJobKpis(spec, status)
    const activeCard = items.find(i => i.label === 'Active Jobs')
    expect(activeCard?.value).toBe('2')
    expect(activeCard?.valueClass).toBe('text-status-success')
  })

  test('active jobs returns 0 when none running', () => {
    const spec = {}
    const status = { active: [] }
    const items = computeCronJobKpis(spec, status)
    const activeCard = items.find(i => i.label === 'Active Jobs')
    expect(activeCard?.value).toBe('0')
    expect(activeCard?.valueClass).toBeUndefined()
  })

  test('defaults concurrency policy', () => {
    const spec = {}
    const status = {}
    const items = computeCronJobKpis(spec, status)
    const concCard = items.find(i => i.label === 'Concurrency')
    expect(concCard?.value).toBe('Allow')
  })

  test('displays history limits', () => {
    const spec = { successfulJobsHistoryLimit: 5, failedJobsHistoryLimit: 2 }
    const status = {}
    const items = computeCronJobKpis(spec, status)
    const historyCard = items.find(i => i.label === 'History')
    expect(historyCard?.value).toBe('5 / 2')
    expect(historyCard?.sub).toBe('success / failed')
  })

  test('includes lastSchedule when present', () => {
    const spec = {}
    const status = { lastScheduleTime: '2026-03-19T10:28:00Z' }
    const items = computeCronJobKpis(spec, status)
    const lastSchedCard = items.find(i => i.label === 'Last Schedule')
    expect(lastSchedCard?.value).toBe('2m ago')
    expect(lastSchedCard?.small).toBe(true)
  })

  test('always includes Suspend and Active Jobs and Concurrency and History', () => {
    const spec = {}
    const status = {}
    const items = computeCronJobKpis(spec, status)
    expect(items.find(i => i.label === 'Suspend')).toBeDefined()
    expect(items.find(i => i.label === 'Active Jobs')).toBeDefined()
    expect(items.find(i => i.label === 'Concurrency')).toBeDefined()
    expect(items.find(i => i.label === 'History')).toBeDefined()
  })
})
