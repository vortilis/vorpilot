/**
 * CloudWizardView.test.ts — the wizard's page over a mocked Go: the step
 * follows the store, and a step in the URL the wizard cannot show yet is
 * replaced by the one it is at; leaving the page and coming back finds the
 * wizard where it was; a discovery Go lost while it ran counts as ended; a
 * job Go holds is taken up by a new store; a sign-in can be cancelled from
 * any step and is when the page goes; after a restart the result step shows
 * the handoff, once.
 */
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { reactive } from 'vue'
import { createPinia, setActivePinia } from 'pinia'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { cluster, snapshot } from './cloudFixture'

const CancelCloudSignIn = vi.fn()
const GetCloudJob = vi.fn()
const GetActiveCloudJob = vi.fn()
vi.mock('../../../../wailsjs/go/backend/ScoutBackend', () => ({
  GetActiveCloudJob: () => GetActiveCloudJob(),
  GetCloudTools: vi.fn().mockResolvedValue([]),
  GetCloudIdentities: vi.fn().mockResolvedValue({ identities: [], notes: [] }),
  GetCloudScopes: vi.fn(),
  CloudSignIn: vi.fn(),
  CancelCloudSignIn: () => CancelCloudSignIn(),
  RetryCloudUnits: vi.fn(),
  StartCloudDiscovery: vi.fn(),
  CancelCloudJob: vi.fn(),
  PreviewCloudWrite: vi.fn().mockResolvedValue({ entries: [], hashes: {} }),
  WriteCloudClusters: vi.fn(),
  CloseCloudJob: vi.fn().mockResolvedValue(undefined),
  GetCloudJob: (id: string) => GetCloudJob(id),
  UndoKubeconfigEdit: vi.fn(),
  GetCloudIgnored: vi.fn().mockResolvedValue([]),
  GetCloudConnections: vi.fn().mockResolvedValue([]),
}))
vi.mock('../../../../wailsjs/runtime/runtime', () => ({ EventsOn: () => () => {} }))
// The shell read's status has its own tests (ShellEnvBanner.test.ts).
vi.mock('@/composables/useShellEnv', async () => {
  const { ref } = await import('vue')
  return { useShellEnv: () => ({ status: ref(null) }) }
})
vi.mock('@/composables/usePlatform', () => ({ reloadApp: vi.fn(), isDesktopMode: () => true, isMac: () => false }))

const catalog = reactive({ clusters: [] as { context: string; status: string }[] })
vi.mock('@/stores/clustersStore', () => ({ useClustersStore: () => catalog }))

const route = reactive({ query: {} as Record<string, string> })
const push = vi.fn((to: { query: Record<string, string> }) => { route.query = to.query })
const replace = vi.fn((to: { query: Record<string, string> }) => { route.query = to.query })
vi.mock('vue-router', () => ({
  useRoute: () => route,
  useRouter: () => ({ push, replace, back: vi.fn() }),
}))

const { default: CloudWizardView } = await import('../CloudWizardView.vue')
const { useCloudWizardStore } = await import('../cloudWizardStore')

const mounted: VueWrapper[] = []

async function mountPage(): Promise<VueWrapper> {
  const wrapper = mount(CloudWizardView, { attachTo: document.body })
  mounted.push(wrapper)
  await flushPromises()
  return wrapper
}

