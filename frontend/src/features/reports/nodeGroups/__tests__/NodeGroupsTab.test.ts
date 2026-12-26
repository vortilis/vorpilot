/**
 * NodeGroupsTab.test.ts — the first choice of labels and how it is kept, the
 * link, the charts, and what is said when the store, kube-state-metrics or a
 * label is missing.
 */
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { reactive } from 'vue'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { Code, ConnectError } from '@connectrpc/connect'
import type { NodeGroupLabelsResponse, NodeGroupUsageRequest, NodeGroupUsageResponse } from '@/services/adapters/types-stats'

const ROUTE = 'cluster-dashboard-node-groups'
const POOL = 'cloud.google.com/gke-nodepool'

const route = reactive({ name: ROUTE, params: { cluster: 'prod' }, query: {} as Record<string, string | undefined> })
const replace = vi.fn(async (to: { query: Record<string, string | undefined> }) => { route.query = to.query })
vi.mock('vue-router', () => ({ useRoute: () => route, useRouter: () => ({ replace }) }))

const listNodeGroupLabels = vi.fn<(cluster: string) => Promise<NodeGroupLabelsResponse>>()
const getNodeGroupUsage = vi.fn<(req: NodeGroupUsageRequest) => Promise<NodeGroupUsageResponse>>()
vi.mock('@/services/scoutClient', () => ({ useScoutClient: () => ({ listNodeGroupLabels, getNodeGroupUsage }) }))

const storageKey = { value: 'vorp:node-groups' as string | null }
vi.mock('@/composables/useUserScopedKey', () => ({ useUserScopedKey: () => storageKey }))
vi.mock('@/composables/keyboard/useKeyboardManager', () => ({
  useKeyboardManager: () => ({ registerLayer: vi.fn(), unregisterLayer: vi.fn() }),
}))

import NodeGroupsTab from '../NodeGroupsTab.vue'

const labels = (overrides: Partial<NodeGroupLabelsResponse> = {}): NodeGroupLabelsResponse => ({
  source: 'store', reason: '', nodeStateMetrics: true,
  labels: [{ key: 'zone', groups: 2, inMetrics: false }, { key: POOL, groups: 3, inMetrics: true }],
  tooLarge: false, ...overrides,
})

/** No cost: as off a cloud, or from an older Scout. */
const noCost = { costIncompletePoints: [], costGuessed: false, pastNodesWithoutPrice: 0 }

const usage = (overrides: Partial<NodeGroupUsageResponse> = {}): NodeGroupUsageResponse => ({
  source: 'store', reason: '', missingLabels: [], nodeStateMetrics: true, startMs: 0, stepSeconds: 60, points: 2,
  groups: [
    {
      values: ['blue'], nodes: 3, nodesWithoutUsage: 0, ...noCost,
      series: [{ metric: 'cpu', values: [1, 2] }, { metric: 'cpu_allocatable', values: [4, 4] }],
    },
    { values: [''], nodes: 1, nodesWithoutUsage: 0, ...noCost, series: [{ metric: 'cpu', values: [1, 1] }] },
  ],
  groupsTotal: 2, labelsPending: false, requestsSource: 'history', partial: false, tooLarge: false, pricesAsOf: '', ...overrides,
})

let wrapper: VueWrapper
async function open() {
  wrapper = mount(NodeGroupsTab, { attachTo: document.body })
  await flushPromises()
  return wrapper
}
const find = (id: string) => wrapper.find(`[data-testid="${id}"]`)
const tick = (key: string) => find(`node-label-${key}`).find('[role="checkbox"]').trigger('click')

beforeEach(() => {
  localStorage.clear()
  storageKey.value = 'vorp:node-groups'
  route.query = {}
  replace.mockClear()
  listNodeGroupLabels.mockReset().mockResolvedValue(labels())
  getNodeGroupUsage.mockReset().mockResolvedValue(usage())
})
afterEach(() => wrapper.unmount())

