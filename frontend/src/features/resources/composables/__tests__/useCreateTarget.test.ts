/**
 * useCreateTarget.test.ts — the create page finds what it creates from the URL,
 * over the real discovery store: it waits for discovery of its own cluster;
 * a kind with a form of its own gets it, any other kind created by hand (or
 * another version) the generic page; the found answer is kept when discovery
 * reopens; a kind the cluster does not serve is missing; one not created by
 * hand says where its list is (none without the verb list); a bare plural
 * several groups serve offers the creatable ones, the address of each naming
 * its own group.
 */
import { describe, it, expect, beforeEach, vi } from 'vitest'
import { nextTick, ref } from 'vue'
import { setActivePinia, createPinia } from 'pinia'

type Snapshot = (snapshot: Record<string, unknown>) => void
const snaps: Snapshot[] = []
const mockClient = {
  watchKubernetesApiDiscovery: vi.fn((_req: unknown, cb: Snapshot) => {
    snaps.push(cb)
    return () => {}
  }),
}
vi.mock('@/services/scoutClient', () => ({ isWailsMode: false, useScoutClient: () => mockClient }))
vi.mock('@/stores/subscriptionDebugStore', () => ({
  useSubscriptionDebugStore: () => ({ reportSubscribe: vi.fn(), reportEvent: vi.fn(), confirmUnsubscribe: vi.fn() }),
}))

import { useDiscoveryStore } from '@/stores/discoveryStore'
import { useCreateTarget } from '../useCreateTarget'
import { createPageLocation, type CreateTarget } from '../../createForm/createTargets'

const VERBS = ['create', 'get', 'list']
const DEPLOYMENTS = { name: 'deployments', group: 'apps', version: 'v1', kind: 'Deployment', namespaced: true, verbs: VERBS }
const POD_TEMPLATES = { name: 'podtemplates', group: '', version: 'v1', kind: 'PodTemplate', namespaced: true, verbs: VERBS }
const WIDGETS_A = { name: 'widgets', group: 'a.example.com', version: 'v1', kind: 'Widget', namespaced: true, verbs: VERBS }
const WIDGETS_B = { ...WIDGETS_A, group: 'b.example.com' }

async function discover(clusterId: string, resources: object[]): Promise<void> {
  const discovery = useDiscoveryStore()
  if (discovery.currentClusterId !== clusterId) await discovery.subscribeToCluster(clusterId)
  snaps[snaps.length - 1]({ clusterId, resources, resourceCount: resources.length })
}

describe('useCreateTarget', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    snaps.length = 0
  })

  it('waits for discovery of its own cluster, then finds the workload', async () => {
    const { state } = useCreateTarget(ref('prod'), ref('deployments'))
    expect(state.value.status).toBe('loading')
    await discover('other', [DEPLOYMENTS])
    await nextTick()
    expect(state.value.status).toBe('loading')
    await discover('prod', [DEPLOYMENTS])
    await nextTick()
    expect(state.value).toMatchObject({
      status: 'ready',
      page: { family: 'workload' },
      target: { group: 'apps', version: 'v1', kind: 'Deployment', namespaced: true, resource: 'deployments' },
    })
  })

  it('keeps the found target when discovery reopens', async () => {
    await discover('prod', [DEPLOYMENTS])
    const { state } = useCreateTarget(ref('prod'), ref('apps.deployments'))
    await discover('prod', [])
    await nextTick()
    expect(state.value.status).toBe('ready')
  })

  it('gives any other kind, or another version, the generic page', async () => {
    await discover('prod', [POD_TEMPLATES, { ...DEPLOYMENTS, version: 'v1beta2' }])
    expect(useCreateTarget(ref('prod'), ref('podtemplates')).state.value).toMatchObject({ status: 'ready', page: { family: 'generic' } })
    expect(useCreateTarget(ref('prod'), ref('apps.deployments')).state.value).toMatchObject({ status: 'ready', page: { family: 'generic' } })
  })

  it('says why a kind gets no page: not served, or not created by hand', async () => {
    await discover('prod', [
      { ...DEPLOYMENTS, name: 'jobs', group: 'batch', kind: 'Job', verbs: ['list'] },
      { name: 'nodes', group: '', version: 'v1', kind: 'Node', namespaced: false, verbs: VERBS },
      { name: 'tokenreviews', group: 'authentication.k8s.io', version: 'v1', kind: 'TokenReview', namespaced: false, verbs: ['create'] },
    ])
    expect(useCreateTarget(ref('prod'), ref('missing')).state.value).toEqual({ status: 'missing' })
    expect(useCreateTarget(ref('prod'), ref('batch.jobs')).state.value).toEqual({ status: 'not-creatable', kind: 'Job', listKey: 'batch.jobs' })
    expect(useCreateTarget(ref('prod'), ref('nodes')).state.value).toEqual({ status: 'not-creatable', kind: 'Node', listKey: 'nodes' })
    expect(useCreateTarget(ref('prod'), ref('tokenreviews')).state.value)
      .toEqual({ status: 'not-creatable', kind: 'TokenReview', listKey: null })
  })

  it('a bare plural several groups serve offers the creatable ones; each address names its group', async () => {
    await discover('prod', [WIDGETS_A, WIDGETS_B])
    const { state } = useCreateTarget(ref('prod'), ref('widgets'))
    expect(state.value.status).toBe('choice')
    const candidates = (state.value as { candidates: CreateTarget[] }).candidates
    expect(candidates.map(c => createPageLocation('prod', c, 'team-a').path))
      .toEqual(['/c/prod/create/a.example.com.widgets', '/c/prod/create/b.example.com.widgets'])
    expect(useCreateTarget(ref('prod'), ref('b.example.com.widgets')).state.value)
      .toMatchObject({ status: 'ready', target: { group: 'b.example.com' } })
  })

  it('one creatable group among several is the only choice; none is not created by hand, with no group’s list', async () => {
    await discover('prod', [WIDGETS_A, { ...WIDGETS_B, verbs: ['list'] }])
    expect(useCreateTarget(ref('prod'), ref('widgets')).state.value)
      .toMatchObject({ status: 'choice', candidates: [{ group: 'a.example.com' }] })
    await discover('prod', [{ ...WIDGETS_A, verbs: ['list'] }, { ...WIDGETS_B, verbs: ['list'] }])
    expect(useCreateTarget(ref('prod'), ref('widgets')).state.value)
      .toEqual({ status: 'not-creatable', kind: 'Widget', listKey: null })
  })
})
