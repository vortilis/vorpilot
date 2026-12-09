/**
 * useKubeconfigView.test.ts — the kubeconfig page's loading: a load on mount;
 * focus, a catalog change and a connection recovery merged into one reload
 * (focus throttled); an answer to an older request dropped; reloads paused
 * while inactive and caught up once back; listeners and the timer gone with
 * the page.
 */
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { defineComponent, h, nextTick, reactive, ref } from 'vue'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { FOCUS_THROTTLE_MS, RELOAD_DELAY_MS, useKubeconfigView } from '../useKubeconfigView'

const GetKubeconfigView = vi.fn()
vi.mock('../../../../wailsjs/go/backend/ScoutBackend', () => ({
  GetKubeconfigView: () => GetKubeconfigView(),
}))

const catalog = reactive({ clusters: [] as { context: string; server: string; status: string; namespace?: string }[] })
vi.mock('@/stores/clustersStore', () => ({
  useClustersStore: () => catalog,
}))

let state: ReturnType<typeof useKubeconfigView>
const Host = defineComponent({
  setup() {
    state = useKubeconfigView()
    return () => h('div')
  },
})

function modelNamed(name: string) {
  return { files: [], contexts: [], clusters: [], users: [], problems: [], currentContext: name, loadFails: false, partial: false }
}

describe('useKubeconfigView', () => {
  let wrapper: VueWrapper | null = null

  beforeEach(() => {
    vi.useFakeTimers()
    GetKubeconfigView.mockReset().mockResolvedValue(modelNamed('a'))
    catalog.clusters = []
  })

  afterEach(() => {
    wrapper?.unmount()
    wrapper = null
    vi.useRealTimers()
  })

  it('loads on mount', async () => {
    wrapper = mount(Host)
    await flushPromises()
    expect(GetKubeconfigView).toHaveBeenCalledTimes(1)
    expect(state.view.value?.currentContext).toBe('a')
    expect(state.loading.value).toBe(false)
  })

  it('merges focus, a catalog change and a recovery into one reload', async () => {
    wrapper = mount(Host)
    await flushPromises()
    window.dispatchEvent(new Event('focus'))
    catalog.clusters = [{ context: 'x', server: 'https://x', status: 'CLUSTER_STATUS_HEALTHY' }]
    await nextTick()
    window.dispatchEvent(new CustomEvent('vorp:connection-recover', { detail: { reason: 'wake' } }))
    vi.advanceTimersByTime(RELOAD_DELAY_MS)
    await flushPromises()
    expect(GetKubeconfigView).toHaveBeenCalledTimes(2)
  })

  it('throttles focus', async () => {
    wrapper = mount(Host)
    await flushPromises()
    window.dispatchEvent(new Event('focus'))
    vi.advanceTimersByTime(RELOAD_DELAY_MS)
    await flushPromises()
    window.dispatchEvent(new Event('focus'))
    vi.advanceTimersByTime(RELOAD_DELAY_MS)
    await flushPromises()
    expect(GetKubeconfigView).toHaveBeenCalledTimes(2)
    vi.advanceTimersByTime(FOCUS_THROTTLE_MS)
    window.dispatchEvent(new Event('focus'))
    vi.advanceTimersByTime(RELOAD_DELAY_MS)
    await flushPromises()
    expect(GetKubeconfigView).toHaveBeenCalledTimes(3)
  })

  it('drops an answer to an older request', async () => {
    let resolveSlow: (v: unknown) => void = () => {}
    GetKubeconfigView
      .mockReset()
      .mockReturnValueOnce(new Promise(resolve => { resolveSlow = resolve }))
      .mockResolvedValueOnce(modelNamed('new'))
    wrapper = mount(Host)
    await state.reload()
    resolveSlow(modelNamed('old'))
    await flushPromises()
    expect(state.view.value?.currentContext).toBe('new')
  })

  it('keeps the model and reports a failed reload', async () => {
    wrapper = mount(Host)
    await flushPromises()
    GetKubeconfigView.mockRejectedValueOnce(new Error('boom'))
    await state.reload()
    expect(state.error.value).toContain('boom')
    expect(state.view.value?.currentContext).toBe('a')
  })

  it('pauses while inactive and reloads once back if a reason came meanwhile', async () => {
    const active = ref(true)
    wrapper = mount(defineComponent({ setup() { state = useKubeconfigView(active); return () => h('div') } }))
    await flushPromises()
    active.value = false
    catalog.clusters = [{ context: 'y', server: 'https://y', status: 'CLUSTER_STATUS_HEALTHY' }]
    await nextTick()
    window.dispatchEvent(new Event('focus'))
    vi.advanceTimersByTime(RELOAD_DELAY_MS)
    await flushPromises()
    expect(GetKubeconfigView).toHaveBeenCalledTimes(1)
    active.value = true
    await nextTick()
    vi.advanceTimersByTime(RELOAD_DELAY_MS)
    await flushPromises()
    expect(GetKubeconfigView).toHaveBeenCalledTimes(2)
  })

  it('stops listening when the page goes', async () => {
    wrapper = mount(Host)
    await flushPromises()
    window.dispatchEvent(new Event('focus'))
    wrapper.unmount()
    wrapper = null
    vi.advanceTimersByTime(RELOAD_DELAY_MS)
    window.dispatchEvent(new CustomEvent('vorp:connection-recover', { detail: { reason: 'visible' } }))
    vi.advanceTimersByTime(RELOAD_DELAY_MS)
    await flushPromises()
    expect(GetKubeconfigView).toHaveBeenCalledTimes(1)
  })
})