describe('NodeGroupsTab', () => {
  it('first asks for the labels: none is ticked, the ones not in the metrics are dimmed', async () => {
    await open()
    expect(find('node-groups-first').exists()).toBe(true)
    const rows = wrapper.findAll('li label')
    expect(rows.map(row => row.find('[role="checkbox"]').attributes('data-state'))).toEqual(['unchecked', 'unchecked'])
    expect(rows[0].text()).toContain(POOL)
    expect(rows[0].find('.opacity-50').exists()).toBe(false)
    expect(rows[1].text()).toContain('not in metrics')
    expect(rows[1].find('.opacity-50').text()).toBe('zone')
    expect(find('node-label-apply').attributes('disabled')).toBeDefined()
    expect(getNodeGroupUsage).not.toHaveBeenCalled()
  })

  it('shows the groups of the choice, keeps it in the link and for the next visit', async () => {
    await open()
    await tick(POOL)
    await find('node-label-apply').trigger('click')
    await flushPromises()
    expect(getNodeGroupUsage.mock.calls[0][0]).toEqual({ clusterId: 'prod', labelKeys: [POOL], window: '24h' })
    expect(route.query.by).toBe(POOL)
    const cards = wrapper.findAll('[data-testid="node-group"]')
    expect(cards.map(c => c.find('h3').text())).toEqual(['blue', 'not set'])
    expect(cards[0].text()).toContain('3 nodes')
    expect(cards[0].text()).toContain('50% used')
    wrapper.unmount()

    route.query = {}
    await open()
    expect(find('node-groups-first').exists()).toBe(false)
    expect(route.query.by).toBe(POOL)
  })

  it('several labels make one request, in the order they were ticked', async () => {
    await open()
    await tick(POOL)
    await tick('zone')
    await find('node-label-apply').trigger('click')
    await flushPromises()
    expect(getNodeGroupUsage.mock.calls[0][0].labelKeys).toEqual([POOL, 'zone'])
  })

  it('a chart is shown large with its group; the arrows go on to the next group', async () => {
    route.query = { by: POOL }
    await open()
    await wrapper.find('[data-testid="usage-chart-enlarge"]').trigger('click')
    await flushPromises()
    const title = () => document.querySelector('[data-testid="usage-chart-dialog"] h2')?.textContent
    expect(title()).toBe('CPU · blue')
    document.querySelector<HTMLElement>('[data-testid="usage-chart-next"]')?.click()
    await flushPromises()
    expect(title()).toBe('CPU · not set')

    // Other labels, other charts.
    route.query = { by: 'zone' }
    await flushPromises()
    expect(title()).toBeUndefined()
  })

  it('the last group is gone in another window: the arrow goes to the one before', async () => {
    route.query = { by: POOL }
    await open()
    const title = () => document.querySelector('[data-testid="usage-chart-dialog"] h2')?.textContent
    await wrapper.findAll('[data-testid="usage-chart-enlarge"]').at(-1)!.trigger('click')
    await flushPromises()
    expect(title()).toBe('CPU · not set')
    getNodeGroupUsage.mockResolvedValue(usage({ groups: [], groupsTotal: 0 }))
    route.query = { by: POOL, window: '7d' }
    await flushPromises()
    const said = () => document.querySelector('[data-testid="usage-chart-dialog-message"]')?.textContent
    expect(said()).toContain('no data for these nodes in this window')

    getNodeGroupUsage.mockResolvedValue(usage({
      groups: [{ values: ['a'], nodes: 1, nodesWithoutUsage: 0, ...noCost, series: [{ metric: 'cpu', values: [1, 1] }] }], groupsTotal: 1,
    }))
    route.query = { by: POOL, window: '6h' }
    await flushPromises()
    expect(said()).toContain('This chart has no data in this window.')
    document.querySelector<HTMLElement>('[data-testid="usage-chart-previous"]')?.click()
    await flushPromises()
    expect(title()).toBe('CPU · a')
  })

  it('without the labels the dialog closes with the page\'s charts', async () => {
    route.query = { by: POOL }
    await open()
    await wrapper.find('[data-testid="usage-chart-enlarge"]').trigger('click')
    await flushPromises()
    listNodeGroupLabels.mockRejectedValue(new ConnectError('no', Code.PermissionDenied))
    globalThis.dispatchEvent(new CustomEvent('vorp:connection-recover', { detail: { reason: 'wake' } }))
    await flushPromises()
    expect(find('node-groups-unavailable').exists()).toBe(true)
    expect(document.querySelector('[data-testid="usage-chart-dialog"]')).toBeNull()
  })

  it('a link is shown as it is and does not change the user\'s own choice', async () => {
    localStorage.setItem('vorp:node-groups', JSON.stringify({ prod: ['zone'] }))
    route.query = { by: POOL, window: '7d' }
    await open()
    expect(getNodeGroupUsage.mock.calls[0][0]).toMatchObject({ labelKeys: [POOL], window: '7d' })
    expect(JSON.parse(localStorage.getItem('vorp:node-groups')!)).toEqual({ prod: ['zone'] })
  })

  it('another window stays in the link', async () => {
    route.query = { by: POOL }
    await open()
    await find('usage-window-7d').trigger('mousedown', { button: 0 })
    await flushPromises()
    expect(route.query).toMatchObject({ by: POOL, window: '7d' })
    expect(getNodeGroupUsage.mock.lastCall![0].window).toBe('7d')
  })

  it('a label missing from the metrics: no charts, the settings to add', async () => {
    route.query = { by: 'zone,old-label' }
    getNodeGroupUsage.mockResolvedValue(usage({ missingLabels: ['zone', 'old-label'], groups: [], groupsTotal: 0 }))
    await open()
    const hint = find('node-labels-hint')
    expect(hint.text()).toContain('--metric-labels-allowlist=nodes=[zone]')
    expect(hint.text()).toContain('kube_node_labels')
    expect(find('node-label-gone').text()).toContain('old-label')
    expect(find('node-labels-no-ksm').exists()).toBe(false)
    expect(find('node-group').exists()).toBe(false)
  })

  it('says so when kube-state-metrics itself is missing', async () => {
    route.query = { by: 'zone' }
    getNodeGroupUsage.mockResolvedValue(usage({ missingLabels: ['zone'], groups: [], nodeStateMetrics: false }))
    await open()
    expect(find('node-labels-no-ksm').exists()).toBe(true)
  })

  it('without a store says which are needed', async () => {
    route.query = { by: POOL }
    const none = { source: 'none', reason: 'not_found' } as const
    listNodeGroupLabels.mockResolvedValue(labels({ ...none, labels: [] }))
    getNodeGroupUsage.mockResolvedValue(usage({ ...none, groups: [] }))
    await open()
    expect(find('node-groups-unavailable').text()).toContain('Prometheus or VictoriaMetrics')
  })

  it('a user who may not list nodes is told so', async () => {
    listNodeGroupLabels.mockRejectedValue(new ConnectError('no', Code.PermissionDenied))
    await open()
    expect(find('node-groups-unavailable').text()).toContain('permission to list the nodes')
  })

  it('says that it keeps trying instead of an endless wait', async () => {
    listNodeGroupLabels.mockRejectedValue(new ConnectError('later', Code.Unavailable))
    await open()
    expect(find('node-groups-loading').text()).toContain('keeps trying')
  })

  it('a chosen label no node has any more does not stick: another choice replaces it', async () => {
    route.query = { by: 'old-label' }
    getNodeGroupUsage.mockResolvedValue(usage({ missingLabels: ['old-label'], groups: [] }))
    await open()
    await find('node-groups-by').trigger('click')
    await flushPromises()
    const picker = document.body.querySelector('[data-testid="node-label-picker"]')!
    picker.querySelector<HTMLElement>('[data-testid="node-label-zone"] [role="checkbox"]')!.click()
    await flushPromises()
    picker.querySelector<HTMLElement>('[data-testid="node-label-apply"]')!.click()
    await flushPromises()
    expect(route.query.by).toBe('zone')
    expect(localStorage.getItem('vorp:node-groups')).not.toContain('old-label')
  })

  it('labels that have just reached the metrics: when the first point comes', async () => {
    route.query = { by: POOL }
    getNodeGroupUsage.mockResolvedValue(usage({ labelsPending: true, groups: [], groupsTotal: 0 }))
    await open()
    expect(find('node-groups-pending').text()).toContain('just reached the metrics')
    expect(find('node-groups-empty').exists()).toBe(false)
  })

  it('more node labels than can be read: which setting to change', async () => {
    listNodeGroupLabels.mockResolvedValue(labels({ labels: [], tooLarge: true }))
    await open()
    expect(find('node-groups-labels-too-large').text()).toContain('--metric-labels-allowlist')
  })

  it('on a cloud: the cluster\'s cost, and a chart of each group\'s', async () => {
    route.query = { by: POOL }
    const [blue, bare] = usage().groups
    getNodeGroupUsage.mockResolvedValue(usage({
      groups: [
        { ...blue, series: [...blue.series, { metric: 'cost', values: [1, 2] }], cost: { perHour: 2, spotNodes: 1, unpriced: [] }, pastNodesWithoutPrice: 2 },
        { ...bare, cost: { spotNodes: 0, unpriced: [{ reason: 'billed_by_pod', nodes: 1 }] } },
        { ...bare, values: ['quiet'], series: [{ metric: 'cost', values: [1, 1] }], cost: { perHour: 1, spotNodes: 0, unpriced: [] } },
      ],
      clusterCost: { perHour: 2, spotNodes: 1, unpriced: [{ reason: 'billed_by_pod', nodes: 1 }] }, pricesAsOf: '2026-12-17',
    }))
    await open()
    const said = find('node-groups-cost').text()
    expect(said).toContain('Cluster: at least $48/day now')
    expect(said).toContain('1 node has no known price: billed by pod')
    expect(said).toContain('Estimate: public prices')
    const cards = wrapper.findAll('[data-testid="node-group"]')
    expect(cards.map(c => c.find('[data-testid="usage-chart-cost"]').exists())).toEqual([true, false, true])
    // A cost is no usage: that there is none is still said.
    expect(cards.map(c => c.find('[data-testid="node-group-no-usage"]').exists())).toEqual([false, false, true])
    expect(cards[0].find('[data-testid="node-group-cost-notes"]').text()).toContain('2 nodes that are gone')
    expect(cards[1].find('[data-testid="node-group-cost-notes"]').text()).toContain('billed by pod')
  })

  it('off a cloud, or with an older Scout, nothing is said of the cost', async () => {
    route.query = { by: POOL }
    await open()
    expect(find('node-groups-cost').exists()).toBe(false)
    expect(find('usage-chart-cost').exists()).toBe(false)
    expect(find('node-group-cost-notes').exists()).toBe(false)
  })

  it('notes what the charts leave out', async () => {
    route.query = { by: POOL }
    getNodeGroupUsage.mockResolvedValue(usage({ groupsTotal: 70, points: 120, labelsSinceMs: 3_600_000, requestsSource: '' }))
    await open()
    const notes = find('node-groups-notes').text()
    expect(notes).toContain('Showing 2 of 70 groups')
    expect(notes).toContain('No data before')
    expect(notes).toContain('Requests need')
  })
})
