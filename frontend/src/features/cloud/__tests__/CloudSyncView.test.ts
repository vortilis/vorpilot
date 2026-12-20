/**
 * CloudSyncView.test.ts — the sync page over a mocked Go: it starts a sync
 * when Go holds none; each cloud's progress apart, a failed list of a CLI's
 * identities said with a retry; the finding's groups (changed chosen, new and
 * gone not, not checked with the reason); choosing a gone entry says what it
 * has open in the app; the choice is previewed (a deleted current context
 * said) and written, the result in place of the button at once; the whole
 * sync is cancelled from the header, an identity from its cloud's part; a
 * sign-in that never answers is said above and cancelled there, or when the
 * page goes.
 */
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { reactive } from 'vue'
import { createPinia, setActivePinia } from 'pinia'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { backend } from '../../../../wailsjs/go/models'
import { cluster, snapshot, unit } from './cloudFixture'

const GetCloudJob = vi.fn()
const StartCloudSync = vi.fn()
const PreviewCloudSync = vi.fn()
const WriteCloudSync = vi.fn()
const RetryCloudUnits = vi.fn()
const CancelCloudJob = vi.fn()
const CloudSignIn = vi.fn()
const CancelCloudSignIn = vi.fn()
vi.mock('../../../../wailsjs/go/backend/ScoutBackend', () => ({
  CancelCloudJob: (id: string, p: string, i: string) => CancelCloudJob(id, p, i),
  GetActiveCloudJob: vi.fn().mockResolvedValue(''),
  GetCloudJob: (id: string) => GetCloudJob(id),
  StartCloudSync: () => StartCloudSync(),
  PreviewCloudSync: (req: unknown) => PreviewCloudSync(req),
  WriteCloudSync: (req: unknown) => WriteCloudSync(req),
  RetryCloudUnits: (id: string, units: string[]) => RetryCloudUnits(id, units),
  CancelCloudSignIn: () => CancelCloudSignIn(),
  CloudSignIn: (p: string, i: string) => CloudSignIn(p, i),
  CloseCloudJob: vi.fn().mockResolvedValue(undefined),
  IgnoreCloudCluster: vi.fn(),
  UndoKubeconfigEdit: vi.fn(),
}))
vi.mock('../../../../wailsjs/runtime/runtime', () => ({ EventsOn: () => () => {} }))
// The shell read's status has its own tests (ShellEnvBanner.test.ts).
vi.mock('@/composables/useShellEnv', async () => {
  const { ref } = await import('vue')
  return { useShellEnv: () => ({ status: ref(null) }) }
})
vi.mock('@/composables/usePlatform', () => ({ reloadApp: vi.fn(), isDesktopMode: () => true, isMac: () => false }))
vi.mock('vue-router', () => ({ useRouter: () => ({ back: vi.fn(), push: vi.fn() }) }))

const app = reactive({ open: '' as string })
vi.mock('@/stores/pinnedViewsStore', () => ({ usePinnedViewsStore: () => ({ pinnedViews: [] }) }))
vi.mock('@/stores/bottomPanelStore', () => ({ useBottomPanelStore: () => ({ tabs: [] }) }))
vi.mock('@/stores/portForwardStore', () => ({ usePortForwardStore: () => ({ sessions: new Map() }) }))
vi.mock('@/stores/contextStore', () => ({ useContextStore: () => ({ get cluster() { return app.open } }) }))

const { default: CloudSyncView } = await import('../CloudSyncView.vue')

function entry(key: string, fields: Partial<backend.CloudSyncEntry> = {}): backend.CloudSyncEntry {
  return backend.CloudSyncEntry.createFrom({
    key, provider: 'aws', identity: 'prod', scope: 'eu-west-3', region: 'eu-west-3', clusterId: key, name: key,
    contexts: [key], files: ['/home/u/.kube/config'], server: 'https://old.example', newServer: '', caChanged: false, reason: '', ...fields,
  })
}

