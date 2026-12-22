/**
 * HelmReleasePage.readme.test.ts — the README tab: offered only when the
 * shown revision's chart has a README, shows it as Markdown, and gives way to
 * Overview when another revision without one is shown.
 */
import { describe, expect, it, vi, beforeEach } from 'vitest'
import { ref, shallowRef } from 'vue'
import { flushPromises, mount } from '@vue/test-utils'
import type { HelmReleaseDetail } from '@/services/adapters/types-helm'

const detail = shallowRef<HelmReleaseDetail | null>(null)

vi.mock('vue-router', () => ({
  useRoute: () => ({ params: { cluster: 'c1', namespace: 'apps', release: 'web' } }),
}))
vi.mock('@/services/scoutClient', () => ({ useScoutClient: () => ({}) }))
vi.mock('@/lib/clusterDisplay', () => ({ useClusterDisplayName: () => (id: string) => id }))
vi.mock('../useHelmRelease', () => ({
  useHelmRelease: () => ({
    revision: ref(0), detail, history: ref(null), failure: ref(null),
    loading: ref(false), historyLoading: ref(false), failureLoading: ref(false),
    error: ref(null), historyError: ref(null), failureError: ref(null),
    loadHistory: vi.fn(), loadFailure: vi.fn(), refresh: vi.fn(),
  }),
}))

import HelmReleasePage from '../HelmReleasePage.vue'

function release(readme: string): HelmReleaseDetail {
  return {
    summary: {
      name: 'web', namespace: 'apps', revision: 1, status: 'deployed', chart: 'web', chartVersion: '1.0.0',
      appVersion: '1', updated: '', description: '',
    },
    notes: '', firstDeployed: '', chartDescription: '', kubeVersion: '',
    userValuesYaml: '', defaultValuesYaml: '', computedValuesYaml: '', manifest: '',
    subcharts: [], hooks: [], resources: [], readme, unservedApis: [], operationRunning: false,
  }
}

const stubs = {
  ReportPageHeader: { template: '<div><slot name="actions" /></div>' },
  HelmOverviewTab: { template: '<div data-testid="overview" />' },
  ReadOnlyCode: { props: ['text', 'language'], template: '<pre :data-language="language">{{ text }}</pre>' },
  HelmFailureTab: true, HelmHistoryTab: true, HelmValuesTab: true, HelmSubchartsTab: true, HelmResourcesTab: true,
  HelmRollbackDialog: true, HelmUninstallDialog: true, HelmValuesDialog: true, HelmChartUpgradeDialog: true,
}

describe('HelmReleasePage README tab', () => {
  beforeEach(() => { detail.value = null })

  it('is offered only with a README, and shows it as Markdown', async () => {
    detail.value = release('')
    const wrapper = mount(HelmReleasePage, { global: { stubs } })
    await flushPromises()
    expect(wrapper.find('[data-testid="helm-tab-readme"]').exists()).toBe(false)

    detail.value = release('# Web\nA chart.')
    await flushPromises()
    const trigger = wrapper.find('[data-testid="helm-tab-readme"]')
    expect(trigger.exists()).toBe(true)
    await trigger.trigger('mousedown', { button: 0 })
    await flushPromises()
    const shown = wrapper.find('[data-testid="helm-readme"] pre')
    expect(shown.text()).toContain('# Web')
    expect(shown.attributes('data-language')).toBe('markdown')
    wrapper.unmount()
  })

  it('gives way to Overview on a revision without one', async () => {
    detail.value = release('# Web')
    const wrapper = mount(HelmReleasePage, { global: { stubs } })
    await flushPromises()
    await wrapper.find('[data-testid="helm-tab-readme"]').trigger('mousedown', { button: 0 })
    await flushPromises()
    expect(wrapper.find('[data-testid="helm-readme"]').exists()).toBe(true)

    detail.value = release('')
    await flushPromises()
    expect(wrapper.find('[data-testid="helm-readme"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="overview"]').exists()).toBe(true)
    wrapper.unmount()
  })
})
