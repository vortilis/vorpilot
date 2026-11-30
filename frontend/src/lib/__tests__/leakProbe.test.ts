/**
 * leakProbe.test.ts — window.__vorpLeakProbe() reports the counters of
 * the frontend's long-lived objects from the live stores; Monaco only once
 * its chunk registered itself (the probe never loads the editor), and a store
 * the app has not created is counted as empty, never created by the probe.
 */
import { describe, it, expect, beforeEach, vi } from 'vitest'
import { createPinia, getActivePinia, setActivePinia } from 'pinia'
import { installLeakProbe, registerMonacoForProbe } from '../leakProbe'
import { useClusterCacheStore } from '@/stores/clusterCache'
import { useBottomPanelStore } from '@/stores/bottomPanelStore'

const deps = { keyboardLayers: () => 7, mountedPanelTabs: () => 2 }

describe('leakProbe', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
  })

  it('reports counters from the stores and the injected counters', () => {
    installLeakProbe(deps)
    const cache = useClusterCacheStore()
    cache.getOrCreateCluster('c1', 'c1')
    cache.getResourceSlot('c1', 'core/v1/pods/ns:*').data = [{ uid: 'a' }, { uid: 'b' }]
    cache.setSlotSubscription('c1', 'core/v1/pods/ns:*', vi.fn())
    cache.getResourceSlot('c1', 'core/v1/nodes/cluster')

    const report = window.__vorpLeakProbe!()

    expect(report.keyboardLayers).toBe(7)
    expect(report.panel).toEqual({ openTabs: 0, mountedTabs: 2 })
    expect(report.cache).toEqual([{ clusterId: 'c1', active: 1, released: 1, items: 2 }])
    expect(report.terminals).toBe(0)
    expect(report.logsTerminals).toBe(0)
    expect(report.execSessions).toBe(0)
    expect(report.shellSessions).toBe(0)
  })

  it('never creates a store (outside a component one injecting the scout client would throw)', () => {
    installLeakProbe(deps)
    expect(() => window.__vorpLeakProbe!()).not.toThrow()
    const created = Object.keys(getActivePinia()!.state.value)
    expect(created).toEqual([])

    useBottomPanelStore().tabs.push({ id: 'tab-1', type: 'shell', title: 'shell' } as never)
    expect(window.__vorpLeakProbe!().panel.openTabs).toBe(1)
  })

  it('counts Monaco only after its chunk registered itself', () => {
    installLeakProbe(deps)
    expect(window.__vorpLeakProbe!().monaco).toBeNull()

    registerMonacoForProbe({
      editor: { getModels: () => [1, 2, 3], getEditors: () => [1], getDiffEditors: () => [] },
    } as never)

    expect(window.__vorpLeakProbe!().monaco).toEqual({ models: 3, editors: 1, diffEditors: 0 })
  })
})
