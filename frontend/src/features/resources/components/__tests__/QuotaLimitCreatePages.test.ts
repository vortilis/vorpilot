/**
 * QuotaLimitCreatePages.test.ts — the ResourceQuota and LimitRange create
 * pages, opened through CreateView. Quota: CPU requests with BestEffort
 * refused before the call; count/pods with BestEffort sent; a Deployment
 * count with a priority class refused, an extended resource with it sent
 * through scopeSelector; pods without a default request warned about (with
 * the note that a LimitRange before or after avoids it) unless a LimitRange
 * gives one, and nothing said when the LimitRanges cannot be read or are cut;
 * the other quotas named; a row kept out until complete, its error cleared on
 * a change, the server's cause on a row's key and on a section field shown
 * there. LimitRange: min above the default limit refused on its cell; only a
 * max — the example and the warning, then sent; a Pod row without default
 * cells; a PVC row without bounds refused, the server's cause on a cell
 * lands on it.
 */
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { defineComponent, h, reactive } from 'vue'
import { DOMWrapper, flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createMemoryHistory, createRouter, RouterView } from 'vue-router'
import type { ApiResource, ApplyManifestResponse } from '@/services/adapters/types'

const lists: Record<string, Record<string, unknown>[]> = {}
const deniedLists = new Set<string>()
const scout = {
  getResourceSchema: vi.fn(async () => { throw new Error('Unimplemented') }),
  checkCreateAccess: vi.fn(async () => ({ allowed: true, reason: '' })),
  listResources: vi.fn(async (request: { resourceType: string }) => {
    if (deniedLists.has(request.resourceType)) throw Object.assign(new Error('forbidden'), { code: 7 })
    return { items: lists[request.resourceType] ?? [] }
  }),
  getResource: vi.fn(async () => { throw new Error('not found') }),
  applyManifest: vi.fn(),
}
vi.mock('@/services/scoutClient', () => ({ useScoutClient: () => scout }))
vi.mock('@/composables/useNotifications', () => ({ useNotifications: () => ({ success: vi.fn(), error: vi.fn(), info: vi.fn() }) }))
vi.mock('@/composables/usePlatform', async importOriginal => ({
  ...(await importOriginal<typeof import('@/composables/usePlatform')>()),
  isDesktopMode: () => true,
}))
vi.mock('@/stores/clustersStore', () => ({ useClustersStore: () => ({ isLive: true, getCluster: () => ({ version: 'v1.35.0' }) }) }))
vi.mock('@/stores/contextStore', () => ({ useContextStore: () => reactive({ namespace: 'team-a', namespaces: ['team-a'] }) }))
const confirm = vi.fn(async () => 'cancel')
vi.mock('@/stores/actionDialogsStore', () => ({ useActionDialogsStore: () => ({ confirm }) }))
vi.mock('@/composables/keyboard/useKeyboardManager', () => ({
  useKeyboardManager: () => ({ registerLayer: () => {}, unregisterLayer: () => {} }),
}))
// Menus open in portals; rows of buttons stand in for them.
vi.mock('@/components/ChoiceMenu.vue', async () => {
  const { defineComponent: define, h: render } = await import('vue')
  return {
    default: define({
      props: { modelValue: { type: String, default: '' }, options: { type: Array, required: true }, name: { type: String, required: true } },
      emits: ['update:modelValue'],
      setup: (props, { emit }) => () => render('div', { 'data-testid': `choice-${props.name}`, 'data-value': props.modelValue },
        (props.options as { value: string; label: string }[]).map(option =>
          render('button', { 'data-option': option.value, onClick: () => emit('update:modelValue', option.value) }, option.label))),
    }),
  }
})
vi.mock('@/components/SearchSelect.vue', async () => {
  const { defineComponent: define, h: render } = await import('vue')
  return {
    default: define({
      inheritAttrs: false,
      props: { modelValue: { type: String, default: '' }, options: { type: Array, required: true }, open: Boolean },
      emits: ['update:modelValue', 'update:open'],
      setup: (props, { emit, attrs }) => () => render('div', { 'data-testid': attrs['data-testid'] }, [
        render('button', { 'data-open': '', onClick: () => emit('update:open', true) }, 'open'),
        ...(props.options as { value: string; label?: string }[]).map(option =>
          render('button', { 'data-option': option.value, onClick: () => emit('update:modelValue', option.value) }, option.label ?? option.value)),
      ]),
    }),
  }
})

const api = (group: string, name: string, kind: string, namespaced: boolean): ApiResource =>
  ({ group, version: 'v1', kind, name, namespaced, verbs: ['get', 'list', 'watch', 'create'] })
