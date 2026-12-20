/**
 * WorkloadCreatePage.test.ts — the workload create page mounted in a router:
 * the tabs (a container's follows the object's name, "Container" adds one),
 * Cmd/Ctrl+Enter checks before any call and marks the tab with the error, a
 * namespace switch on the same path keeps the form without asking, leaving
 * with something entered asks — unless the cluster has left the catalog.
 * Also the page's frame as it works today: the preview, a refusal that opens
 * the tab of its field, Open in YAML, the reload question on Server and a
 * scheduling rule counting as something entered.
 */
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { defineComponent, h, nextTick, reactive } from 'vue'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createMemoryHistory, createRouter, RouterView, type Router } from 'vue-router'

const scout = {
  getResourceSchema: vi.fn(async () => { throw new Error('Unimplemented') }),
  listResources: vi.fn(async (_request: { resourceType: string }) => ({ items: [] })),
  checkCreateAccess: vi.fn(async () => ({ allowed: true, reason: '' })),
  applyManifest: vi.fn(),
}
vi.mock('@/services/scoutClient', () => ({ useScoutClient: () => scout }))
vi.mock('@/composables/useNotifications', () => ({ useNotifications: () => ({ success: vi.fn(), error: vi.fn() }) }))
const platform = { desktop: true }
vi.mock('@/composables/usePlatform', async importOriginal => ({
  ...(await importOriginal<typeof import('@/composables/usePlatform')>()),
  isDesktopMode: () => platform.desktop,
}))

const clusters = reactive({ isLive: true, present: true })
vi.mock('@/stores/clustersStore', () => ({
  useClustersStore: () => ({
    get isLive() { return clusters.isLive },
    getCluster: () => (clusters.present ? { context: 'prod', version: 'v1.30.0' } : undefined),
  }),
}))
const context = reactive({ namespace: 'team-a' as string | null, namespaces: ['team-a', 'team-b'] })
vi.mock('@/stores/contextStore', () => ({ useContextStore: () => context }))
const confirm = vi.fn(async () => 'cancel')
vi.mock('@/stores/actionDialogsStore', () => ({ useActionDialogsStore: () => ({ confirm }) }))

type KeyHandler = (event: KeyboardEvent) => boolean | 'pass'
let pageKeys: KeyHandler | null = null
vi.mock('@/composables/keyboard/useKeyboardManager', () => ({
  useKeyboardManager: () => ({
    registerLayer: (layer: { handlers: Map<string, KeyHandler> }) => { pageKeys = layer.handlers.get('*') ?? null },
    unregisterLayer: () => { pageKeys = null },
  }),
}))

import WorkloadCreatePage from '../createWorkload/WorkloadCreatePage.vue'
import { WORKLOAD_KINDS, type WorkloadKind } from '../../createForm/workloadKinds'
import { useYamlEditorSessionStore } from '@/stores/yamlEditorSessionStore'

const PAGE = '/c/prod/create/deployments'

function setup(kind: WorkloadKind = WORKLOAD_KINDS.Deployment): { wrapper: VueWrapper; router: Router } {
  const resource = `${kind.name.toLowerCase()}s`
  const Host = defineComponent({
    render: () => h(WorkloadCreatePage, {
      clusterId: 'prod', startNamespace: 'team-a', kind,
      target: { group: kind.group, version: kind.version, kind: kind.name, namespaced: true, resource },
    }),
  })
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/c/:cluster/create/:resourceType', component: Host },
      { path: '/:rest(.*)*', component: { render: () => null } },
    ],
  })
  const wrapper = mount(defineComponent({ render: () => h(RouterView) }), { global: { plugins: [router] }, attachTo: document.body })
  return { wrapper, router }
}

async function open(kind: WorkloadKind = WORKLOAD_KINDS.Deployment): Promise<{ wrapper: VueWrapper; router: Router }> {
  const page = setup(kind)
  await page.router.push(`/c/prod/create/${kind.name.toLowerCase()}s?ns=team-a`)
  await flushPromises()
  return page
}

const created = {
  success: true, status: 'SUCCESS', message: '',
  results: [{ documentIndex: 0, apiVersion: 'apps/v1', kind: 'Deployment', name: 'web', namespace: 'team-a', status: 'SUCCESS', action: 'CREATED' }],
}

async function fill(wrapper: VueWrapper): Promise<void> {
  await wrapper.find('input[placeholder="my-app"]').setValue('web')
  await wrapper.find('input[placeholder="nginx:1.27"]').setValue('nginx')
}

const tabs = (wrapper: VueWrapper) => wrapper.findAll('[role="tab"]').map(tab => tab.text().trim())
const button = (wrapper: VueWrapper, text: string) => wrapper.findAll('button').find(b => b.text().startsWith(text))!
const activeTab = (wrapper: VueWrapper) => wrapper.find('[role="tab"][data-state="active"]').text().trim()
async function openTab(wrapper: VueWrapper, label: string): Promise<void> {
  await wrapper.findAll('[role="tab"]').find(tab => tab.text().startsWith(label))!.trigger('mousedown', { button: 0 })
  await flushPromises()
}

