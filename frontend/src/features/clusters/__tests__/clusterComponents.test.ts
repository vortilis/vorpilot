/**
 * clusterComponents.test.ts — the cluster page's parts as the user sees them:
 * the unavailable body (title, cause, steps from the kubeconfig model, Retry
 * vs Sign in, probe in place, presence for the layout), a Clusters card (the
 * problem, warnings, node line, "Open for details" for a sign-in that asks),
 * and a command with placeholders.
 */
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { reactive } from 'vue'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import type { ClusterInfo } from '@/services/adapters/types'

const GetKubeconfigView = vi.fn()
vi.mock('../../../../wailsjs/go/backend/ScoutBackend', () => ({
  GetKubeconfigView: () => GetKubeconfigView(),
  GetKubeconfigSettings: () => Promise.resolve({ envValue: '' }),
}))

const store = reactive({
  clusters: [] as ClusterInfo[],
  probing: new Set<string>(),
  isLive: true,
  getCluster(context: string) { return store.clusters.find(c => c.context === context) },
  probeCluster: vi.fn(),
})
vi.mock('@/stores/clustersStore', () => ({ useClustersStore: () => store }))
const push = vi.fn()
const back = vi.fn()
vi.mock('vue-router', () => ({ useRouter: () => ({ push, back }), useRoute: () => ({ params: {} }) }))

const { default: ClusterUnavailableBody } = await import('../ClusterUnavailableBody.vue')
const { default: ClusterCard } = await import('../components/ClusterCard.vue')
const { default: CommandBlock } = await import('../components/CommandBlock.vue')
const { default: ClusterProviderIcon } = await import('../components/ClusterProviderIcon.vue')
const { unavailableBodyShown } = await import('../unavailableBodyPresence')
const { detectProvider } = await import('../lib/clusterProvider')

function model(contextName: string, exec: Record<string, unknown>) {
  return {
    files: [], currentContext: '', problems: [], loadFails: false, partial: false,
    contexts: [{ id: 'x1', name: contextName, file: '/k', shadowedBy: '', cluster: 'c', user: 'u', namespace: '', clusterId: 'c1', userId: 'u1', current: false }],
    clusters: [{ id: 'c1', name: 'c', file: '/k', shadowedBy: '', server: 'https://gke.example', proxyUrl: '', tls: 'ca-data', caFile: '', tlsServerName: '', used: true }],
    users: [{ id: 'u1', name: 'me', file: '/k', shadowedBy: '', auth: 'exec', certificateFile: '', keyFile: '', tokenFile: '', username: '', actsAs: '', actsAsUid: '', actsAsGroups: [], actsAsExtraKeys: [], used: true, exec }],
  }
}

describe('ClusterUnavailableBody', () => {
  let wrapper: VueWrapper | null = null
  beforeEach(() => {
    store.probeCluster.mockClear()
    store.probing = new Set()
  })
  afterEach(() => {
    wrapper?.unmount()
    wrapper = null
  })

  it('shows the problem and the provider steps, and Retry probes in place', async () => {
    const ctx = 'gke_proj_europe-west3_web'
    store.clusters = [{ name: ctx, context: ctx, server: 'https://gke.example', status: 'CLUSTER_STATUS_UNHEALTHY', provider: 'CLUSTER_PROVIDER_DIRECT', errorMessage: 'Reauthentication failed. cannot prompt during non-interactive execution.' }]
    GetKubeconfigView.mockResolvedValue(model(ctx, { command: 'gke-gcloud-auth-plugin', args: [], env: [], installHint: '', path: '/usr/bin/gke-gcloud-auth-plugin', interaction: 'silent', apiVersion: 'client.authentication.k8s.io/v1', hiddenArgs: 0 }))
    wrapper = mount(ClusterUnavailableBody, { props: { context: ctx } })
    await flushPromises()
    expect(unavailableBodyShown.value).toBe(true)
    expect(wrapper.get('[data-testid="cluster-problem-title"]').text()).toBe(`Couldn't connect to ${ctx}`)
    expect(wrapper.get('[data-testid="cluster-problem-cause"]').text()).toBe('Google Cloud sign-in expired.')
    expect(wrapper.findAll('[data-testid="cluster-command-text"]').map(c => c.text())).toEqual([
      'gcloud auth login',
      'rm -f ~/.kube/gke_gcloud_auth_plugin_cache',
      'gcloud container clusters get-credentials web --location europe-west3 --project proj',
    ])
    expect(wrapper.get('[data-testid="cluster-retry"]').text()).toBe('Retry')
    await wrapper.get('[data-testid="cluster-retry"]').trigger('click')
    expect(store.probeCluster).toHaveBeenCalledWith(ctx)
    await wrapper.get('[data-testid="cluster-details"]').trigger('click')
    expect(push).toHaveBeenCalledWith({ name: 'cluster-page', params: { context: ctx } })
    wrapper.unmount()
    wrapper = null
    expect(unavailableBodyShown.value).toBe(false)
  })

  it('says Sign in for a sign-in that asks', async () => {
    store.clusters = [{ name: 'oidc', context: 'oidc', server: 'https://x', status: 'CLUSTER_STATUS_UNVERIFIED', provider: 'CLUSTER_PROVIDER_DIRECT' }]
    GetKubeconfigView.mockResolvedValue(model('oidc', { command: 'kubectl', args: ['oidc-login', 'get-token'], env: [], installHint: '', path: '/usr/bin/kubectl', interaction: 'unknown', apiVersion: 'client.authentication.k8s.io/v1', hiddenArgs: 0 }))
    wrapper = mount(ClusterUnavailableBody, { props: { context: 'oidc' } })
    await flushPromises()
    expect(wrapper.get('[data-testid="cluster-retry"]').text()).toBe('Sign in')
    expect(wrapper.text()).toContain('A browser may open to sign in.')
  })
})

