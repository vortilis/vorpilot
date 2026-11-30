/**
 * UsageHistorySection.test.ts — the detail-page section: absent
 * without a store, charts and notes with one, "too large" for a refused
 * window, and a node asked for without a namespace.
 */
import { describe, test, expect, vi, beforeEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import type { UsageHistoryRequest, UsageHistoryResponse } from '@/services/adapters/types-stats'
import type { ParsedResource } from '@/composables/useResourceDetail'
import UsageHistorySection from '../UsageHistorySection.vue'
import Sparkline from '@/components/charts/Sparkline.vue'

const getUsageHistory = vi.fn<(req: UsageHistoryRequest) => Promise<UsageHistoryResponse>>()
const listResources = vi.fn()
vi.mock('@/services/scoutClient', () => ({ useScoutClient: () => ({ getUsageHistory, listResources }) }))

function answer(overrides: Partial<UsageHistoryResponse> = {}): UsageHistoryResponse {
  return {
    source: 'store', reason: '', startMs: Date.now() - 30_000, stepSeconds: 15, points: 3,
    series: [{ metric: 'cpu', values: [0.1, 0.2, 0.3] }, { metric: 'memory', values: [1e6, 2e6, 3e6] }],
    restartsAvailable: false, restarts: [], requestsSource: 'current',
    current: { pods: 1, cpuRequests: 0.25, memoryRequests: 0 }, partial: false, tooLarge: false, podsUnknown: false,
    ...overrides,
  }
}

const API_VERSIONS: Record<string, string> = { Deployment: 'apps/v1', CronJob: 'batch/v1', Job: 'batch/v1' }

function resource(kind: string, name: string, namespace?: string, creationTimestamp = '2020-01-01T00:00:00Z'): ParsedResource {
  return { apiVersion: API_VERSIONS[kind] ?? 'v1', kind, metadata: { name, namespace, creationTimestamp } } as ParsedResource
}

beforeEach(() => {
  getUsageHistory.mockReset()
  listResources.mockReset()
  listResources.mockResolvedValue({ items: [] })
})

describe('UsageHistorySection', () => {
  test('absent when the cluster has no metrics store', async () => {
    getUsageHistory.mockResolvedValue(answer({ source: 'none', reason: 'not_found' }))
    const wrapper = mount(UsageHistorySection, { props: { resource: resource('Pod', 'web-0', 'prod'), clusterId: 'c1' } })
    await flushPromises()
    expect(wrapper.find('[data-testid="usage-history"]').exists()).toBe(false)
    wrapper.unmount()
  })

  test('charts, summary and the kube-state-metrics notes', async () => {
    getUsageHistory.mockResolvedValue(answer())
    const wrapper = mount(UsageHistorySection, { props: { resource: resource('Deployment', 'web', 'prod'), clusterId: 'c1' } })
    await flushPromises()
    expect(getUsageHistory).toHaveBeenCalledWith(
      { clusterId: 'c1', kind: 'Deployment', namespace: 'prod', name: 'web', window: '1h' }, expect.any(AbortSignal))
    expect(wrapper.find('[data-testid="usage-chart-cpu"]').text()).toContain('now 300m · peak 300m')
    expect(wrapper.find('[data-testid="usage-chart-memory"]').exists()).toBe(true)
    expect(wrapper.text()).toContain('Restart marks need kube-state-metrics')
    expect(wrapper.text()).toContain("Requests and limits are the current pods'")
    wrapper.unmount()
  })

  test('a window the store refused', async () => {
    getUsageHistory.mockResolvedValue(answer({ tooLarge: true, series: [] }))
    const wrapper = mount(UsageHistorySection, { props: { resource: resource('Pod', 'web-0', 'prod'), clusterId: 'c1' } })
    await flushPromises()
    expect(wrapper.find('[data-testid="usage-history-too-large"]').exists()).toBe(true)
    expect(wrapper.text()).not.toContain('Restart marks')
    wrapper.unmount()
  })

  test('"no data before" is said only when the object is older than its data', async () => {
    const late = answer({ points: 100, series: [{ metric: 'cpu', values: [...Array(50).fill(null), ...Array(50).fill(1)] }] })
    const firstMs = late.startMs + 50 * 15_000
    getUsageHistory.mockResolvedValue(late)
    const old = mount(UsageHistorySection, { props: { resource: resource('Pod', 'web-0', 'prod'), clusterId: 'c1' } })
    await flushPromises()
    expect(old.text()).toContain('No data before')
    expect(old.text()).not.toContain('keeps less')
    old.unmount()

    const young = mount(UsageHistorySection, {
      props: { resource: resource('Pod', 'web-1', 'prod', new Date(firstMs - 5_000).toISOString()), clusterId: 'c1' },
    })
    await flushPromises()
    expect(young.text()).not.toContain('No data before')
    young.unmount()
  })

  test('pods that cannot be named, and a custom resource of a known Kind', async () => {
    getUsageHistory.mockResolvedValue(answer({ podsUnknown: true, series: [] }))
    const wrapper = mount(UsageHistorySection, { props: { resource: resource('Deployment', 'web', 'prod'), clusterId: 'c1' } })
    await flushPromises()
    expect(wrapper.find('[data-testid="usage-history-pods-unknown"]').exists()).toBe(true)
    wrapper.unmount()

    getUsageHistory.mockClear()
    const volcano = { apiVersion: 'batch.volcano.sh/v1alpha1', kind: 'Job', metadata: { name: 'j', namespace: 'prod' } } as ParsedResource
    const custom = mount(UsageHistorySection, { props: { resource: volcano, clusterId: 'c1' } })
    await flushPromises()
    expect(getUsageHistory).not.toHaveBeenCalled()
    custom.unmount()
  })

  test('a namespace: asked by name, its quota read, other kinds read no quota', async () => {
    getUsageHistory.mockResolvedValue(answer())
    listResources.mockResolvedValue({ items: [{ status: { hard: { 'requests.cpu': '1' } } }] })
    const wrapper = mount(UsageHistorySection, { props: { resource: resource('Namespace', 'team-a'), clusterId: 'c1' } })
    await flushPromises()
    expect(getUsageHistory.mock.calls[0][0]).toMatchObject({ kind: 'Namespace', namespace: '', name: 'team-a' })
    expect(listResources).toHaveBeenCalledWith(expect.objectContaining({ namespace: 'team-a', resourceType: 'resourcequotas' }))
    expect(wrapper.find('[data-testid="usage-chart-cpu"]').exists()).toBe(true)
    wrapper.unmount()

    listResources.mockClear()
    const pod = mount(UsageHistorySection, { props: { resource: resource('Pod', 'web-0', 'prod'), clusterId: 'c1' } })
    await flushPromises()
    expect(listResources).not.toHaveBeenCalled()
    pod.unmount()
  })

  test("moving to another namespace never draws the first one's quota", async () => {
    getUsageHistory.mockResolvedValue(answer())
    let resolveA!: (v: unknown) => void
    listResources.mockReturnValueOnce(new Promise(r => { resolveA = r }))
      .mockResolvedValueOnce({ items: [] })
    const wrapper = mount(UsageHistorySection, { props: { resource: resource('Namespace', 'team-a'), clusterId: 'c1' } })
    await wrapper.setProps({ resource: resource('Namespace', 'team-b') })
    await flushPromises()
    resolveA({ items: [{ status: { hard: { 'requests.cpu': '1' } } }] }) // team-a's answer arrives late
    await flushPromises()
    expect(listResources).toHaveBeenCalledTimes(2)
    const references = wrapper.findAllComponents(Sparkline).flatMap(s => s.props('references') as { tone: string }[])
    expect(references.some(r => r.tone === 'quota')).toBe(false)
    wrapper.unmount()
  })

  test("a namespace's own quota is drawn", async () => {
    getUsageHistory.mockResolvedValue(answer())
    listResources.mockResolvedValue({ items: [{ status: { hard: { 'requests.cpu': '1' } } }] })
    const wrapper = mount(UsageHistorySection, { props: { resource: resource('Namespace', 'team-a'), clusterId: 'c1' } })
    await flushPromises()
    const cpu = wrapper.findAllComponents(Sparkline)[0].props('references') as { label: string; value?: number }[]
    expect(cpu).toContainEqual({ label: 'Quota requests', tone: 'quota', value: 1 })
    wrapper.unmount()
  })

  test('a node has no namespace and a claim shows its forecast', async () => {
    getUsageHistory.mockResolvedValue(answer({
      series: [{ metric: 'pvc_used', values: [1, 2, 3] }, { metric: 'pvc_capacity', values: [10, 10, 10] }],
      fullInSeconds: 3 * 86400,
    }))
    const node = mount(UsageHistorySection, { props: { resource: resource('Node', 'n1', 'stray'), clusterId: 'c1' } })
    await flushPromises()
    expect(getUsageHistory.mock.calls[0][0]).toMatchObject({ kind: 'Node', namespace: '' })
    node.unmount()

    const claim = mount(UsageHistorySection, { props: { resource: resource('PersistentVolumeClaim', 'data', 'prod'), clusterId: 'c1' } })
    await flushPromises()
    expect(claim.find('[data-testid="usage-history-forecast"]').text()).toContain('about 3 days')
    claim.unmount()
  })
})
