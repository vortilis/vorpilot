/**
 * useKubeconfigLoadProblem.test.ts — why the Desktop's kubeconfig files do not
 * load: asked of Go only on Desktop and only while the list is live, with or
 * without clusters listed (files broken while clusters are listed), again when
 * the list changes, when the window regains focus and on refresh(); once for
 * all its users (still for the others when the first one goes); kept while
 * the list reconnects (an answer arriving then taken); a stale answer
 * dropped. And the placeholder shown with no cluster says it only when no
 * cluster is listed, with the ways to Settings and the Kubeconfig page; with
 * the files loading and no cluster listed it offers the add-from-cloud
 * wizard, on Desktop only; a server's empty list says who gives access.
 */
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { defineComponent, h, nextTick, reactive } from 'vue'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import ClusterPlaceholder from '../ClusterPlaceholder.vue'
import { useKubeconfigLoadProblem, type KubeconfigLoadProblemState } from '../useKubeconfigLoadProblem'

// A mounted probe keeps its focus listener and store watcher: each test's go.
enableAutoUnmount(afterEach)

const KubeconfigLoadProblem = vi.fn<() => Promise<string>>()
vi.mock('../../../../wailsjs/go/backend/ScoutBackend', () => ({
  KubeconfigLoadProblem: () => KubeconfigLoadProblem(),
}))

const store = reactive({ status: 'live', clusters: [] as { context: string }[] })
vi.mock('@/stores/clustersStore', () => ({ useClustersStore: () => store }))

const routerPush = vi.fn()
vi.mock('vue-router', () => ({ useRouter: () => ({ push: routerPush }) }))

const PROBLEM = '/u/.kube/a.yaml: user "dev" is defined more than once in this file'

/** Mounts a component exposing the composable's problem as its text; state gets the composable. */
function mountProbe(state?: { current?: KubeconfigLoadProblemState }) {
  return mount(defineComponent({
    setup() {
      const shared = useKubeconfigLoadProblem()
      if (state) state.current = shared
      return () => h('p', shared.problem.value)
    },
  }))
}

describe('useKubeconfigLoadProblem', () => {
  beforeEach(() => {
    ;(window as unknown as { go?: object }).go = {}
    store.status = 'live'
    store.clusters = []
    KubeconfigLoadProblem.mockReset().mockResolvedValue(PROBLEM)
    routerPush.mockReset()
  })

  afterEach(() => {
    delete (window as unknown as { go?: object }).go
  })

  it('asks Go with no cluster listed, and again when clusters arrive', async () => {
    const wrapper = mountProbe()
    await flushPromises()
    expect(wrapper.text()).toBe(PROBLEM)

    KubeconfigLoadProblem.mockResolvedValue('')
    store.clusters = [{ context: 'prod' }]
    await flushPromises()
    expect(wrapper.text()).toBe('')
    expect(KubeconfigLoadProblem).toHaveBeenCalledTimes(2)
  })

  it('tells files broken while clusters are listed', async () => {
    store.clusters = [{ context: 'prod' }]
    const state: { current?: KubeconfigLoadProblemState } = {}
    const wrapper = mountProbe(state)
    await flushPromises()
    expect(wrapper.text()).toBe(PROBLEM)
    expect(state.current!.noClusters.value).toBe(false)
  })

  it('asks again on refresh, as when the cluster switcher opens', async () => {
    const state: { current?: KubeconfigLoadProblemState } = {}
    const wrapper = mountProbe(state)
    await flushPromises()
    KubeconfigLoadProblem.mockResolvedValue('')
    state.current!.refresh()
    await flushPromises()
    expect(wrapper.text()).toBe('')
  })

  it('asks nothing while the list is loading', async () => {
    store.status = 'loading'
    mountProbe()
    await flushPromises()
    expect(KubeconfigLoadProblem).not.toHaveBeenCalled()
  })

  it('asks nothing off Desktop', async () => {
    delete (window as unknown as { go?: object }).go
    const state: { current?: KubeconfigLoadProblemState } = {}
    const wrapper = mountProbe(state)
    state.current!.refresh()
    await flushPromises()
    expect(KubeconfigLoadProblem).not.toHaveBeenCalled()
    expect(wrapper.text()).toBe('')
  })

  it('keeps the last answer while the list reconnects', async () => {
    const wrapper = mountProbe()
    await flushPromises()
    store.status = 'loading'
    await flushPromises()
    expect(wrapper.text()).toBe(PROBLEM)
    expect(KubeconfigLoadProblem).toHaveBeenCalledTimes(1)
  })

  it('takes an answer that arrives while the list reconnects', async () => {
    let answer: (value: string) => void = () => {}
    KubeconfigLoadProblem.mockImplementationOnce(() => new Promise(resolve => { answer = resolve }))
    const wrapper = mountProbe()
    store.status = 'loading'
    await flushPromises()
    answer(PROBLEM)
    await flushPromises()
    expect(wrapper.text()).toBe(PROBLEM)
  })

  it('keeps working for the components left when the first one goes', async () => {
    const first = mountProbe()
    const second = mountProbe()
    await flushPromises()
    first.unmount()

    KubeconfigLoadProblem.mockResolvedValue('')
    store.clusters = [{ context: 'prod' }]
    await flushPromises()
    expect(second.text()).toBe('')

    KubeconfigLoadProblem.mockResolvedValue(PROBLEM)
    window.dispatchEvent(new Event('focus'))
    await flushPromises()
    expect(second.text()).toBe(PROBLEM)
  })

  it('asks once for every component using it', async () => {
    const first = mountProbe()
    const second = mountProbe()
    await flushPromises()
    expect(first.text()).toBe(PROBLEM)
    expect(second.text()).toBe(PROBLEM)
    expect(KubeconfigLoadProblem).toHaveBeenCalledTimes(1)
  })

  it('asks again when the window regains focus, as after fixing the file', async () => {
    const wrapper = mountProbe()
    await flushPromises()
    KubeconfigLoadProblem.mockResolvedValue('')
    window.dispatchEvent(new Event('focus'))
    await flushPromises()
    expect(wrapper.text()).toBe('')
  })

  it('drops an answer a newer question overtook', async () => {
    let answerFirst: (value: string) => void = () => {}
    KubeconfigLoadProblem.mockImplementationOnce(() => new Promise(resolve => { answerFirst = resolve }))
    KubeconfigLoadProblem.mockResolvedValueOnce('')
    const wrapper = mountProbe()
    window.dispatchEvent(new Event('focus'))
    await flushPromises()
    answerFirst(PROBLEM)
    await flushPromises()
    expect(wrapper.text()).toBe('')
  })
})