const mounted: VueWrapper[] = []
async function mountPage(sync: backend.CloudJobSnapshot): Promise<VueWrapper> {
  StartCloudSync.mockResolvedValue('s1')
  GetCloudJob.mockResolvedValue(sync)
  const wrapper = mount(CloudSyncView)
  mounted.push(wrapper)
  await flushPromises()
  return wrapper
}

describe('CloudSyncView', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    for (const fn of [GetCloudJob, StartCloudSync, PreviewCloudSync, WriteCloudSync, RetryCloudUnits, CancelCloudJob, CloudSignIn, CancelCloudSignIn]) {
      fn.mockReset()
    }
    app.open = ''
  })
  afterEach(() => {
    for (const wrapper of mounted.splice(0)) wrapper.unmount()
    vi.useRealTimers()
  })

  it('shows each cloud apart, and a list of identities that failed with a retry', async () => {
    const wrapper = await mountPage(snapshot({
      id: 's1', kind: 'sync', provider: '', state: 'done',
      units: [
        unit({ id: 'i1', provider: 'aws', stage: 'identities', identity: '', state: 'failed', message: 'aws is not installed' }),
        unit({ id: 'i2', provider: 'gcp', stage: 'identities', identity: '', state: 'done' }),
        unit({ id: 's2', provider: 'gcp', stage: 'sign-in', identity: 'ann@example.com', state: 'done' }),
      ],
      sync: backend.CloudSyncDiff.createFrom({ new: [], gone: [], changed: [], notChecked: [], inSync: 0 }),
    }))
    expect(StartCloudSync).toHaveBeenCalledOnce()
    expect(wrapper.find('[data-testid="cloud-sync-progress-aws"]').text()).toContain('could not be listed: aws is not installed')
    expect(wrapper.find('[data-testid="cloud-progress-ann@example.com"]').exists()).toBe(true)
    expect(wrapper.findAll('[data-testid="cloud-sync-progress-aws"] li')).toHaveLength(0) // no identity row of its own
    RetryCloudUnits.mockResolvedValue(undefined)
    await wrapper.find('[data-testid="cloud-sync-progress-aws"] button').trigger('click')
    expect(RetryCloudUnits).toHaveBeenCalledWith('s1', ['i1'])
  })

  it('cancels the whole sync from its header only, not from a cloud\'s part', async () => {
    const wrapper = await mountPage(snapshot({
      id: 's1', kind: 'sync', provider: '', state: 'running',
      units: [unit({ id: 'c1', provider: 'aws', stage: 'clusters', identity: 'prod', state: 'running' })],
    }))
    expect(wrapper.find('[data-testid="cloud-cancel-all"]').exists()).toBe(false)
    CancelCloudJob.mockResolvedValue(undefined)
    await wrapper.find('[data-testid="cloud-sync-cancel"]').trigger('click')
    expect(CancelCloudJob).toHaveBeenCalledWith('s1', '', '')
    await wrapper.find('[data-testid="cloud-cancel-prod"]').trigger('click')
    expect(CancelCloudJob).toHaveBeenLastCalledWith('s1', 'aws', 'prod')
  })

  it('says a sign-in from a row above, with its cloud, and cancels it there and when the page goes', async () => {
    const wrapper = await mountPage(snapshot({
      id: 's1', kind: 'sync', provider: '', state: 'done',
      units: [unit({ id: 'a', provider: 'aws', stage: 'sign-in', identity: 'prod', state: 'failed', class: 'sign-in-required' })],
    }))
    expect(wrapper.find('[data-testid="cloud-sign-in-running"]').exists()).toBe(false)
    CloudSignIn.mockReturnValue(new Promise(() => {})) // the browser window was closed: the CLI never answers
    await wrapper.find('[data-testid="cloud-progress-sign-in-prod"]').trigger('click')
    await flushPromises()
    expect(CloudSignIn).toHaveBeenCalledWith('aws', 'prod')
    expect(wrapper.find('[data-testid="cloud-progress-sign-in-prod"]').attributes('disabled')).toBeDefined()
    expect(wrapper.find('[data-testid="cloud-sign-in-running"]').text()).toContain('Finish the sign-in of prod (AWS) in the browser')
    CancelCloudSignIn.mockResolvedValue(undefined)
    await wrapper.find('[data-testid="cloud-sign-in-cancel-all"]').trigger('click')
    expect(CancelCloudSignIn).toHaveBeenCalledOnce()
    wrapper.unmount()
    mounted.splice(mounted.indexOf(wrapper), 1)
    expect(CancelCloudSignIn).toHaveBeenCalledTimes(2)
  })

  it('offers what the sync found, warns of what a deletion closes, previews and writes the choice', async () => {
    app.open = 'gone-one'
    const wrapper = await mountPage(snapshot({
      id: 's1', kind: 'sync', provider: '', state: 'done',
      clusters: [cluster({ key: 'n1', provider: 'aws', name: 'fresh', identity: 'prod' })],
      sync: backend.CloudSyncDiff.createFrom({
        new: ['n1'],
        changed: [entry('moved', { newServer: 'https://new.example', caChanged: true })],
        gone: [entry('gone-one')],
        notChecked: [entry('elsewhere', { reason: 'its sign-in check did not pass' })],
        inSync: 3,
      }),
    }))
    expect(wrapper.find('[data-testid="cloud-sync-summary"]').text()).toContain('3 entries are as the clouds have them')
    expect(wrapper.find('[data-testid="cloud-sync-new-hint"]').text()).toContain('no kubeconfig file holds yet')
    expect(wrapper.find('[data-testid="cloud-sync-ignore-fresh"]').text()).toBe('Ignore')
    const changed = wrapper.find('[data-testid="cloud-sync-changed-moved"]').text()
    expect(changed).toContain('https://old.example')
    expect(changed).toContain('https://new.example')
    expect(wrapper.find('[data-testid="cloud-sync-not-checked"]').text()).toContain('its sign-in check did not pass')
    expect(wrapper.find('[data-testid="cloud-sync-gone-warnings"]').exists()).toBe(false)
    await wrapper.find('[data-testid="cloud-sync-gone-gone-one"] button[role="checkbox"]').trigger('click')
    expect(wrapper.find('[data-testid="cloud-sync-gone-warnings"]').text()).toContain('gone-one is open: the app leaves it.')

    PreviewCloudSync.mockResolvedValue(backend.CloudSyncPreview.createFrom({
      file: '', exists: true, needsRestart: false, entries: [],
      replaced: [entry('moved', { newServer: 'https://new.example' })],
      deleted: [{ kind: 'context', name: 'gone-one', file: '/home/u/.kube/config' }], kept: [], revealed: [], skipped: [],
      hashes: { '/home/u/.kube/config': 'h' }, currentContext: 'gone-one',
    }))
    vi.advanceTimersByTime(300)
    await flushPromises()
    expect(PreviewCloudSync.mock.calls.at(-1)?.[0]).toMatchObject({ jobId: 's1', add: [], replace: ['moved'], delete: ['gone-one'] })
    expect(wrapper.find('[data-testid="cloud-sync-review-current"]').text()).toContain("gone-one is kubectl's current context")
    expect(wrapper.find('[data-testid="cloud-sync-write"]').text()).toBe('Write 2 changes')
    WriteCloudSync.mockResolvedValue('w1')
    let answer: (s: backend.CloudJobSnapshot) => void = () => {}
    GetCloudJob.mockReturnValue(new Promise<backend.CloudJobSnapshot>((resolve) => { answer = resolve }))
    await wrapper.find('[data-testid="cloud-sync-write"]').trigger('click')
    await flushPromises()
    // Until the write's snapshot comes, its place shows, not a second Write button.
    expect(wrapper.find('[data-testid="cloud-sync-write"]').exists()).toBe(false)
    answer(snapshot({ id: 'w1', kind: 'sync-write', provider: '', state: 'running' }))
    await flushPromises()
    expect(WriteCloudSync.mock.calls[0][0]).toMatchObject({ replace: ['moved'], delete: ['gone-one'], hashes: { '/home/u/.kube/config': 'h' } })
    expect(wrapper.find('[data-testid="cloud-sync-result"]').text()).toContain('Writing')
  })
})
