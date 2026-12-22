/**
 * HelmReleasePage.unserved.test.ts — the banner of APIs the cluster no longer
 * serves: shown with the latest revision only, its Map button opens the
 * mapping dialog — for a release stuck pending too, telling the dialog so.
 */
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { ref, shallowRef } from 'vue'
import { flushPromises, mount } from '@vue/test-utils'
import type { HelmReleaseDetail } from '@/services/adapters/types-helm'

const detail = shallowRef<HelmReleaseDetail | null>(null)
const revision = ref(0)

vi.mock('vue-router', () => ({
  useRoute: () => ({ params: { cluster: 'c1', namespace: 'apps', release: 'web' } }),
}))
vi.mock('@/services/scoutClient', () => ({ useScoutClient: () => ({ planHelmOperation: vi.fn(), runHelmOperation: vi.fn() }) }))
vi.mock('@/lib/clusterDisplay', () => ({ useClusterDisplayName: () => (id: string) => id }))
vi.mock('../useHelmRelease', () => ({
  useHelmRelease: () => ({
    revision, detail, history: ref(null), failure: ref(null),
    loading: ref(false), historyLoading: ref(false), failureLoading: ref(false),
    error: ref(null), historyError: ref(null), failureError: ref(null),
    loadHistory: vi.fn(), loadFailure: vi.fn(), refresh: vi.fn(),
  }),
}))

import HelmReleasePage from '../HelmReleasePage.vue'

function release(status: string, unservedApis: string[]): HelmReleaseDetail {
  return {
    summary: {
      name: 'web', namespace: 'apps', revision: 3, status, chart: 'web', chartVersion: '1.0.0',
      appVersion: '1', updated: '', description: '',
    },
    notes: '', firstDeployed: '', chartDescription: '', kubeVersion: '',
    userValuesYaml: '', defaultValuesYaml: '', computedValuesYaml: '', manifest: '',
    subcharts: [], hooks: [], resources: [], readme: '', unservedApis, operationRunning: false,
  }
}

const stubs = {
  ReportPageHeader: { template: '<div><slot name="actions" /></div>' },
  HelmOverviewTab: true, HelmFailureTab: true, HelmHistoryTab: true, HelmValuesTab: true, HelmSubchartsTab: true,
  HelmResourcesTab: true, HelmRollbackDialog: true, HelmUninstallDialog: true, HelmValuesDialog: true,
  HelmChartUpgradeDialog: true, ReadOnlyCode: true,
  HelmMapAPIsDialog: { props: ['open', 'latestStatus'], template: '<div data-testid="map-dialog" :data-status="latestStatus" />' },
}

describe('HelmReleasePage unserved APIs banner', () => {
  beforeEach(() => {
    detail.value = null
    revision.value = 0
  })

  it('names the APIs and opens the mapping', async () => {
    detail.value = release('deployed', ['policy/v1beta1 PodDisruptionBudget'])
    const wrapper = mount(HelmReleasePage, { global: { stubs } })
    await flushPromises()
    const banner = wrapper.find('[data-testid="helm-unserved-banner"]')
    expect(banner.text()).toContain('policy/v1beta1 PodDisruptionBudget')
    expect(wrapper.find('[data-testid="map-dialog"]').exists()).toBe(false)
    await wrapper.find('[data-testid="helm-map-apis"]').trigger('click')
    expect(wrapper.find('[data-testid="map-dialog"]').exists()).toBe(true)
    wrapper.unmount()
  })

  it('is absent without unserved APIs and on an older revision', async () => {
    detail.value = release('deployed', [])
    const wrapper = mount(HelmReleasePage, { global: { stubs } })
    await flushPromises()
    expect(wrapper.find('[data-testid="helm-unserved-banner"]').exists()).toBe(false)

    revision.value = 2
    detail.value = release('superseded', ['policy/v1beta1 PodDisruptionBudget'])
    await flushPromises()
    expect(wrapper.find('[data-testid="helm-unserved-banner"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('offers the mapping while the release is pending, telling the dialog so', async () => {
    detail.value = release('pending-upgrade', ['policy/v1beta1 PodDisruptionBudget'])
    const wrapper = mount(HelmReleasePage, { global: { stubs } })
    await flushPromises()
    await wrapper.find('[data-testid="helm-map-apis"]').trigger('click')
    expect(wrapper.find('[data-testid="map-dialog"]').attributes('data-status')).toBe('pending-upgrade')
    wrapper.unmount()
  })
})