const RESOURCES = [
  api('', 'resourcequotas', 'ResourceQuota', true), api('', 'limitranges', 'LimitRange', true),
  api('apps', 'deployments', 'Deployment', true), api('', 'secrets', 'Secret', true), api('', 'nodes', 'Node', false),
]
const discovery = reactive({
  currentClusterId: 'prod',
  isReady: true,
  resources: new Map(RESOURCES.map(r => [r.group ? `${r.group}.${r.name}` : r.name, r])),
  getResource: (name: string) => RESOURCES.find(r => r.name === name || `${r.group}.${r.name}` === name) ?? null,
  resolveCreateKey: (name: string) => discovery.getResource(name),
})
vi.mock('@/stores/discoveryStore', async importOriginal => ({
  ...(await importOriginal<typeof import('@/stores/discoveryStore')>()),
  useDiscoveryStore: () => discovery,
}))

import CreateView from '../../views/CreateView.vue'
import { parseManifest } from '@/lib/manifestYaml'

const mounted: VueWrapper[] = []

async function open(resourceType: string): Promise<VueWrapper> {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [{ path: '/c/:cluster/create/:resourceType', component: CreateView }, { path: '/:rest(.*)*', component: { render: () => null } }],
  })
  const wrapper = mount(defineComponent({ render: () => h(RouterView) }), { global: { plugins: [router] }, attachTo: document.body })
  mounted.push(wrapper)
  await router.push(`/c/prod/create/${resourceType}?ns=team-a`)
  await flushPromises()
  return wrapper
}

const button = (wrapper: VueWrapper | DOMWrapper<Element>, text: string) => wrapper.findAll('button').find(b => b.text().startsWith(text))!
const sent = () => parseManifest(scout.applyManifest.mock.calls.at(-1)![0].manifest as string) as { spec: Record<string, unknown> }

async function type(wrapper: VueWrapper, selector: string, value: string): Promise<void> {
  await wrapper.find(selector).setValue(value)
  await flushPromises()
}

/** A DocField's input by its label. */
function fieldInput(wrapper: VueWrapper, label: string) {
  const found = wrapper.findAll('label').find(l => l.text().replace('*', '').trim() === label)!
  return wrapper.find(`#${found.attributes('for')}`)
}

async function setField(wrapper: VueWrapper, label: string, value: string): Promise<void> {
  await fieldInput(wrapper, label).setValue(value)
  await flushPromises()
}

async function choose(wrapper: VueWrapper, name: string, option: string): Promise<void> {
  await wrapper.find(`[data-testid="choice-${name}"] [data-option="${option}"]`).trigger('click')
  await flushPromises()
}

async function create(wrapper: VueWrapper, kind: string): Promise<void> {
  const answer: ApplyManifestResponse = {
    success: true, status: 'SUCCESS', message: '',
    results: [{ documentIndex: 0, apiVersion: 'v1', kind, name: 'q', namespace: 'team-a', status: 'SUCCESS', action: 'CREATED' }],
  }
  scout.applyManifest.mockResolvedValue(answer)
  await button(wrapper, 'Create').trigger('click')
  await flushPromises()
}

beforeEach(() => {
  scout.applyManifest = vi.fn()
  deniedLists.clear()
  for (const key of Object.keys(lists)) delete lists[key]
})

afterEach(() => {
  mounted.splice(0).forEach(wrapper => wrapper.unmount())
  document.body.innerHTML = ''
})

