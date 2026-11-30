/**
 * useHelmUpdates.test.ts — the report's updates: nothing is asked without
 * sources, each distinct chart, version and project is asked once, rows find
 * their update by them, the call stops when the view goes away, and nothing
 * is asked while the table still fills its rows in.
 */
import { describe, expect, it, vi, beforeEach } from 'vitest'
import { effectScope, ref, type Ref } from 'vue'
import { flushPromises } from '@vue/test-utils'
import type { HelmReleaseSummary } from '@/services/adapters/types-helm'
import { useHelmUpdates } from '../useHelmUpdates'

const listHelmSources = vi.fn()
const getHelmChartUpdates = vi.fn()
vi.mock('@/services/scoutClient', () => ({
  useScoutClient: () => ({ listHelmSources, getHelmChartUpdates }),
}))

function row(name: string, chart: string, chartVersion: string): HelmReleaseSummary {
  return { name, namespace: 'apps', revision: 1, status: 'deployed', chart, chartVersion, appVersion: '', updated: '', description: '' }
}

/** The composable in a scope of its own, as a view's setup runs it. */
function mounted(rows: Ref<HelmReleaseSummary[]>) {
  const scope = effectScope()
  const u = scope.run(() => useHelmUpdates(rows))!
  return { u, stop: () => scope.stop() }
}

describe('useHelmUpdates', () => {
  beforeEach(() => {
    listHelmSources.mockReset()
    getHelmChartUpdates.mockReset()
  })

  it('asks nothing without sources', async () => {
    listHelmSources.mockResolvedValue({ sources: [], outboundEnabled: false })
    const { u, stop } = mounted(ref([row('a', 'web', '1.0.0')]))
    await flushPromises()
    expect(u.enabled.value).toBe(false)
    expect(getHelmChartUpdates).not.toHaveBeenCalled()
    stop()
  })

  it('asks each distinct chart once and maps rows to their update', async () => {
    listHelmSources.mockResolvedValue({ sources: [{ name: 's', kind: 'http', url: 'https://x', origin: 'server' }], outboundEnabled: true })
    getHelmChartUpdates.mockResolvedValue({
      updates: [{ name: 'web', version: '1.0.0', source: 's', latest: '1.2.0', latestAppVersion: '', newerCount: 2, ambiguous: false }],
      errors: [],
    })
    const rows = [row('a', 'web', '1.0.0'), row('b', 'web', '1.0.0'), row('c', 'db', '')]
    const { u, stop } = mounted(ref(rows))
    await flushPromises()
    expect(getHelmChartUpdates).toHaveBeenCalledWith([{ name: 'web', version: '1.0.0', home: '', sources: [] }], expect.any(AbortSignal))
    expect(u.updateOf(rows[1])?.latest).toBe('1.2.0')
    expect(u.updateOf(rows[2])).toBeUndefined()
    expect(u.outdatedCount.value).toBe(1)
    const signal = getHelmChartUpdates.mock.calls[0][1] as AbortSignal
    expect(signal.aborted).toBe(false)
    stop() // the view goes away: the call stops
    expect(signal.aborted).toBe(true)
  })

  it('asks separately about charts of one name and version from different projects', async () => {
    listHelmSources.mockResolvedValue({ sources: [{ name: 's', kind: 'http', url: 'https://x', origin: 'server' }], outboundEnabled: true })
    getHelmChartUpdates.mockResolvedValue({
      updates: [
        { name: 'web', version: '1.0.0', source: 's', latest: '1.2.0', latestAppVersion: '', newerCount: 1, ambiguous: false },
        { name: 'web', version: '1.0.0', source: '', latest: '', latestAppVersion: '', newerCount: 0, ambiguous: false },
      ],
      errors: [],
    })
    const rows = [
      { ...row('a', 'web', '1.0.0'), chartHome: 'https://web.example.org' },
      { ...row('b', 'web', '1.0.0'), chartHome: 'https://other.example.org' },
    ]
    const { u, stop } = mounted(ref(rows))
    await flushPromises()
    expect(getHelmChartUpdates.mock.calls[0][0]).toHaveLength(2)
    expect(u.updateOf(rows[0])?.latest).toBe('1.2.0')
    expect(u.updateOf(rows[1])?.latest).toBe('')
    stop()
  })

  it('waits for the table to fill its rows in, then asks once', async () => {
    listHelmSources.mockResolvedValue({ sources: [{ name: 's', kind: 'http', url: 'https://x', origin: 'server' }], outboundEnabled: true })
    getHelmChartUpdates.mockResolvedValue({ updates: [], errors: [] })
    const rows = ref([row('a', '', '')])
    const filling = ref(true)
    const scope = effectScope()
    scope.run(() => useHelmUpdates(rows, filling))
    await flushPromises()
    rows.value = [row('a', 'web', '1.0.0')] // one chunk in
    await flushPromises()
    expect(listHelmSources).not.toHaveBeenCalled()
    filling.value = false
    await flushPromises()
    expect(getHelmChartUpdates).toHaveBeenCalledTimes(1)
    expect(getHelmChartUpdates.mock.calls[0][0]).toEqual([{ name: 'web', version: '1.0.0', home: '', sources: [] }])
    scope.stop()
  })
})
