/**
 * KubeconfigView.test.ts — the kubeconfig page over a mocked model: files,
 * the problem summary and the three columns; hover dimming what is not
 * linked; a selected row's card (a context's app state, Open straight away
 * for a healthy cluster and through the probe for one needing sign-in, a
 * user's exec plugin); a problem selecting its row; search; the banner of a
 * file that does not load and the state with no file; Sync cloud clusters
 * offered only when there is something to sync.
 */
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { reactive, ref } from 'vue'
import { createPinia, setActivePinia } from 'pinia'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import KubeconfigView from '../KubeconfigView.vue'
import { FIRST, kubeconfigFixture } from './kubeconfigFixture'
import type { backend } from '../../../../wailsjs/go/models'

const GetCloudSyncAvailable = vi.fn().mockResolvedValue(false)
const GetKubeconfigView = vi.fn()
const EditKubeconfig = vi.fn()
const UndoKubeconfigEdit = vi.fn()
const PreviewKubeconfigDelete = vi.fn()
vi.mock('../../../../wailsjs/go/backend/ScoutBackend', () => ({
  GetCloudSyncAvailable: () => GetCloudSyncAvailable(),
  GetKubeconfigView: () => GetKubeconfigView(),
  EditKubeconfig: (req: unknown) => EditKubeconfig(req),
  UndoKubeconfigEdit: (id: string) => UndoKubeconfigEdit(id),
  PreviewKubeconfigDelete: (req: unknown) => PreviewKubeconfigDelete(req),
}))
vi.mock('@/services/scoutClient', () => ({ useScoutClient: () => ({ listResources: async () => ({ items: [] }) }) }))

vi.mock('@/composables/keyboard/useDialogKeyboard', () => ({ useDialogKeyboard: () => ({ dialogRef: ref(null) }) }))

// What a cluster has open in the app, for the edit warnings.
const appState = reactive({
  pinnedViews: [] as { cluster: string }[],
  openCluster: null as string | null,
  tabs: [] as { shellClusterId?: string }[],
  forwards: new Map<string, { clusterId: string; status: string }>(),
})
vi.mock('@/stores/pinnedViewsStore', () => ({
  usePinnedViewsStore: () => ({ get pinnedViews() { return appState.pinnedViews } }),
}))
vi.mock('@/stores/bottomPanelStore', () => ({
  useBottomPanelStore: () => ({ get tabs() { return appState.tabs } }),
}))
vi.mock('@/stores/portForwardStore', () => ({
  usePortForwardStore: () => ({ get sessions() { return appState.forwards } }),
}))
vi.mock('@/stores/contextStore', () => ({
  useContextStore: () => ({ get cluster() { return appState.openCluster } }),
  buildClusterPath: (context: string) => `/c/${encodeURIComponent(context)}/reports/cluster-dashboard`,
}))

const push = vi.fn()
const back = vi.fn()
const route = reactive({ params: {} as Record<string, string> })
vi.mock('vue-router', () => ({
  useRouter: () => ({ push, back }),
  useRoute: () => route,
}))

const probeAndSwitch = vi.fn()
const catalog = reactive({
  clusters: [] as { context: string; server: string; status: string; provider?: string }[],
  probing: new Set<string>(),
  probeAndSwitch: (ctx: string) => probeAndSwitch(ctx),
})
vi.mock('@/stores/clustersStore', () => ({
  useClustersStore: () => catalog,
}))

// Every page is unmounted after its test: a page left mounted keeps its
// reload timer and catalog watcher, and a reload firing during a later test
// re-renders it over the DOM that test's beforeEach cleared.
const mounted: VueWrapper[] = []

async function mountPage(model: backend.KubeconfigView = kubeconfigFixture()): Promise<VueWrapper> {
  GetKubeconfigView.mockResolvedValue(model)
  const wrapper = mount(KubeconfigView, { attachTo: document.body })
  mounted.push(wrapper)
  await flushPromises()
  return wrapper
}

function unmountPage(wrapper: VueWrapper): void {
  mounted.splice(mounted.indexOf(wrapper), 1)
  wrapper.unmount()
}

function row(wrapper: VueWrapper, id: string) {
  return wrapper.find(`[data-testid="kubeconfig-row-${id}"]`)
}

function contextRowIds(wrapper: VueWrapper): string[] {
  return wrapper.find('[data-testid="kubeconfig-column-contexts"]').findAll('[data-row-id]')
    .map(r => r.attributes('data-row-id')!)
}

