/**
 * compareView.test.ts — the compare page (both sides read once, a side that
 * cannot be read says why while the other still shows, the toggles re-render
 * without new reads, Swap exchanges the sides in the URL) and the "Compare
 * with…" dialog (starts on the source, needs another target, a cluster-scoped
 * type has no namespace, suggestions from list reads).
 */
import { describe, it, expect, vi, beforeEach } from 'vitest'
import { defineComponent, h, ref } from 'vue'
import { mount, flushPromises } from '@vue/test-utils'
import { setActivePinia, createPinia } from 'pinia'
import { createRouter, createMemoryHistory } from 'vue-router'
import { ConnectError, Code } from '@connectrpc/connect'

const client = vi.hoisted(() => ({ getManifest: vi.fn(), listResources: vi.fn() }))
vi.mock('@/services/scoutClient', () => ({ isWailsMode: false, useScoutClient: () => client }))
vi.mock('@/composables/keyboard/useDialogKeyboard', () => ({ useDialogKeyboard: () => ({ dialogRef: ref(null) }) }))
vi.mock('@/stores/subscriptionDebugStore', () => ({
  useSubscriptionDebugStore: () => ({ reportEvent: vi.fn(), reportSubscribe: vi.fn(), confirmUnsubscribe: vi.fn() }),
}))
// Monaco is not under test: the stub shows the two texts it is given.
vi.mock('@/components/ReadOnlyDiff.vue', () => ({
  default: defineComponent({
    props: { original: String, modified: String },
    setup: (props) => () => h('pre', { 'data-testid': 'diff' }, `${props.original}|||${props.modified}`),
  }),
}))

import CompareView from '../CompareView.vue'
import CompareWithDialog from '@/components/CompareWithDialog.vue'
import { compareQuery } from '@/lib/resourceCompare'

const slot = { template: '<div><slot /></div>' }
// SearchSelect has its own test: here an input carries the value, and the
// options it was given show as <option>s.
const SearchSelectStub = defineComponent({
  inheritAttrs: false,
  props: { modelValue: String, options: Array },
  emits: ['update:modelValue'],
  setup: (props, { emit, attrs }) => () => h('div', [
    h('input', { 'data-testid': attrs['data-testid'], value: props.modelValue, onInput: (e: Event) => emit('update:modelValue', (e.target as HTMLInputElement).value) }),
    ...((props.options ?? []) as { value: string }[]).map(o => h('option', { value: o.value })),
  ]),
})
const stubs = {
  Dialog: slot, DialogContent: slot, DialogHeader: slot, DialogTitle: slot, DialogDescription: slot, DialogFooter: slot,
  SearchSelect: SearchSelectStub,
}
const left = { clusterId: 'staging', resourceType: 'apps.deployments', namespace: 'web', name: 'api' }
const right = { clusterId: 'prod', resourceType: 'apps.deployments', namespace: 'web', name: 'api' }

function manifest(replicas: number) {
  return { manifest: JSON.stringify({ kind: 'Deployment', metadata: { name: 'api', uid: `u-${replicas}` }, spec: { replicas }, status: { ready: replicas } }), resourceVersion: '1' }
}

async function mountPage(query = compareQuery(left, right)) {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [{ path: '/', component: { template: '<div />' } }, { path: '/compare', name: 'compare', component: CompareView }],
  })
  await router.push({ name: 'compare', query })
  await router.isReady()
  const wrapper = mount({ template: '<router-view />' }, { global: { plugins: [router], stubs: { BackButton: true } } })
  await flushPromises()
  return { wrapper, router }
}

beforeEach(() => {
  setActivePinia(createPinia())
  vi.clearAllMocks()
})

