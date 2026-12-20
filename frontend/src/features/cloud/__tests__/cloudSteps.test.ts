/**
 * cloudSteps.test.ts — the wizard's steps over a mocked Go:
 *   - write: one preview per burst of changes, an older answer dropped, a
 *     problem shown on its row and stopping the write, a replaced entry
 *     said on its row; a changed name template previewed, its refusal shown
 *     under it, Reset back to the cloud's default;
 *   - clusters: "Stop listing and continue" cancels the rest and goes on; a
 *     sign-in check that passed with something to say says it; the list of
 *     all scopes is named in the cloud's words, can be cancelled while it
 *     runs (no share done or time left said meanwhile) and says why it failed;
 *   - the table: marks; "choose all" leaves a cluster added before, which
 *     its own click chooses, and an ignored one; one not ready cannot be
 *     chosen; a row ignores its cluster, or stops, once at a time;
 *   - a project typed by hand must be a project id, a region a region;
 *     "choose all" takes the filtered ones; all of them shows every one
 *     chosen and fixed;
 *   - the first step lists the ignored clusters, each can stop being ignored;
 *   - AWS profiles: the cloud's notes, the SSO session on its row, keys and
 *     roles in a group of their own, signing in outside;
 *   - result: "Restart now" saves the handoff, then restarts; a write Go lost
 *     unseen lists nothing as left out.
 */
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { reactive } from 'vue'
import { createPinia, setActivePinia } from 'pinia'
import { flushPromises, mount } from '@vue/test-utils'
import { backend } from '../../../../wailsjs/go/models'
import { providerTerms } from '../cloudModel'
import { cluster, snapshot, unit } from './cloudFixture'

const PreviewCloudWrite = vi.fn()
const CancelCloudJob = vi.fn()
const GetCloudIgnored = vi.fn()
const UnignoreCloudCluster = vi.fn()
vi.mock('../../../../wailsjs/go/backend/ScoutBackend', () => ({
  GetCloudConnections: vi.fn().mockResolvedValue([]),
  GetCloudIgnored: () => GetCloudIgnored(),
  IgnoreCloudCluster: vi.fn(),
  UnignoreCloudCluster: (p: string, id: string) => UnignoreCloudCluster(p, id),
  GetCloudTools: vi.fn(),
  GetCloudIdentities: vi.fn(),
  GetCloudScopes: vi.fn(),
  CloudSignIn: vi.fn(),
  CancelCloudSignIn: vi.fn(),
  RetryCloudUnits: vi.fn(),
  StartCloudDiscovery: vi.fn(),
  CancelCloudJob: (id: string, identity: string) => CancelCloudJob(id, identity),
  PreviewCloudWrite: (req: unknown) => PreviewCloudWrite(req),
  WriteCloudClusters: vi.fn(),
  CloseCloudJob: vi.fn(),
  UndoKubeconfigEdit: vi.fn(),
}))
const reloadApp = vi.fn()
vi.mock('@/composables/usePlatform', () => ({ reloadApp: () => reloadApp(), isDesktopMode: () => true, isMac: () => false }))
vi.mock('@/stores/clustersStore', () => ({ useClustersStore: () => reactive({ clusters: [] }) }))
// The shell read's status has its own tests (ShellEnvBanner.test.ts).
vi.mock('@/composables/useShellEnv', async () => {
  const { ref } = await import('vue')
  return { useShellEnv: () => ({ status: ref(null) }) }
})
vi.mock('vue-router', () => ({ useRouter: () => ({ push: vi.fn() }) }))

const { useCloudWizardStore } = await import('../cloudWizardStore')
const { default: CloudWriteStep } = await import('../CloudWriteStep.vue')
const { default: CloudClustersStep } = await import('../CloudClustersStep.vue')
const { default: CloudClusterTable } = await import('../CloudClusterTable.vue')
const { default: CloudScopeList } = await import('../CloudScopeList.vue')
const { default: CloudResultStep } = await import('../CloudResultStep.vue')
const { default: CloudIdentityStep } = await import('../CloudIdentityStep.vue')
const { default: CloudProgress } = await import('../CloudProgress.vue')
const { default: CloudProviderStep } = await import('../CloudProviderStep.vue')

