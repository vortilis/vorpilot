/**
 * HelmReleasePage.running.test.ts — a release whose operation may still be
 * running (Scout's operationRunning): the running banner instead of the stuck
 * one, no operation offered over it — on an older revision shown too — and
 * the latest revision's detail alone read every few seconds until the
 * operation ends, then one full refresh. A pending release without the flag is
 * stuck and offers the rollback, as before.
 */
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { ref, shallowRef } from 'vue'
import { flushPromises, mount } from '@vue/test-utils'
import type { HelmReleaseDetail, HelmReleaseHistory } from '@/services/adapters/types-helm'

const detail = shallowRef<HelmReleaseDetail | null>(null)
const revision = ref(0)
const history = shallowRef<HelmReleaseHistory | null>(null)
const refresh = vi.fn(async () => {})
const loadHistory = vi.fn(async () => {})
const getHelmRelease = vi.fn<(...args: unknown[]) => Promise<HelmReleaseDetail>>()

vi.mock('vue-router', () => ({
  useRoute: () => ({ params: { cluster: 'c1', namespace: 'apps', release: 'web' } }),
}))
vi.mock('@/services/scoutClient', () => ({
  useScoutClient: () => ({ planHelmOperation: vi.fn(), runHelmOperation: vi.fn(), previewHelmValues: vi.fn(), getHelmRelease }),
}))
vi.mock('@/lib/clusterDisplay', () => ({ useClusterDisplayName: () => (id: string) => id }))
vi.mock('../useHelmRelease', () => ({
  useHelmRelease: () => ({
    revision, detail, history, failure: ref(null),
    loading: ref(false), historyLoading: ref(false), failureLoading: ref(false),
    error: ref(null), historyError: ref(null), failureError: ref(null),
    loadHistory, loadFailure: vi.fn(), refresh,
  }),
}))

import HelmReleasePage from '../HelmReleasePage.vue'

function release(status: string, operationRunning: boolean, unservedApis: string[] = []): HelmReleaseDetail {
  return {
    summary: {
      name: 'web', namespace: 'apps', revision: 3, status, chart: 'web', chartVersion: '1.0.0',
      appVersion: '1', updated: '', description: '',
    },
    notes: '', firstDeployed: '', chartDescription: '', kubeVersion: '',
    userValuesYaml: '', defaultValuesYaml: '', computedValuesYaml: '', manifest: '',
    subcharts: [], hooks: [], resources: [], readme: '', unservedApis, operationRunning,
  }
}

const stubs = {
  ReportPageHeader: { template: '<div><slot name="actions" /></div>' },
  HelmOverviewTab: true, HelmFailureTab: true, HelmValuesTab: true, HelmSubchartsTab: true,
  HelmResourcesTab: true, HelmRollbackDialog: true, HelmUninstallDialog: true, HelmValuesDialog: true,
  HelmChartUpgradeDialog: true, ReadOnlyCode: true, HelmMapAPIsDialog: true,
  HelmHistoryTab: { props: ['canRollBack'], template: '<div data-testid="history" :data-can-roll-back="String(canRollBack)" />' },
}

async function openHistory(wrapper: ReturnType<typeof mount>) {
  // reka-ui tabs switch on a primary-button mousedown.
  const tab = wrapper.findAll('[role="tab"]').find(t => t.text() === 'History')
  await tab!.trigger('mousedown', { button: 0 })
  await flushPromises()
}