describe('KubeconfigView', () => {
  afterEach(() => {
    for (const wrapper of mounted.splice(0)) wrapper.unmount()
  })

  beforeEach(() => {
    setActivePinia(createPinia())
    document.body.innerHTML = ''
    localStorage.clear()
    GetKubeconfigView.mockReset()
    push.mockReset()
    probeAndSwitch.mockReset()
    catalog.clusters = [
      { context: 'prod', server: 'https://prod.example.com:6443', status: 'CLUSTER_STATUS_HEALTHY' },
      { context: 'stage', server: 'https://stage.example.com:6443', status: 'CLUSTER_STATUS_UNVERIFIED' },
    ]
    catalog.probing = new Set()
    EditKubeconfig.mockReset().mockResolvedValue({ editId: 'e1', files: ['config'] })
    UndoKubeconfigEdit.mockReset().mockResolvedValue(undefined)
    appState.pinnedViews = []
    appState.openCluster = null
    appState.tabs = []
    appState.forwards = new Map()
  })

  it('shows the files, the problem summary and the three columns', async () => {
    const wrapper = await mountPage()
    expect(wrapper.findAll('[data-testid="kubeconfig-file"]').map(f => f.text())).toEqual([
      expect.stringContaining('#1 config'), expect.stringContaining('#2 stage.yaml'),
    ])
    expect(wrapper.find('[data-testid="kubeconfig-file"] button').exists()).toBe(false)
    expect(wrapper.find('[data-testid="kubeconfig-problems-summary"]').text()).toBe('2 warnings · 1 note')
    expect(contextRowIds(wrapper).filter(id => id.startsWith('context:'))).toHaveLength(5)
    expect(wrapper.find('[data-testid="kubeconfig-column-users"]').text()).toContain('ghost')
    expect(row(wrapper, 'context:2:twice').text()).toContain('Overridden by config')
    expect(row(wrapper, 'cluster:1:stage-old').text()).toContain('not used')
    expect(row(wrapper, 'context:1:prod').text()).toContain('ns payments · Connected')
    expect(row(wrapper, 'context:1:prod').text()).toContain('#1')
  })

  it('groups contexts by user by default and remembers another grouping', async () => {
    const wrapper = await mountPage()
    expect(contextRowIds(wrapper)[0]).toBe('group:user:1:oidc')
    const header = wrapper.find('[data-testid="kubeconfig-group-group:user:1:oidc"]').text()
    expect(header).toContain('oidc')
    expect(header).toContain('· 2 contexts')
    unmountPage(wrapper)

    localStorage.setItem('vorp:kubeconfig-group-by', 'none')
    const ungrouped = await mountPage()
    expect(contextRowIds(ungrouped).some(id => id.startsWith('group:'))).toBe(false)
    expect(ungrouped.find('[data-testid="kubeconfig-group-by"]').text()).toContain('None')
  })

  it('collapses a group and all groups', async () => {
    const wrapper = await mountPage()
    await wrapper.find('[data-testid="kubeconfig-group-group:user:1:oidc"]').trigger('click')
    expect(contextRowIds(wrapper)).not.toContain('context:1:prod')
    expect(row(wrapper, 'user:1:oidc').exists()).toBe(true)
    await wrapper.find('[data-testid="kubeconfig-collapse-all"]').trigger('click')
    expect(contextRowIds(wrapper).every(id => id.startsWith('group:'))).toBe(true)
    expect(wrapper.find('[data-testid="kubeconfig-collapse-all"]').text()).toBe('Expand all')
    await wrapper.find('[data-testid="kubeconfig-collapse-all"]').trigger('click')
    expect(contextRowIds(wrapper)).toContain('context:1:prod')
  })

  it('dims what a hovered row does not link to, by half', async () => {
    const wrapper = await mountPage()
    await row(wrapper, 'user:1:oidc').trigger('mouseenter')
    expect(row(wrapper, 'context:1:prod').classes()).not.toContain('opacity-50')
    expect(row(wrapper, 'cluster:1:prod').classes()).not.toContain('opacity-50')
    expect(row(wrapper, 'context:2:stage').classes()).toContain('opacity-50')
    await wrapper.find('[data-testid="kubeconfig-columns"]').trigger('mouseleave')
    expect(row(wrapper, 'context:2:stage').classes()).not.toContain('opacity-50')
  })

  it('keeps the selection lit while hovering elsewhere', async () => {
    const wrapper = await mountPage()
    await row(wrapper, 'context:1:prod').trigger('click')
    await row(wrapper, 'context:2:stage').trigger('mouseenter')
    expect(row(wrapper, 'context:1:prod').classes()).toContain('border-primary')
    expect(row(wrapper, 'cluster:1:prod').classes()).toContain('border-primary/60')
    expect(row(wrapper, 'cluster:2:stage').classes()).toContain('border-primary/30')
    expect(row(wrapper, 'cluster:1:stage-old').classes()).toContain('opacity-50')
  })

  it('opens a healthy context straight away', async () => {
    const wrapper = await mountPage()
    await row(wrapper, 'context:1:prod').trigger('click')
    const details = wrapper.find('[data-testid="kubeconfig-details"]')
    expect(details.text()).toContain('Connected')
    await details.find('[data-testid="kubeconfig-open-cluster"]').trigger('click')
    await flushPromises()
    expect(probeAndSwitch).not.toHaveBeenCalled()
    expect(push).toHaveBeenCalledWith('/c/prod/reports/cluster-dashboard')
  })

  it('opens a context needing sign-in through the probe', async () => {
    probeAndSwitch.mockResolvedValue(true)
    const wrapper = await mountPage()
    await row(wrapper, 'context:2:stage').trigger('click')
    expect(wrapper.find('[data-testid="kubeconfig-details"]').text()).toContain('Sign-in needed')
    await wrapper.find('[data-testid="kubeconfig-open-cluster"]').trigger('click')
    await flushPromises()
    expect(probeAndSwitch).toHaveBeenCalledWith('stage')
    expect(push).toHaveBeenCalledWith('/c/stage/reports/cluster-dashboard')
  })

  it('shows Open signing in while the probe runs', async () => {
    catalog.probing = new Set(['stage'])
    const wrapper = await mountPage()
    await row(wrapper, 'context:2:stage').trigger('click')
    const open = wrapper.find('[data-testid="kubeconfig-open-cluster"]')
    expect(open.text()).toBe('Signing in…')
    expect(open.attributes('disabled')).toBeDefined()
  })

  it('cannot open a context the catalog does not list', async () => {
    catalog.clusters = []
    const wrapper = await mountPage()
    await row(wrapper, 'context:2:anon').trigger('click')
    expect(wrapper.find('[data-testid="kubeconfig-open-cluster"]').attributes('disabled')).toBeDefined()
    expect(wrapper.find('[data-testid="kubeconfig-details"]').text()).toContain('Checking…')
  })

  it("shows a user's exec plugin with its masked arguments", async () => {
    const wrapper = await mountPage()
    await row(wrapper, 'user:1:oidc').trigger('click')
    const exec = wrapper.find('[data-testid="kubeconfig-exec"]')
    expect(exec.text()).toContain('/usr/local/bin/kubelogin')
    expect(exec.text()).toContain('get-token --oidc-client-secret <hidden>')
    expect(exec.text()).toContain('Prompts or opens a browser')
  })

  it('selects the row of a problem', async () => {
    const wrapper = await mountPage()
    const problem = wrapper.findAll('[data-testid="kubeconfig-problem"] button')
      .find(b => b.text().includes('"ghost"'))!
    await problem.trigger('click')
    await flushPromises()
    expect(row(wrapper, 'context:2:stage').classes()).toContain('border-primary')
    expect(wrapper.find('[data-testid="kubeconfig-details"]').text()).toContain('stage')
  })

  it('narrows the columns to a search and what it links to', async () => {
    const wrapper = await mountPage()
    await wrapper.find('[data-testid="kubeconfig-search"]').setValue('payments')
    expect(contextRowIds(wrapper).filter(id => id.startsWith('context:'))).toEqual(['context:1:prod'])
    expect(row(wrapper, 'user:1:oidc').exists()).toBe(true)
    expect(row(wrapper, 'cluster:2:stage').exists()).toBe(false)
  })

  it("narrows the columns to a file's definitions by its badge", async () => {
    const wrapper = await mountPage()
    const badges = wrapper.findAll('[data-testid="kubeconfig-file"]')
    await badges[1].trigger('click')
    expect(badges[1].attributes('aria-pressed')).toBe('true')
    expect(contextRowIds(wrapper)).not.toContain('context:1:prod')
    expect(contextRowIds(wrapper)).toContain('context:2:stage')
    await wrapper.find('[data-testid="kubeconfig-all-files"]').trigger('click')
    expect(contextRowIds(wrapper)).toContain('context:1:prod')
    expect(wrapper.find('[data-testid="kubeconfig-all-files"]').exists()).toBe(false)
  })

  it('clears the file filter to show a row it hides', async () => {
    const wrapper = await mountPage()
    await wrapper.findAll('[data-testid="kubeconfig-file"]')[0].trigger('click')
    expect(row(wrapper, 'context:2:stage').exists()).toBe(false)
    const problem = wrapper.findAll('[data-testid="kubeconfig-problem"] button').find(b => b.text().includes('"ghost"'))!
    await problem.trigger('click')
    await flushPromises()
    expect(row(wrapper, 'context:2:stage').exists()).toBe(true)
  })

  it('selects several rows with Cmd/Ctrl-click and deletes them together', async () => {
    PreviewKubeconfigDelete.mockResolvedValue({ deleted: [], kept: [], revealed: [] })
    const wrapper = await mountPage()
    await row(wrapper, 'context:1:prod').trigger('click')
    await row(wrapper, 'cluster:1:stage-old').trigger('click', { metaKey: true })
    expect(row(wrapper, 'context:1:prod').classes()).toContain('border-primary')
    expect(row(wrapper, 'cluster:1:stage-old').classes()).toContain('border-primary')
    const card = wrapper.find('[data-testid="kubeconfig-selection"]')
    expect(card.text()).toContain('2 selected')
    await card.find('[data-testid="kubeconfig-selection-delete"]').trigger('click')
    await flushPromises()
    expect(PreviewKubeconfigDelete.mock.calls[0][0]).toMatchObject({
      entries: [{ kind: 'context', name: 'prod', file: FIRST }, { kind: 'cluster', name: 'stage-old', file: FIRST }],
    })
    await row(wrapper, 'cluster:1:stage-old').trigger('click', { ctrlKey: true })
    expect(wrapper.find('[data-testid="kubeconfig-selection"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="kubeconfig-details"]').exists()).toBe(true)
  })

  it('offers Undo of an edit made from the card', async () => {
    const wrapper = await mountPage()
    await row(wrapper, 'context:1:prod').trigger('click')
    await wrapper.find('[data-testid="kubeconfig-action-use"]').trigger('click')
    const dialog = document.querySelector('[role="dialog"]')!
    Array.from(dialog.querySelectorAll('button')).find(b => b.textContent?.trim().startsWith('Use'))!.click()
    await flushPromises()
    expect(wrapper.find('[data-testid="kubeconfig-saved"]').text()).toContain('Saved to config.')
    await wrapper.find('[data-testid="kubeconfig-undo"]').trigger('click')
    await flushPromises()
    expect(UndoKubeconfigEdit).toHaveBeenCalledWith('e1')
    expect(wrapper.find('[data-testid="kubeconfig-saved"]').exists()).toBe(false)
  })

  it('offers a cloud sync only when there is something to sync', async () => {
    const without = await mountPage()
    expect(without.find('[data-testid="kubeconfig-sync-cloud"]').exists()).toBe(false)
    GetCloudSyncAvailable.mockResolvedValueOnce(true)
    const withSync = await mountPage()
    await withSync.find('[data-testid="kubeconfig-sync-cloud"]').trigger('click')
    expect(push).toHaveBeenCalledWith({ path: '/kubeconfig/cloud', query: { mode: 'sync' } })
  })

  it('warns when a file does not load', async () => {
    const wrapper = await mountPage({ ...kubeconfigFixture(), loadFails: true, partial: true } as backend.KubeconfigView)
    expect(wrapper.find('[data-testid="kubeconfig-partial"]').text()).toContain('load none of these files')
  })

  it('says when no file is found', async () => {
    const model = {
      ...kubeconfigFixture(),
      files: [{ path: '/home/u/.kube/config', label: 'config', order: 1, exists: false, size: 0, modified: '', error: '', contexts: 0 }],
      contexts: [], clusters: [], users: [], problems: [],
    } as unknown as backend.KubeconfigView
    const wrapper = await mountPage(model)
    expect(wrapper.find('[data-testid="kubeconfig-no-file"]').text()).toContain('/home/u/.kube/config')
    expect(wrapper.find('[data-testid="kubeconfig-columns"]').exists()).toBe(false)
  })

  it("names a selected row's file in its card", async () => {
    const wrapper = await mountPage()
    await row(wrapper, 'context:1:prod').trigger('click')
    const card = wrapper.find('[data-testid="kubeconfig-details"]')
    expect(card.text()).toContain('/home/u/.kube/config')
    expect(card.find('button[title="Show in file manager"]').exists()).toBe(false)
  })

  it('reports a failed refresh while keeping the model', async () => {
    const wrapper = await mountPage()
    GetKubeconfigView.mockRejectedValueOnce(new Error('boom'))
    await wrapper.find('[data-testid="kubeconfig-refresh"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="kubeconfig-error"]').text()).toContain('Refresh failed')
    expect(row(wrapper, 'context:1:prod').exists()).toBe(true)
  })
})