describe('WorkloadCreatePage', () => {
  let mounted: VueWrapper | null = null

  beforeEach(() => {
    clusters.isLive = true
    clusters.present = true
    platform.desktop = true
    confirm.mockClear()
    scout.applyManifest.mockReset()
  })

  afterEach(() => {
    mounted?.unmount()
    mounted = null
    document.body.innerHTML = ''
  })

  it('shows a tab per container, the kind and the pod; the first follows the name', async () => {
    const { wrapper } = await open()
    mounted = wrapper
    expect(tabs(wrapper)).toEqual(['container 1', 'Deployment', 'Pod'])
    await wrapper.find('input[placeholder="my-app"]').setValue('web')
    await nextTick()
    expect(tabs(wrapper)).toEqual(['web', 'Deployment', 'Pod'])
    const add = wrapper.findAll('button').find(button => button.text() === 'Container')!
    await add.trigger('click')
    expect(tabs(wrapper)).toEqual(['web', 'container-2', 'Deployment', 'Pod'])
  })

  it('Cmd+Enter checks before any call and marks the tab that has the error', async () => {
    const { wrapper } = await open()
    mounted = wrapper
    await wrapper.find('input[placeholder="my-app"]').setValue('web')
    expect(pageKeys?.(new KeyboardEvent('keydown', { key: 'Enter', metaKey: true }))).toBe(true)
    await flushPromises()
    expect(scout.applyManifest).not.toHaveBeenCalled()
    const containerTab = wrapper.findAll('[role="tab"]')[0]
    expect(containerTab.find('[aria-label="has errors"]').exists()).toBe(true)
    expect(wrapper.text()).toContain('Required')
  })

  it('keeps the form on a namespace switch without asking', async () => {
    const { wrapper, router } = await open()
    mounted = wrapper
    await wrapper.find('input[placeholder="my-app"]').setValue('web')
    await router.push(`${PAGE}?ns=team-b`)
    await flushPromises()
    expect(confirm).not.toHaveBeenCalled()
    expect((wrapper.find('input[placeholder="my-app"]').element as HTMLInputElement).value).toBe('web')
  })

  it('asks before leaving with something entered, and stays when told to', async () => {
    const { wrapper, router } = await open()
    mounted = wrapper
    await wrapper.find('input[placeholder="my-app"]').setValue('web')
    await router.push('/c/prod/pods')
    await flushPromises()
    expect(confirm).toHaveBeenCalledTimes(1)
    expect(router.currentRoute.value.path).toBe(PAGE)
  })

  it('gives a Pod no kind tab: its spec is the pod spec', async () => {
    const { wrapper } = await open(WORKLOAD_KINDS.Pod)
    mounted = wrapper
    expect(tabs(wrapper)).toEqual(['container 1', 'Pod'])
  })

  it('removes a container and keeps the one left', async () => {
    const { wrapper } = await open()
    mounted = wrapper
    await wrapper.findAll('button').find(button => button.text() === 'Container')!.trigger('click')
    expect(tabs(wrapper)).toEqual(['container 1', 'container-2', 'Deployment', 'Pod'])
    const remove = wrapper.findAll('button').find(button => button.text() === 'Remove')!
    await remove.trigger('click')
    expect(tabs(wrapper)).toEqual(['container 1', 'Deployment', 'Pod'])
  })

  it('follows the sidebar’s namespace until one is picked on the page', async () => {
    const { wrapper } = await open()
    mounted = wrapper
    const namespace = () => wrapper.find('[data-testid="create-namespace"]').text()
    expect(namespace()).toContain('team-a')
    context.namespace = 'team-b'
    await nextTick()
    expect(namespace()).toContain('team-b')
    context.namespace = 'team-a'
  })

  it('replaces the page with the new object’s after a create, without asking', async () => {
    scout.applyManifest.mockResolvedValue(created)
    const { wrapper, router } = await open()
    mounted = wrapper
    const replace = vi.spyOn(router, 'replace')
    await fill(wrapper)
    expect(pageKeys?.(new KeyboardEvent('keydown', { key: 'Enter', ctrlKey: true }))).toBe(true)
    await flushPromises()
    expect(scout.applyManifest).toHaveBeenCalledTimes(2)
    expect(confirm).not.toHaveBeenCalled()
    expect(replace).toHaveBeenCalledTimes(1)
    // By the kind's key: a bare plural may name another group's kind.
    expect(router.currentRoute.value.fullPath).toBe('/c/prod/apps.deployments/web?ns=team-a')
  })

  it('reads the nodes only once the Pod tab is opened', async () => {
    const { wrapper } = await open()
    mounted = wrapper
    const nodeReads = () => scout.listResources.mock.calls.filter(([request]) => request.resourceType === 'nodes')
    expect(nodeReads()).toHaveLength(0)
    const podTab = wrapper.findAll('[role="tab"]').find(tab => tab.text().startsWith('Pod'))!
    await podTab.trigger('mousedown', { button: 0 })
    await flushPromises()
    expect(nodeReads()).toHaveLength(1)
    expect(wrapper.text()).toContain('Scheduling')
  })

  it('adds a probe and asks for its check before any call', async () => {
    const { wrapper } = await open()
    mounted = wrapper
    await fill(wrapper)
    await wrapper.findAll('button').find(button => button.text() === 'Liveness probe')!.trigger('click')
    expect(wrapper.find('[data-testid="probe-livenessProbe"]').exists()).toBe(true)
    pageKeys?.(new KeyboardEvent('keydown', { key: 'Enter', metaKey: true }))
    await flushPromises()
    expect(scout.applyManifest).not.toHaveBeenCalled()
    expect(wrapper.text()).toContain('Choose how to check')
  })

  it('leaves without asking when the cluster has left the catalog', async () => {
    const { wrapper, router } = await open()
    mounted = wrapper
    await wrapper.find('input[placeholder="my-app"]').setValue('web')
    clusters.present = false
    await router.push('/')
    await flushPromises()
    expect(confirm).not.toHaveBeenCalled()
    expect(router.currentRoute.value.path).toBe('/')
  })

  it('previews the object as YAML in place of the tabs, and goes back to the form', async () => {
    const { wrapper } = await open()
    mounted = wrapper
    await fill(wrapper)
    await button(wrapper, 'Preview').trigger('click')
    const preview = wrapper.find('[data-testid="create-preview"]')
    expect(preview.text()).toContain('kind: Deployment')
    expect(preview.text()).toContain('name: web')
    expect(wrapper.find('[role="tab"]').exists()).toBe(false)
    await button(wrapper, 'Back to form').trigger('click')
    expect(wrapper.find('[data-testid="create-preview"]').exists()).toBe(false)
    expect(tabs(wrapper)).toEqual(['web', 'Deployment', 'Pod'])
  })

  it('refuses a preview of an invalid form and opens the tab with the error', async () => {
    const { wrapper } = await open()
    mounted = wrapper
    await wrapper.find('input[placeholder="my-app"]').setValue('web')
    await openTab(wrapper, 'Pod')
    expect(activeTab(wrapper)).toBe('Pod')
    await button(wrapper, 'Preview').trigger('click')
    expect(wrapper.find('[data-testid="create-preview"]').exists()).toBe(false)
    expect(activeTab(wrapper)).toBe('web')
  })

  it('puts a server refusal on its field and opens that field’s tab', async () => {
    scout.applyManifest.mockResolvedValue({
      success: false, status: 'FAILED', message: '',
      results: [{
        documentIndex: 0, apiVersion: 'apps/v1', kind: 'Deployment', name: 'web', namespace: 'team-a', status: 'FAILED',
        action: '', reason: 'Invalid', fieldErrors: [{ field: 'spec.replicas', message: 'must be greater than or equal to 0' }],
      }],
    })
    const { wrapper } = await open()
    mounted = wrapper
    await fill(wrapper)
    pageKeys?.(new KeyboardEvent('keydown', { key: 'Enter', metaKey: true }))
    await flushPromises()
    expect(scout.applyManifest).toHaveBeenCalledTimes(1)
    expect(activeTab(wrapper)).toContain('Deployment')
    expect(wrapper.findAll('[role="tab"]')[1].find('[aria-label="has errors"]').exists()).toBe(true)
    expect(wrapper.text()).toContain('must be greater than or equal to 0')
    expect(wrapper.find('[data-testid="create-errors"]').exists()).toBe(false)
  })

  it('opens the manifest in Deploy and leaves without asking', async () => {
    const { wrapper, router } = await open()
    mounted = wrapper
    await fill(wrapper)
    await button(wrapper, 'Open in YAML').trigger('click')
    await flushPromises()
    expect(confirm).not.toHaveBeenCalled()
    expect(router.currentRoute.value.path).toBe('/c/prod/deploy')
    expect(useYamlEditorSessionStore().get()?.editedManifest).toContain('name: web')
  })

  it('on Server, asks before a reload only when something is entered', async () => {
    platform.desktop = false
    const { wrapper } = await open()
    mounted = wrapper
    const unload = () => {
      const event = new Event('beforeunload', { cancelable: true })
      window.dispatchEvent(event)
      return event.defaultPrevented
    }
    expect(unload()).toBe(false)
    await wrapper.find('input[placeholder="my-app"]').setValue('web')
    expect(unload()).toBe(true)
  })

  it('counts a scheduling rule as something entered', async () => {
    const { wrapper, router } = await open()
    mounted = wrapper
    await openTab(wrapper, 'Pod')
    await openTab(wrapper, 'Pods (')
    await wrapper.find('[data-testid="affinity-add-pod-rule"]').trigger('click')
    await router.push('/c/prod/pods')
    await flushPromises()
    expect(confirm).toHaveBeenCalledTimes(1)
  })
})