describe('CloudWizardView', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    document.body.innerHTML = ''
    localStorage.clear()
    route.query = {}
    push.mockClear()
    replace.mockClear()
    CancelCloudSignIn.mockReset()
    GetCloudJob.mockReset()
    GetActiveCloudJob.mockReset().mockResolvedValue('')
  })
  afterEach(() => {
    for (const wrapper of mounted.splice(0)) wrapper.unmount()
  })

  it('replaces a step it cannot show with the one it is at', async () => {
    route.query = { step: 'write' }
    const wrapper = await mountPage()
    expect(replace).toHaveBeenCalledWith({ query: { step: 'provider' } })
    expect(wrapper.find('[data-testid="cloud-provider-step"]').exists()).toBe(true)
  })

  it('finds the wizard where it was after the page was left', async () => {
    const store = useCloudWizardStore()
    store.provider = 'gcp'
    store.discoveryJobId = 'j1'
    store.setDiscovery(snapshot({ id: 'j1', state: 'done', clusters: [cluster({ key: 'a', name: 'main' })] }))
    store.setSelected(['a'])
    store.step = 'clusters'
    GetCloudJob.mockResolvedValue(snapshot({ id: 'j1', state: 'done', clusters: [cluster({ key: 'a', name: 'main' })] }))
    const first = await mountPage()
    expect(first.find('[data-testid="cloud-clusters-step"]').exists()).toBe(true)
    first.unmount()
    mounted.splice(mounted.indexOf(first), 1)

    const again = await mountPage()
    expect(again.find('[data-testid="cloud-clusters-step"]').exists()).toBe(true)
    expect(again.find('[data-testid="cloud-clusters-chosen"]').text()).toBe('1 chosen')
  })

  it('keeps the last snapshot of a discovery Go no longer holds, without controls', async () => {
    const store = useCloudWizardStore()
    store.provider = 'gcp'
    store.discoveryJobId = 'j1'
    store.setDiscovery(snapshot({ id: 'j1', state: 'done', clusters: [cluster({ key: 'a' })] }))
    store.step = 'clusters'
    GetCloudJob.mockRejectedValue(new Error('no-job: that job is no longer here'))
    const wrapper = await mountPage()
    expect(store.discoveryGone).toBe(true)
    expect(store.clusters).toHaveLength(1)
    expect(wrapper.find('[data-testid="cloud-retry-all"]').exists()).toBe(false)
  })

  it('ends a running discovery Go no longer holds, so the wizard can go on', async () => {
    const store = useCloudWizardStore()
    store.provider = 'gcp'
    store.discoveryJobId = 'j1'
    store.setDiscovery(snapshot({ id: 'j1', state: 'running', clusters: [cluster({ key: 'a' })] }))
    store.setSelected(['a'])
    store.step = 'clusters'
    GetCloudJob.mockRejectedValue(new Error('no-job: that job is no longer here'))
    const wrapper = await mountPage()
    expect(store.discoveryRunning).toBe(false)
    expect(store.discovery?.state).toBe('cancelled')
    expect(wrapper.find('[data-testid="cloud-clusters-next"]').attributes('disabled')).toBeUndefined()
    expect(wrapper.find('[data-testid="cloud-stop-and-continue"]').exists()).toBe(false)
  })

  it('takes up the job Go holds when the store knows none', async () => {
    GetActiveCloudJob.mockResolvedValue('j7')
    GetCloudJob.mockResolvedValue(snapshot({ id: 'j7', state: 'done', clusters: [cluster({ key: 'a' })] }))
    const wrapper = await mountPage()
    const store = useCloudWizardStore()
    expect([store.provider, store.discoveryJobId, store.step]).toEqual(['gcp', 'j7', 'clusters'])
    expect(wrapper.find('[data-testid="cloud-clusters-step"]').exists()).toBe(true)
  })

  it('cancels a sign-in from any step, and when it goes', async () => {
    const store = useCloudWizardStore()
    const wrapper = await mountPage()
    store.signingIn = 'ann@example.com'
    await flushPromises()
    await wrapper.find('[data-testid="cloud-sign-in-cancel-all"]').trigger('click')
    expect(CancelCloudSignIn).toHaveBeenCalledOnce()
    wrapper.unmount()
    mounted.splice(mounted.indexOf(wrapper), 1)
    expect(CancelCloudSignIn).toHaveBeenCalledTimes(2)
  })

  it('shows the handoff after the restart, once', async () => {
    localStorage.setItem('vorp:cloud-wizard-handoff', JSON.stringify({
      file: '/home/u/.kube/vorpilot-discovery-vendors.yaml', contexts: ['gcp-demo-europe-west1-main'], at: Date.now(),
    }))
    catalog.clusters = [{ context: 'gcp-demo-europe-west1-main', status: 'CLUSTER_STATUS_HEALTHY' }]
    const wrapper = await mountPage()
    expect(wrapper.find('[data-testid="cloud-result-handoff"]').text()).toContain('vorpilot-discovery-vendors.yaml')
    expect(wrapper.find('[data-testid="cloud-result-state-gcp-demo-europe-west1-main"]').text()).toBe('Connected')
    expect(localStorage.length).toBe(0)
    wrapper.unmount()
    mounted.splice(mounted.indexOf(wrapper), 1)

    const later = await mountPage()
    expect(later.find('[data-testid="cloud-result-handoff"]').exists()).toBe(false)
  })

  it('starts over from the handoff at the first step, URL included', async () => {
    localStorage.setItem('vorp:cloud-wizard-handoff', JSON.stringify({ file: '/f', contexts: [], at: Date.now() }))
    route.query = { step: 'result' }
    const wrapper = await mountPage()
    await wrapper.find('[data-testid="cloud-result-again"]').trigger('click')
    await flushPromises()
    expect(route.query.step).toBe('provider')
    expect(wrapper.find('[data-testid="cloud-provider-step"]').exists()).toBe(true)
  })
})