function preview(entries: Partial<backend.CloudPlannedEntry>[]): backend.CloudWritePreview {
  return backend.CloudWritePreview.createFrom({
    file: '/home/u/.kube/vorpilot-discovery-vendors.yaml', exists: false, needsRestart: true, hashes: {},
    entries: entries.map(e => ({ key: 'a', name: 'gcp-demo-europe-west1-main', problem: '', added: '', replaces: '', staticCredentials: false, ...e })),
  })
}

function deferred<T>() {
  let resolve!: (value: T) => void
  const promise = new Promise<T>((res) => { resolve = res })
  return { promise, resolve }
}

function storeWithDiscovery(state = 'done') {
  const store = useCloudWizardStore()
  store.provider = 'gcp'
  store.discoveryJobId = 'j1'
  store.setDiscovery(snapshot({ id: 'j1', state, clusters: [cluster({ key: 'a', name: 'main' })] }))
  store.setSelected(['a'])
  return store
}

describe('cloud wizard steps', () => {
  beforeEach(() => {
    localStorage.clear()
    setActivePinia(createPinia())
    PreviewCloudWrite.mockReset()
    CancelCloudJob.mockReset()
    GetCloudIgnored.mockReset()
    UnignoreCloudCluster.mockReset()
    reloadApp.mockReset()
  })
  afterEach(() => vi.useRealTimers())

  it('asks for one preview per burst of changes and drops an older answer', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    const store = storeWithDiscovery()
    const first = deferred<backend.CloudWritePreview>()
    PreviewCloudWrite.mockReturnValueOnce(first.promise).mockResolvedValueOnce(preview([{ name: 'prod' }]))
    const wrapper = mount(CloudWriteStep)
    vi.advanceTimersByTime(300)
    expect(PreviewCloudWrite).toHaveBeenCalledTimes(1)

    store.setName('a', 'p')
    store.setName('a', 'pr')
    store.setName('a', 'prod')
    await flushPromises()
    vi.advanceTimersByTime(299)
    expect(PreviewCloudWrite).toHaveBeenCalledTimes(1)
    vi.advanceTimersByTime(1)
    expect(PreviewCloudWrite).toHaveBeenCalledTimes(2)
    await flushPromises()
    first.resolve(preview([{ name: 'stale', problem: 'name-taken' }]))
    await flushPromises()
    expect(wrapper.find('[data-testid="cloud-write-problem"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="cloud-write"]').attributes('disabled')).toBeUndefined()
    expect(wrapper.find('[data-testid="cloud-write-restart"]').exists()).toBe(true)
    wrapper.unmount()
  })

  it('shows a problem on its row and does not write', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    storeWithDiscovery()
    PreviewCloudWrite.mockResolvedValue(preview([{ problem: 'name-taken' }]))
    const wrapper = mount(CloudWriteStep)
    vi.advanceTimersByTime(300)
    await flushPromises()
    expect(wrapper.find('[data-testid="cloud-write-problem"]').text()).toContain('used in the kubeconfig files')
    expect(wrapper.find('[data-testid="cloud-write"]').attributes('disabled')).toBeDefined()
    wrapper.unmount()
  })

  it('asks again for a changed template and shows its refusal under it', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    const store = storeWithDiscovery()
    PreviewCloudWrite.mockResolvedValueOnce(preview([{}]))
      .mockRejectedValueOnce(new Error('template-invalid: the name template is not valid: it needs {name}, or every cluster gets the same name'))
    const wrapper = mount(CloudWriteStep)
    vi.advanceTimersByTime(300)
    await flushPromises()
    await wrapper.find('[data-testid="cloud-name-template"]').setValue('{provider}')
    vi.advanceTimersByTime(300)
    await flushPromises()
    expect((PreviewCloudWrite.mock.calls[1][0] as backend.CloudWriteRequest).nameTemplate).toBe('{provider}')
    expect(wrapper.find('[data-testid="cloud-name-template-error"]').text()).toContain('it needs {name}')
    expect(wrapper.find('[data-testid="cloud-write-preview-error"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="cloud-write"]').attributes('disabled')).toBeDefined()
    expect(localStorage.getItem('vorp:cloud-name-templates') ?? '{}').toBe('{}') // refused: not kept
    PreviewCloudWrite.mockResolvedValue(preview([{}]))
    await wrapper.find('[data-testid="cloud-name-template-reset"]').trigger('click')
    expect(store.nameTemplate).toBe('{provider}-{project}-{region}-{name}')
    vi.advanceTimersByTime(300)
    await flushPromises()
    expect(wrapper.find('[data-testid="cloud-name-template-error"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('says on its row that a cluster written before replaces its entry', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    storeWithDiscovery()
    PreviewCloudWrite.mockResolvedValue(preview([{ added: 'marker', replaces: 'gcp-demo-europe-west1-main' }]))
    const wrapper = mount(CloudWriteStep)
    vi.advanceTimersByTime(300)
    await flushPromises()
    expect(wrapper.find('[data-testid="cloud-write-note"]').text()).toBe('replaces its entry gcp-demo-europe-west1-main in this file')
    expect(wrapper.find('[data-testid="cloud-write"]').attributes('disabled')).toBeUndefined()
    wrapper.unmount()
  })

  it('stops listing and goes on with what was found', async () => {
    const store = storeWithDiscovery('running')
    CancelCloudJob.mockResolvedValue(undefined)
    const wrapper = mount(CloudClustersStep)
    expect(wrapper.find('[data-testid="cloud-clusters-next"]').attributes('disabled')).toBeDefined()
    await wrapper.find('[data-testid="cloud-stop-and-continue"]').trigger('click')
    await flushPromises()
    expect(CancelCloudJob).toHaveBeenCalledWith('j1', '')
    expect(store.step).toBe('write')
    wrapper.unmount()
  })

  it('says what a sign-in check that passed had to say, and a failed one\'s reason', () => {
    const units = [
      unit({ id: 's1', stage: 'sign-in', identity: 'milan', state: 'done', class: 'region-not-enabled', message: 'the profile\'s region eu-south-1 is not enabled' }),
      unit({ id: 's2', stage: 'sign-in', identity: 'plain', state: 'done' }),
      unit({ id: 's3', stage: 'sign-in', identity: 'broken', state: 'failed', message: 'the profile\'s keys are not valid' }),
    ]
    const wrapper = mount(CloudProgress, {
      props: { snapshot: snapshot({ provider: 'aws', state: 'done', units }), live: true, terms: providerTerms('aws'), signInAllowed: () => true, signingIn: '' },
    })
    expect(wrapper.find('[data-testid="cloud-progress-notice-milan"]').text()).toContain('eu-south-1 is not enabled')
    expect(wrapper.find('[data-testid="cloud-progress-notice-plain"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="cloud-progress-notice-broken"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="cloud-progress-broken"]').text()).toContain('keys are not valid')
  })

  it('marks clusters and chooses only those that can be chosen', async () => {
    const clusters = [
      cluster({ key: 'a', name: 'a' }),
      cluster({ key: 'b', name: 'b', added: 'marker' }),
      cluster({ key: 'c', name: 'c', notReady: true }),
      cluster({ key: 'd', name: 'd', privateOnly: true, added: 'server' }),
    ]
    const wrapper = mount(CloudClusterTable, { props: { clusters, selected: [], terms: providerTerms('gcp'), ignoring: () => false } })
    expect(wrapper.find('[data-testid="cloud-cluster-b"] [data-testid="cloud-mark-added"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="cloud-cluster-c"] [data-testid="cloud-mark-not-ready"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="cloud-cluster-d"] [data-testid="cloud-mark-private"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="cloud-cluster-d"] [data-testid="cloud-mark-same-address"]').exists()).toBe(true)
    expect(wrapper.findAll('[data-testid="cloud-cluster-status"]')).toHaveLength(0)
    await wrapper.find('[data-testid="cloud-clusters-all"]').trigger('click')
    expect(wrapper.emitted('update:selected')?.[0]).toEqual([['a', 'd']])
    await wrapper.find('[data-testid="cloud-cluster-b"] button[role="checkbox"]').trigger('click')
    expect(wrapper.emitted('update:selected')?.[1]).toEqual([['b']])
    expect(wrapper.find('[data-testid="cloud-cluster-c"] button[role="checkbox"]').attributes('disabled')).toBeDefined()
    await wrapper.setProps({ clusters: [...clusters, cluster({ key: 'e', name: 'e', status: 'DEGRADED' })] })
    expect(wrapper.find('[data-testid="cloud-cluster-e"] [data-testid="cloud-cluster-status"]').text()).toBe('degraded')
  })

  it('ignores a cluster from its row, and "choose all" leaves an ignored one', async () => {
    const clusters = [cluster({ key: 'a', name: 'a' }), cluster({ key: 'b', name: 'b', id: 'b', ignored: true })]
    const wrapper = mount(CloudClusterTable, {
      props: { clusters, selected: [], terms: providerTerms('gcp'), ignoring: (c: backend.CloudCluster) => c.key === 'a' },
    })
    expect(wrapper.find('[data-testid="cloud-cluster-b"] [data-testid="cloud-mark-ignored"]').exists()).toBe(true)
    await wrapper.find('[data-testid="cloud-clusters-all"]').trigger('click')
    expect(wrapper.emitted('update:selected')?.[0]).toEqual([['a']])
    expect(wrapper.find('[data-testid="cloud-ignore-a"]').attributes('disabled')).toBeDefined()
    expect(wrapper.find('[data-testid="cloud-ignore-b"]').text()).toBe('Stop ignoring')
    await wrapper.find('[data-testid="cloud-ignore-b"]').trigger('click')
    expect(wrapper.emitted('ignore')).toEqual([[clusters[1], false]])
  })

  it('shows every scope chosen and fixed while all of them are listed', async () => {
    const scopes = ['eu-central-1', 'us-east-1'].map(id => backend.CloudScope.createFrom({ id, label: id, detail: '' }))
    const wrapper = mount(CloudScopeList, {
      props: {
        identity: 'prod', scopes, chosen: [], all: false, remember: false, remembered: false, loading: false, canSignIn: true, signingIn: false, terms: providerTerms('aws'),
      },
    })
    await wrapper.find('[data-testid="cloud-scopes-all"]').trigger('click')
    expect(wrapper.emitted('update:all')).toEqual([[true]])
    await wrapper.setProps({ all: true })
    expect(wrapper.find('[data-testid="cloud-scopes-count"]').text()).toBe('all 2 found so far')
    expect(wrapper.find('[data-testid="cloud-scopes-choose-all"]').attributes('disabled')).toBeDefined()
  })

  it('shows the list of all scopes: its stage in the cloud\'s words, while it runs, and why it failed', () => {
    const running = mount(CloudProgress, {
      props: {
        snapshot: snapshot({
          provider: 'aws', state: 'running',
          units: [unit({ id: 's1', stage: 'sign-in', identity: 'prod', state: 'done' }), unit({ id: 'l1', stage: 'scopes', identity: 'prod', state: 'running' })],
        }),
        live: true, terms: providerTerms('aws'), signInAllowed: () => true, signingIn: '',
      },
    })
    expect(running.find('[data-testid="cloud-stage-scopes"]').text()).toBe('Region lists 0/1')
    expect(running.find('[data-testid="cloud-progress-listing-prod"]').exists()).toBe(true)
    expect(running.find('[data-testid="cloud-cancel-prod"]').exists()).toBe(true)
    // The work left is unknown until the regions are listed: no share done, no time left.
    expect(running.find('[data-testid="cloud-progress-bar"]').classes()).toContain('animate-pulse')
    expect(running.find('[data-testid="cloud-estimate"]').exists()).toBe(false)

    const failed = mount(CloudProgress, {
      props: {
        snapshot: snapshot({
          provider: 'aws', state: 'done',
          units: [
            unit({ id: 's1', stage: 'sign-in', identity: 'prod', state: 'done' }),
            unit({ id: 'l1', stage: 'scopes', identity: 'prod', state: 'failed', message: 'not allowed to list regions' }),
          ],
        }),
        live: true, terms: providerTerms('aws'), signInAllowed: () => true, signingIn: '',
      },
    })
    expect(failed.find('[data-testid="cloud-progress-scope-list-prod"]').text()).toBe('Regions not listed: not allowed to list regions')
    expect(failed.find('[data-testid="cloud-retry-prod"]').exists()).toBe(true)
    expect(failed.text()).not.toContain('not listed, or listed in part')
  })

  it('lists the ignored clusters on the first step, each of which can stop being ignored', async () => {
    GetCloudIgnored.mockResolvedValue([backend.CloudIgnoredCluster.createFrom({ provider: 'aws', id: 'arn:x', name: 'legacy', region: 'us-east-1' })])
    UnignoreCloudCluster.mockResolvedValue(undefined)
    const wrapper = mount(CloudProviderStep)
    await flushPromises()
    expect(wrapper.find('[data-testid="cloud-ignored-legacy"]').text()).toContain('us-east-1')
    await wrapper.find('[data-testid="cloud-unignore-legacy"]').trigger('click')
    await flushPromises()
    expect(UnignoreCloudCluster).toHaveBeenCalledWith('aws', 'arn:x')
    expect(wrapper.find('[data-testid="cloud-ignored"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('takes a project typed by hand only when it is a project id', async () => {
    const scopes = ['alpha-project', 'beta-project', 'gamma-other'].map(id => backend.CloudScope.createFrom({ id, label: id, detail: '' }))
    const wrapper = mount(CloudScopeList, {
      props: {
        identity: 'ann@example.com', scopes, chosen: [], all: false, remember: false, remembered: false, loading: false, canSignIn: true, signingIn: false,
        terms: providerTerms('gcp'),
      },
    })
    await wrapper.find('[data-testid="cloud-scope-typed"]').setValue('--impersonate=x')
    await wrapper.find('form').trigger('submit')
    expect(wrapper.emitted('add')).toBeUndefined()
    expect(wrapper.text()).toContain('Not a project id.')
    await wrapper.find('[data-testid="cloud-scope-typed"]').setValue('hidden-project')
    await wrapper.find('form').trigger('submit')
    expect(wrapper.emitted('add')?.[0]).toEqual(['hidden-project'])

    await wrapper.find('[data-testid="cloud-scopes-filter"]').setValue('project')
    await wrapper.find('[data-testid="cloud-scopes-choose-all"]').trigger('click')
    expect(wrapper.emitted('update:chosen')?.at(-1)).toEqual([['alpha-project', 'beta-project']])
  })

  it('takes a region typed by hand only when it is a region', async () => {
    const wrapper = mount(CloudScopeList, {
      props: { identity: 'prod', scopes: [], chosen: [], all: false, remember: false, remembered: false, loading: false, canSignIn: true, signingIn: false, terms: providerTerms('aws') },
    })
    for (const bad of ['--region=x', 'EU-WEST-3', 'eu-west']) {
      await wrapper.find('[data-testid="cloud-scope-typed"]').setValue(bad)
      await wrapper.find('form').trigger('submit')
    }
    expect(wrapper.emitted('add')).toBeUndefined()
    expect(wrapper.text()).toContain('Not a region id.')
    for (const good of ['eu-west-3', 'us-gov-west-1', 'cn-north-1']) {
      await wrapper.find('[data-testid="cloud-scope-typed"]').setValue(good)
      await wrapper.find('form').trigger('submit')
    }
    expect(wrapper.emitted('add')).toEqual([['eu-west-3'], ['us-gov-west-1'], ['cn-north-1']])
  })

  it('shows AWS profiles: the cloud\'s notes, the SSO session, keys and roles apart', async () => {
    const store = useCloudWizardStore()
    store.provider = 'aws'
    store.identities = [
      backend.CloudIdentity.createFrom({ id: 'corp', label: 'corp', signInGroup: 'SSO session corp', default: true, kind: 'user', notes: [] }),
      backend.CloudIdentity.createFrom({ id: 'ua', label: 'ua', signInGroup: '', default: false, kind: 'service', notes: [] }),
    ]
    store.identityNotes = ['Your shell exports AWS keys (AWS_ACCESS_KEY_ID) without a profile.']
    const wrapper = mount(CloudIdentityStep)
    expect(wrapper.find('[data-testid="cloud-identities-note"]').text()).toContain('without a profile')
    expect(wrapper.find('[data-testid="cloud-identity-corp"] [data-testid="cloud-identity-group"]').text()).toBe('Signs in with SSO session corp')
    expect(wrapper.find('[data-testid="cloud-sign-in-corp"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="cloud-sign-in-ua"]').exists()).toBe(false)
    expect(wrapper.text()).toContain('Keys and roles')
    expect(wrapper.find('[data-testid="cloud-identity-ua"]').text()).toContain('Signs in outside VorPilot: with keys, a role, a credential_process or aws login')
    expect(wrapper.text()).not.toContain('Service accounts')
    expect(wrapper.text()).not.toContain('impersonation')
    store.identities = []
    await flushPromises()
    expect(wrapper.find('[data-testid="cloud-identities-empty"]').text()).toContain('(aws configure sso)')
  })

  it('says nothing was left out of a write Go lost unseen', () => {
    const store = useCloudWizardStore()
    store.writeJobId = 'w1'
    store.setWrite(snapshot({ id: 'w1', kind: 'write', state: 'running', units: [unit({ id: 'c1', stage: 'credentials', cluster: 'a', state: 'running' })] }))
    store.writeLost()
    const wrapper = mount(CloudResultStep, { props: { handoff: null } })
    expect(wrapper.find('[data-testid="cloud-result-gone"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="cloud-result-left-out"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('saves the handoff, then restarts', async () => {
    const store = useCloudWizardStore()
    store.writeJobId = 'w1'
    store.setWrite(snapshot({
      id: 'w1', kind: 'write', state: 'done', sourceJobId: 'j1',
      result: backend.CloudWriteResult.createFrom({
        editId: 'e1', file: '/home/u/.kube/vorpilot-discovery-vendors.yaml', needsRestart: true, notSelected: false, error: '',
        written: [{ key: 'a', name: 'gcp-demo-europe-west1-main' }],
      }),
    }))
    const wrapper = mount(CloudResultStep, { props: { handoff: null } })
    await wrapper.find('[data-testid="cloud-result-restart"]').trigger('click')
    await flushPromises()
    const saved = JSON.parse(localStorage.getItem('vorp:cloud-wizard-handoff') ?? '{}')
    expect(saved).toMatchObject({ file: '/home/u/.kube/vorpilot-discovery-vendors.yaml', contexts: ['gcp-demo-europe-west1-main'] })
    expect(reloadApp).toHaveBeenCalledOnce()
    wrapper.unmount()
  })
})
