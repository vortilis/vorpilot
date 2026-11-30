/**
 * HelmHookDiagnostics.test.ts — a hook's events and log tail: a Job hook reads
 * its pods' logs (terminated included) with the pod named, keeps only the
 * last lines, skips stream markers, and closes both streams on unmount.
 */
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import type { EventEntryCallback, LogEntryCallback } from '@/services/adapters/types-sessions'
import type { HelmHook } from '@/services/adapters/types-helm'
import HelmHookDiagnostics from '../HelmHookDiagnostics.vue'

const stopEvents = vi.fn()
const stopLogs = vi.fn()
let onEvent: EventEntryCallback = () => {}
let onLog: LogEntryCallback = () => {}
const watchResourceEvents = vi.fn((_req: unknown, cb: EventEntryCallback) => { onEvent = cb; return stopEvents })
const watchControllerLogs = vi.fn((_req: unknown, cb: LogEntryCallback) => { onLog = cb; return stopLogs })
vi.mock('@/services/scoutClient', () => ({
  useScoutClient: () => ({ watchResourceEvents, watchControllerLogs }),
}))

const hook = {
  name: 'migrate', kind: 'Job', namespace: 'apps', path: 'c/templates/job.yaml', events: ['pre-upgrade'], weight: 0,
  deletePolicies: [], lastRun: { started: '', completed: '', phase: 'Failed' },
} as HelmHook

describe('HelmHookDiagnostics', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  it('reads the Job hook events and its pods logs, then stops both', async () => {
    const wrapper = mount(HelmHookDiagnostics, { props: { cluster: 'c1', hook } })
    expect(watchResourceEvents.mock.calls[0][0]).toMatchObject({ resourceType: 'batch.jobs', resourceName: 'migrate', namespace: 'apps' })
    expect(watchControllerLogs.mock.calls[0][0]).toMatchObject({ controllerType: 'Job', controllerName: 'migrate', includeTerminated: true, follow: false })
    onEvent({ type: 'Warning', reason: 'BackoffLimitExceeded', message: 'Job has reached the specified backoff limit', count: 1 })
    onEvent({ streamEventType: 'RECONNECTED', type: '', reason: '', message: 'ignored', count: 0 })
    onLog({ message: 'connection refused', podName: 'migrate-x' })
    onLog({ message: 'marker', eventType: 'CLOSED' } as never)
    await flushPromises()
    const text = wrapper.text()
    expect(text).toContain('BackoffLimitExceeded')
    expect(text).not.toContain('ignored')
    expect(text).toContain('[migrate-x] connection refused')
    expect(text).not.toContain('marker')
    wrapper.unmount()
    expect(stopEvents).toHaveBeenCalled()
    expect(stopLogs).toHaveBeenCalled()
  })

  it('keeps only the last lines', async () => {
    const wrapper = mount(HelmHookDiagnostics, { props: { cluster: 'c1', hook } })
    for (let i = 0; i < 60; i++) onLog({ message: `line ${i}` })
    await flushPromises()
    expect(wrapper.text()).not.toContain('line 9\n')
    expect(wrapper.text()).toContain('line 59')
    expect(wrapper.text()).not.toMatch(/line 0\b/)
    wrapper.unmount()
  })
})