describe('ResourceQuotaCreatePage', () => {
  it('refuses CPU requests with BestEffort before the call, and sends count/pods with it', async () => {
    const wrapper = await open('resourcequotas')
    await type(wrapper, 'input[placeholder="my-app"]', 'q')
    await setField(wrapper, 'CPU requests', '4')
    await choose(wrapper, 'Requests and limits', 'BestEffort')
    await create(wrapper, 'ResourceQuota')
    expect(scout.applyManifest).not.toHaveBeenCalled()
    expect(wrapper.text()).toContain('Not counted with the scope BestEffort')

    await setField(wrapper, 'CPU requests', '')
    await button(wrapper.find('[data-testid="quota-rows-other"]'), 'Add resource').trigger('click')
    await flushPromises()
    await type(wrapper, '[data-testid="quota-row-key"]', 'count/pods')
    await type(wrapper, '[data-testid="quota-row-value"]', '5')
    await create(wrapper, 'ResourceQuota')
    expect(sent().spec).toEqual({ hard: { 'count/pods': '5' }, scopes: ['BestEffort'] })
  })

  it('refuses a Deployment count with a priority class, and sends an extended resource with it', async () => {
    lists.priorityclasses = [{ metadata: { name: 'high' } }]
    const wrapper = await open('resourcequotas')
    await type(wrapper, 'input[placeholder="my-app"]', 'q')
    await button(wrapper.find('[data-testid="quota-rows-count"]'), 'Add kind').trigger('click')
    await flushPromises()
    await wrapper.find('[data-testid="quota-row-kind"] [data-option="count/deployments.apps"]').trigger('click')
    await type(wrapper, '[data-testid="quota-rows-count"] [data-testid="quota-row-value"]', '3')
    await choose(wrapper, 'Priority', 'In')
    await wrapper.find('[data-testid="quota-priority-classes"] [data-testid="chip-add"]').trigger('click')
    await flushPromises()
    const option = new DOMWrapper(document.body).findAll('[role="option"]').find(o => o.text().includes('high'))!
    await option.trigger('click')
    await flushPromises()
    await create(wrapper, 'ResourceQuota')
    expect(scout.applyManifest).not.toHaveBeenCalled()
    expect(wrapper.find('[data-testid="quota-rows-count"]').text()).toContain('Never counted with a scope')

    await wrapper.find('[data-testid="quota-rows-count"] [aria-label="Remove row"]').trigger('click')
    await button(wrapper.find('[data-testid="quota-rows-other"]'), 'Add resource').trigger('click')
    await flushPromises()
    await type(wrapper, '[data-testid="quota-rows-other"] [data-testid="quota-row-key"]', 'requests.nvidia.com/gpu')
    await type(wrapper, '[data-testid="quota-rows-other"] [data-testid="quota-row-value"]', '2')
    await create(wrapper, 'ResourceQuota')
    expect(sent().spec).toEqual({
      hard: { 'requests.nvidia.com/gpu': '2' },
      scopeSelector: { matchExpressions: [{ scopeName: 'PriorityClass', operator: 'In', values: ['high'] }] },
    })
  })

  it('warns of pods without a default request unless a LimitRange gives one, and names the other quotas', async () => {
    lists.resourcequotas = [{ metadata: { name: 'base' } }]
    let wrapper = await open('resourcequotas')
    await setField(wrapper, 'CPU requests', '4')
    expect(wrapper.find('[data-testid="quota-notes"]').text()).toContain('Pods with a container that sets neither a CPU request nor a limit will be refused')
    expect(wrapper.find('[data-testid="quota-limitrange-note"]').text()).toContain('created before or after this quota')
    expect(wrapper.text()).toContain('Other quotas here: base. All of them apply.')
    wrapper.unmount()

    lists.limitranges = [{ metadata: { name: 'd' }, spec: { limits: [{ type: 'Container', defaultRequest: { cpu: '100m' } }] } }]
    wrapper = await open('resourcequotas')
    await setField(wrapper, 'CPU requests', '4')
    expect(wrapper.text()).not.toContain('will be refused')
    wrapper.unmount()

    deniedLists.add('limitranges')
    wrapper = await open('resourcequotas')
    await setField(wrapper, 'CPU requests', '4')
    expect(wrapper.text()).not.toContain('will be refused')
    wrapper.unmount()

    // More LimitRanges than are read: one beyond the cap may give the default.
    deniedLists.clear()
    lists.limitranges = Array.from({ length: 201 }, (_, i) => ({ metadata: { name: `lr${i}` }, spec: { limits: [] } }))
    wrapper = await open('resourcequotas')
    await setField(wrapper, 'CPU requests', '4')
    expect(wrapper.text()).not.toContain('will be refused')
  })

  it('keeps a row out of the object until it is complete, clears its error on a change, and shows the server cause on it', async () => {
    const wrapper = await open('resourcequotas')
    await type(wrapper, 'input[placeholder="my-app"]', 'q')
    await setField(wrapper, 'Pods', '10')
    await button(wrapper.find('[data-testid="quota-rows-count"]'), 'Add kind').trigger('click')
    await flushPromises()
    const rows = () => wrapper.find('[data-testid="quota-rows-count"]')
    await type(wrapper, '[data-testid="quota-rows-count"] [data-testid="quota-row-value"]', '3')
    await create(wrapper, 'ResourceQuota')
    expect(scout.applyManifest).not.toHaveBeenCalled()
    expect(rows().text()).toContain('Pick a kind')
    await rows().find('[data-option="count/deployments.apps"]').trigger('click')
    await flushPromises()
    expect(rows().text()).not.toContain('Pick a kind')

    scout.applyManifest.mockResolvedValue({
      success: false, status: 'FAILED', message: '',
      results: [{
        documentIndex: 0, apiVersion: 'v1', kind: 'ResourceQuota', name: 'q', namespace: 'team-a', status: 'FAILED', reason: 'Invalid',
        fieldErrors: [{ field: 'spec.hard[count/deployments.apps]', message: 'refused by policy', type: 'FieldValueInvalid' }],
      }],
    })
    await button(wrapper, 'Create').trigger('click')
    await flushPromises()
    expect(sent().spec).toEqual({ hard: { pods: '10', 'count/deployments.apps': '3' } })
    expect(rows().text()).toContain('refused by policy')
  })

  it('asks before leaving with a row only typed into', async () => {
    const wrapper = await open('resourcequotas')
    await button(wrapper.find('[data-testid="quota-rows-other"]'), 'Add resource').trigger('click')
    await flushPromises()
    await type(wrapper, '[data-testid="quota-row-key"]', 'requests.nvidia.com/gpu')
    confirm.mockClear()
    await button(wrapper, 'Cancel').trigger('click')
    await flushPromises()
    expect(confirm).toHaveBeenCalled()
  })

  it('puts the server cause of a hard key on its field', async () => {
    const wrapper = await open('resourcequotas')
    await type(wrapper, 'input[placeholder="my-app"]', 'q')
    await setField(wrapper, 'Pods', '10')
    scout.applyManifest.mockResolvedValue({
      success: false, status: 'FAILED', message: '',
      results: [{
        documentIndex: 0, apiVersion: 'v1', kind: 'ResourceQuota', name: 'q', namespace: 'team-a', status: 'FAILED', reason: 'Invalid',
        fieldErrors: [{ field: 'spec.hard[pods]', message: 'must be an integer', type: 'FieldValueInvalid' }],
      }],
    })
    await button(wrapper, 'Create').trigger('click')
    await flushPromises()
    const pods = wrapper.findAll('label').find(l => l.text() === 'Pods')!.element.closest('div')!.parentElement!
    expect(pods.textContent).toContain('must be an integer')
  })
})