describe('HelmReleasePage while an operation runs', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    detail.value = null
    revision.value = 0
    history.value = {
      revisions: [
        { ...release('pending-upgrade', false).summary, revision: 3 },
        { ...release('deployed', false).summary, revision: 2 },
      ],
      labelsOnly: 0,
    }
    refresh.mockClear()
    loadHistory.mockClear()
    getHelmRelease.mockReset()
    getHelmRelease.mockResolvedValue(release('pending-upgrade', true))
  })
  afterEach(() => {
    vi.useRealTimers()
  })

  it('says so, offers nothing over it and does not call it stuck', async () => {
    detail.value = release('pending-upgrade', true, ['policy/v1beta1 PodDisruptionBudget'])
    const wrapper = mount(HelmReleasePage, { global: { stubs } })
    await flushPromises()
    expect(wrapper.find('[data-testid="helm-running-banner"]').text()).toContain('running (pending-upgrade)')
    expect(wrapper.find('[data-testid="helm-pending-banner"]').exists()).toBe(false)
    expect(wrapper.text()).not.toContain('Roll back to revision')
    // Uninstall and the mapping are the operations a pending record would otherwise offer.
    expect(wrapper.find('[data-testid="helm-uninstall"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="helm-map-apis"]').exists()).toBe(false)
    // The tab explains progress, not a failure.
    const tab = wrapper.find('[data-testid="helm-tab-failure"]')
    expect(tab.text()).toBe('Progress')
    expect(tab.classes()).not.toContain('text-status-error')
    await openHistory(wrapper)
    expect(wrapper.find('[data-testid="history"]').attributes('data-can-roll-back')).toBe('false')
    wrapper.unmount()
  })

  it('keeps offering nothing while an older revision is shown', async () => {
    detail.value = release('uninstalling', true)
    const wrapper = mount(HelmReleasePage, { global: { stubs } })
    await flushPromises()
    revision.value = 2
    detail.value = release('deployed', false)
    await flushPromises()
    await openHistory(wrapper)
    expect(wrapper.find('[data-testid="history"]').attributes('data-can-roll-back')).toBe('false')
    expect(wrapper.find('[data-testid="helm-running-banner"]').text()).toContain('running (uninstalling)')
    wrapper.unmount()
  })

  it('reads the latest detail every 5 s, then refreshes once when the operation ends', async () => {
    detail.value = release('pending-upgrade', true)
    const wrapper = mount(HelmReleasePage, { global: { stubs } })
    await flushPromises()
    expect(getHelmRelease).not.toHaveBeenCalled()

    await vi.advanceTimersByTimeAsync(5000)
    expect(getHelmRelease).toHaveBeenCalledTimes(1)
    expect(getHelmRelease).toHaveBeenLastCalledWith('c1', 'apps', 'web', 0)
    await vi.advanceTimersByTimeAsync(5000)
    expect(getHelmRelease).toHaveBeenCalledTimes(2)
    expect(refresh).not.toHaveBeenCalled()

    getHelmRelease.mockResolvedValue(release('deployed', false))
    await vi.advanceTimersByTimeAsync(5000)
    expect(getHelmRelease).toHaveBeenCalledTimes(3)
    expect(refresh).toHaveBeenCalledTimes(1)
    expect(wrapper.find('[data-testid="helm-running-banner"]').exists()).toBe(false)
    await vi.advanceTimersByTimeAsync(20000)
    expect(getHelmRelease).toHaveBeenCalledTimes(3)
    wrapper.unmount()
  })

  it('runs one chain when the chain restarts while a read is in flight', async () => {
    detail.value = release('pending-upgrade', true)
    const wrapper = mount(HelmReleasePage, { global: { stubs } })
    await flushPromises()
    let answer: (d: HelmReleaseDetail) => void = () => {}
    getHelmRelease.mockImplementationOnce(() => new Promise(resolve => { answer = resolve }))
    await vi.advanceTimersByTimeAsync(5000) // chain A's read is now in flight
    expect(getHelmRelease).toHaveBeenCalledTimes(1)

    // Meanwhile the page settles and runs again (a revision switch, a refresh): chain B.
    detail.value = release('pending-upgrade', false)
    await flushPromises()
    detail.value = release('pending-upgrade', true)
    await flushPromises()
    answer(release('pending-upgrade', true)) // chain A's late answer must not re-arm it
    await flushPromises()

    await vi.advanceTimersByTimeAsync(5000)
    expect(getHelmRelease).toHaveBeenCalledTimes(2) // chain B only
    await vi.advanceTimersByTimeAsync(5000)
    expect(getHelmRelease).toHaveBeenCalledTimes(3)
    wrapper.unmount()
  })

  it('stops reading when the page goes away', async () => {
    detail.value = release('pending-rollback', true)
    const wrapper = mount(HelmReleasePage, { global: { stubs } })
    await flushPromises()
    wrapper.unmount()
    await vi.advanceTimersByTimeAsync(20000)
    expect(getHelmRelease).not.toHaveBeenCalled()
  })

  it('calls a pending release without the flag stuck and offers the rollback', async () => {
    detail.value = release('pending-upgrade', false)
    const wrapper = mount(HelmReleasePage, { global: { stubs } })
    await flushPromises()
    expect(wrapper.find('[data-testid="helm-running-banner"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="helm-pending-banner"]').text()).toContain('Roll back to revision 2')
    expect(wrapper.find('[data-testid="helm-uninstall"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="helm-tab-failure"]').text()).toBe('Failure')
    await vi.advanceTimersByTimeAsync(20000)
    expect(getHelmRelease).not.toHaveBeenCalled()
    wrapper.unmount()
  })
})