describe('ClusterCard', () => {
  const healthy: ClusterInfo = { name: 'a', context: 'a', server: 'https://a.example:6443', version: 'v1.31.2', status: 'CLUSTER_STATUS_HEALTHY', provider: 'CLUSTER_PROVIDER_DIRECT' }
  const props = (fields: Record<string, unknown> = {}) => ({
    cluster: healthy, label: 'a', provider: detectProvider({ context: 'a' }), problem: null, bucket: 'connected' as const,
    warnings: [], probing: false, asks: false, observe: () => () => {}, ...fields,
  })

  it('frames a connected cluster green and a failing one red', () => {
    expect(mount(ClusterCard, { props: props() }).classes()).toContain('border-status-success/50')
    const failing = mount(ClusterCard, { props: props({ bucket: 'failing' }) })
    expect(failing.classes()).toContain('border-status-error/50')
    expect(mount(ClusterCard, { props: props({ bucket: 'sign-in' }) }).classes().some(c => c.startsWith('border-status'))).toBe(false)
  })

  it('shows an error no pattern recognised as it is', () => {
    const w = mount(ClusterCard, {
      props: props({
        cluster: { ...healthy, status: 'CLUSTER_STATUS_UNHEALTHY', errorMessage: 'exec plugin: weird failure 42' },
        bucket: 'failing',
        problem: { kind: 'failed', title: 't', cause: 'The connection failed; the full error is below.', steps: [], signIn: false, classified: { id: 'unknown', category: 'unknown', shortMessage: '', solution: '', rawError: '' } },
      }),
    })
    expect(w.get('[data-testid="cluster-card-problem"]').text()).toBe('exec plugin: weird failure 42')
  })

  it('shows the node line of a cluster read in the background', () => {
    const value = { total: 3, ready: 2, regions: { 'eu-west-1': 3 }, clouds: { AWS: 3 }, architectures: {}, operatingSystems: {}, runtimes: {}, kubeletVersions: {}, zones: {} }
    const w = mount(ClusterCard, { props: props({ nodes: { state: 'ready', value } }) })
    expect(w.get('[data-testid="cluster-card-nodes"]').text()).toBe('2/3 nodes ready · eu-west-1 · AWS')
    expect(w.text()).toContain('v1.31.2 · a.example:6443')
  })

  it('says Open for details when the sign-in may ask', () => {
    expect(mount(ClusterCard, { props: props({ asks: true }) }).get('[data-testid="cluster-card-nodes"]').text()).toBe('Open for details')
  })

  it('shows the problem and the warnings, and opens the page', async () => {
    const w = mount(ClusterCard, {
      props: props({
        cluster: { ...healthy, status: 'CLUSTER_STATUS_UNHEALTHY' },
        problem: { kind: 'no-answer', title: 't', cause: 'The API server does not answer.', steps: [], signIn: false },
        warnings: ['Client certificate expires on 2026-12-10'],
      }),
    })
    expect(w.get('[data-testid="cluster-card-problem"]').text()).toBe('The API server does not answer.')
    expect(w.text()).toContain('Client certificate expires on 2026-12-10')
    expect(w.find('[data-testid="cluster-card-nodes"]').exists()).toBe(false)
    await w.trigger('click')
    expect(w.emitted('open')?.[0]).toEqual(['a'])
  })

  it('puts the state under the name and opens by keyboard too', async () => {
    const w = mount(ClusterCard, { props: props({ label: 'gke_example-project_europe-west3_main-production-cluster' }) })
    const name = w.get('[data-testid="cluster-card-name"]')
    expect(name.classes()).toContain('truncate')
    expect(name.attributes('title')).toBe('gke_example-project_europe-west3_main-production-cluster')
    // The state is the name's sibling below it, not beside it in the row.
    expect(name.element.nextElementSibling?.getAttribute('data-testid')).toBe('cluster-status')
    expect(w.attributes('role')).toBe('button')
    await w.trigger('keydown', { key: 'Enter' })
    await w.trigger('keydown', { key: ' ' })
    expect(w.emitted('open')).toHaveLength(2)
  })
})

describe('ClusterProviderIcon', () => {
  it('shows the project logo for Kubernetes, k3s and minikube', () => {
    for (const context of ['lab', 'minikube']) {
      const w = mount(ClusterProviderIcon, { props: { provider: detectProvider({ context }) } })
      expect(w.element.tagName).toBe('IMG')
      expect(w.attributes('src')).toMatch(/\.svg/)
    }
    const k3s = mount(ClusterProviderIcon, { props: { provider: detectProvider({ context: 'x', version: 'v1.31.2+k3s1' }) } })
    expect(k3s.attributes('alt')).toBe('k3s')
  })

  it('shows a cloud provider as a monogram in its colour, never a logo', () => {
    const w = mount(ClusterProviderIcon, { props: { provider: detectProvider({ context: 'gke_p_l_c' }) } })
    expect(w.element.tagName).toBe('SPAN')
    expect(w.text()).toBe('GKE')
    expect(w.attributes('style')).toContain('background-color')
  })
})

describe('CommandBlock', () => {
  it('highlights placeholders and says to fill them in', () => {
    const w = mount(CommandBlock, { props: { command: { text: 'aws sso login --profile <profile>', placeholders: ['profile'] } } })
    expect(w.get('[data-testid="cluster-command-text"]').text()).toBe('aws sso login --profile <profile>')
    expect(w.get('[data-testid="cluster-command-text"] span').text()).toBe('<profile>')
    expect(w.get('[data-testid="cluster-command-placeholders"]').text()).toBe('Replace <profile> before running it.')
  })
})