describe('CompareView', () => {
  it('reads both sides once; the toggles re-render without new reads', async () => {
    client.getManifest.mockImplementation(async (r: { clusterId: string }) => manifest(r.clusterId === 'staging' ? 2 : 3))
    const { wrapper } = await mountPage()
    expect(client.getManifest).toHaveBeenCalledTimes(2)
    const diff = () => wrapper.get('[data-testid="diff"]').text()
    expect(diff()).toContain('replicas: 2')
    expect(diff()).toContain('replicas: 3')
    expect(diff()).not.toContain('uid')
    expect(diff()).not.toContain('status')
    await wrapper.get('[data-testid="compare-hide-status"]').trigger('click')
    await wrapper.get('[data-testid="compare-hide-server-fields"]').trigger('click')
    expect(diff()).toContain('status')
    expect(diff()).toContain('uid: u-2')
    expect(client.getManifest).toHaveBeenCalledTimes(2)
  })

  it('names a side that cannot be read and still shows the other', async () => {
    client.getManifest.mockImplementation(async (r: { clusterId: string }) => {
      if (r.clusterId === 'prod') throw new ConnectError('deployments "api" not found', Code.NotFound)
      return manifest(2)
    })
    const { wrapper } = await mountPage()
    expect(wrapper.get('[data-testid="compare-right"]').text()).toContain('Not found.')
    expect(wrapper.get('[data-testid="diff"]').text()).toContain('replicas: 2')
  })

  it('says when the two are the same and swaps the sides in the URL', async () => {
    client.getManifest.mockResolvedValue(manifest(2))
    const { wrapper, router } = await mountPage()
    expect(wrapper.get('[data-testid="compare-identical"]').text()).toContain('No differences')
    await wrapper.get('[data-testid="compare-swap"]').trigger('click')
    await flushPromises()
    expect(router.currentRoute.value.query.lc).toBe('prod')
    expect(router.currentRoute.value.query.rc).toBe('staging')
  })

  it('swaps the panes without reading again', async () => {
    client.getManifest.mockImplementation(async (r: { clusterId: string }) => manifest(r.clusterId === 'staging' ? 2 : 3))
    const { wrapper } = await mountPage()
    const [before] = wrapper.get('[data-testid="diff"]').text().split('|||')
    expect(before).toContain('replicas: 2')
    await wrapper.get('[data-testid="compare-swap"]').trigger('click')
    await flushPromises()
    const [after] = wrapper.get('[data-testid="diff"]').text().split('|||')
    expect(after).toContain('replicas: 3')
    expect(client.getManifest).toHaveBeenCalledTimes(2)
  })

  it('explains an incomplete link', async () => {
    const { wrapper } = await mountPage({ lc: 'staging' })
    expect(wrapper.find('[data-testid="compare-invalid"]').exists()).toBe(true)
    expect(client.getManifest).not.toHaveBeenCalled()
  })
})

describe('CompareWithDialog', () => {
  async function open(source = left) {
    const { useClustersStore } = await import('@/stores/clustersStore')
    useClustersStore().clusters = [
      { name: 'staging', server: '', context: 'staging', status: 'CLUSTER_STATUS_HEALTHY' },
      { name: 'prod', server: '', context: 'prod', status: 'CLUSTER_STATUS_HEALTHY' },
    ]
    client.listResources.mockImplementation(async (r: { resourceType: string }) => ({
      items: r.resourceType === 'namespaces' ? [{ metadata: { name: 'web' } }, { metadata: { name: 'jobs' } }] : [{ metadata: { name: 'api' } }, { metadata: { name: 'worker' } }],
    }))
    const wrapper = mount(CompareWithDialog, { props: { open: true, source }, global: { stubs } })
    await flushPromises()
    return wrapper
  }

  it('starts on the source and confirms once another cluster is chosen', async () => {
    const wrapper = await open()
    const confirm = () => wrapper.get('[data-testid="compare-with-confirm"]')
    expect(confirm().attributes('disabled')).toBeDefined()
    expect(wrapper.text()).toContain('Pick another cluster')
    await wrapper.get('[data-testid="compare-with-cluster"]').setValue('prod')
    await flushPromises()
    expect(confirm().attributes('disabled')).toBeUndefined()
    await confirm().trigger('click')
    expect(wrapper.emitted('confirm')?.[0]).toEqual([right])
    expect(wrapper.findAll('option').map(o => o.attributes('value'))).toEqual(expect.arrayContaining(['jobs', 'web', 'api', 'worker']))
  })

  it('has no namespace for a cluster-scoped type', async () => {
    const wrapper = await open({ clusterId: 'staging', resourceType: 'nodes', namespace: '', name: 'n1' })
    expect(wrapper.find('[data-testid="compare-with-namespace"]').exists()).toBe(false)
    await wrapper.get('[data-testid="compare-with-name"]').setValue('n2')
    await wrapper.get('[data-testid="compare-with-confirm"]').trigger('click')
    expect(wrapper.emitted('confirm')?.[0]).toEqual([{ clusterId: 'staging', resourceType: 'nodes', namespace: '', name: 'n2' }])
  })
})