describe('LimitRangeCreatePage', () => {
  it('refuses min above the default limit on its cell', async () => {
    const wrapper = await open('limitranges')
    await type(wrapper, 'input[placeholder="my-app"]', 'l')
    await type(wrapper, '[data-testid="cell-default-cpu"]', '200m')
    await type(wrapper, '[data-testid="cell-min-cpu"]', '0.5')
    await create(wrapper, 'LimitRange')
    expect(scout.applyManifest).not.toHaveBeenCalled()
    expect(wrapper.find('[data-testid="cell-default-cpu"]').element.parentElement!.textContent).toContain('Below the min 0.5')
  })

  it('says what a container gets with only a max, warns, and sends', async () => {
    const wrapper = await open('limitranges')
    await type(wrapper, 'input[placeholder="my-app"]', 'l')
    await type(wrapper, '[data-testid="cell-max-memory"]', '1Gi')
    expect(wrapper.find('[data-testid="limit-example"]').text())
      .toBe('A container without resources gets requests of memory 1Gi and limits of memory 1Gi.')
    expect(wrapper.find('[data-testid="limit-warning"]').text()).toContain('a memory limit of 1Gi (the max)')
    await create(wrapper, 'LimitRange')
    expect(sent().spec).toEqual({ limits: [{ type: 'Container', max: { memory: '1Gi' } }] })
  })

  it('refuses a PVC row without bounds and puts the server cause of a cell on it', async () => {
    const wrapper = await open('limitranges')
    await type(wrapper, 'input[placeholder="my-app"]', 'l')
    await wrapper.find('[data-testid="add-limit-Pod"]').trigger('click')
    await wrapper.find('[data-testid="add-limit-PersistentVolumeClaim"]').trigger('click')
    await flushPromises()
    // A Pod row takes no defaults: the API refuses them there.
    const pod = wrapper.find('[data-testid="limit-type-Pod"]')
    expect(pod.find('[data-testid="cell-default-cpu"]').exists()).toBe(false)
    expect(pod.find('[data-testid="cell-defaultRequest-cpu"]').exists()).toBe(false)
    await type(wrapper, '[data-testid="cell-max-cpu"]', '2')
    await create(wrapper, 'LimitRange')
    expect(scout.applyManifest).not.toHaveBeenCalled()
    expect(wrapper.find('[data-testid="limit-type-PersistentVolumeClaim"]').text()).toContain('Set the min or the max storage')

    await type(wrapper, '[data-testid="limit-type-PersistentVolumeClaim"] [data-testid="cell-max-storage"]', '10Gi')
    scout.applyManifest.mockResolvedValue({
      success: false, status: 'FAILED', message: '',
      results: [{
        documentIndex: 0, apiVersion: 'v1', kind: 'LimitRange', name: 'l', namespace: 'team-a', status: 'FAILED', reason: 'Invalid',
        fieldErrors: [{ field: 'spec.limits[2].max[storage]', message: 'refused by policy', type: 'FieldValueInvalid' }],
      }],
    })
    await button(wrapper, 'Create').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="limit-type-PersistentVolumeClaim"]').text()).toContain('refused by policy')
  })
})