describe('ClusterPlaceholder', () => {
  beforeEach(() => {
    ;(window as unknown as { go?: object }).go = {}
    store.status = 'live'
    store.clusters = []
    KubeconfigLoadProblem.mockReset()
    routerPush.mockReset()
  })

  afterEach(() => {
    delete (window as unknown as { go?: object }).go
  })

  it('says why no cluster is listed and leads to Settings and the Kubeconfig page', async () => {
    KubeconfigLoadProblem.mockResolvedValue(PROBLEM)
    const wrapper = mount(ClusterPlaceholder)
    await flushPromises()
    const panel = wrapper.find('[data-testid="kubeconfig-load-problem"]')
    expect(panel.text()).toContain('The kubeconfig does not load')
    expect(panel.text()).toContain(PROBLEM)

    await wrapper.find('[data-testid="kubeconfig-load-problem-settings"]').trigger('click')
    expect(routerPush).toHaveBeenLastCalledWith('/settings')
    await wrapper.find('[data-testid="kubeconfig-load-problem-page"]').trigger('click')
    expect(routerPush).toHaveBeenLastCalledWith('/kubeconfig')
  })

  it('asks to select a cluster when clusters are listed, broken files or not', async () => {
    KubeconfigLoadProblem.mockResolvedValue(PROBLEM)
    store.clusters = [{ context: 'prod' }]
    const wrapper = mount(ClusterPlaceholder)
    await flushPromises()
    expect(wrapper.find('[data-testid="kubeconfig-load-problem"]').exists()).toBe(false)
    expect(wrapper.text()).toContain('Select a cluster')
  })

  it('offers the add-from-cloud wizard when the kubeconfig loads but lists no cluster', async () => {
    KubeconfigLoadProblem.mockResolvedValue('')
    const wrapper = mount(ClusterPlaceholder)
    await flushPromises()
    await nextTick()
    expect(wrapper.find('[data-testid="kubeconfig-load-problem"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="no-clusters"]').text()).toContain('No cluster yet')
    await wrapper.find('[data-testid="no-clusters-add-from-cloud"]').trigger('click')
    expect(routerPush).toHaveBeenLastCalledWith('/kubeconfig/cloud')
  })

  it('says who gives access when a server lists no cluster, and offers no wizard', async () => {
    delete (window as unknown as { go?: object }).go
    const wrapper = mount(ClusterPlaceholder)
    await flushPromises()
    expect(wrapper.find('[data-testid="no-clusters-add-from-cloud"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="no-clusters-server"]').text()).toContain('an administrator connects them or gives you access')
    expect(wrapper.text()).not.toContain('Select a cluster')

    store.clusters = [{ context: 'prod' }]
    await nextTick()
    expect(wrapper.text()).toContain('Select a cluster')
  })

  it('does not call the list empty while a server still loads it', async () => {
    delete (window as unknown as { go?: object }).go
    store.status = 'loading'
    const wrapper = mount(ClusterPlaceholder)
    await flushPromises()
    expect(wrapper.find('[data-testid="no-clusters-server"]').exists()).toBe(false)
  })
})
