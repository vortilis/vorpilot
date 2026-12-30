/**
 * ClusterDashboardView.tabs.test.ts — Cluster Dashboard's tab bar follows the route
 * (each tab is a child route), and picking a tab replaces the history entry
 * with that tab's route, leaving the other tab's query behind. The header names
 * the cluster, and the routes keep its key.
 */
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { reactive } from 'vue'
import { mount } from '@vue/test-utils'

const route = reactive({ name: 'cluster-dashboard-upgrade', params: { cluster: 'prod' }, query: { target: '1.33' } })
const replace = vi.fn(async () => {})
vi.mock('vue-router', () => ({ useRoute: () => route, useRouter: () => ({ replace }) }))
vi.mock('@/stores/clustersStore', () => ({
  useClustersStore: () => ({ clusters: [{ context: 'prod', name: 'Payments', provider: 'CLUSTER_PROVIDER_REMOTE' }] }),
}))

import ClusterDashboardView from '../ClusterDashboardView.vue'

const stubs = {
  ReportPageHeader: { props: ['subtitle'], template: '<div><slot name="icon" /><span data-testid="subtitle">{{ subtitle }}</span></div>' },
  RouterView: { template: '<div data-testid="tab-body" />' },
}

describe('ClusterDashboardView tabs', () => {
  beforeEach(() => {
    replace.mockClear()
    route.name = 'cluster-dashboard-upgrade'
  })

  it('shows the route\'s tab as active and its body', () => {
    const wrapper = mount(ClusterDashboardView, { global: { stubs } })
    expect(wrapper.find('[data-testid="cluster-dashboard-tab-upgrade"]').attributes('data-state')).toBe('active')
    expect(wrapper.find('[data-testid="cluster-dashboard-tab-overview"]').attributes('data-state')).toBe('inactive')
    expect(wrapper.find('[data-testid="tab-body"]').exists()).toBe(true)
  })

  it('names the cluster in the header, not its key', () => {
    const wrapper = mount(ClusterDashboardView, { global: { stubs } })
    expect(wrapper.find('[data-testid="subtitle"]').text()).toBe('Payments')
  })

  it('switches tabs by replacing the route, without the other tab\'s query', async () => {
    const wrapper = mount(ClusterDashboardView, { global: { stubs } })
    await wrapper.find('[data-testid="cluster-dashboard-tab-overview"]').trigger('mousedown', { button: 0 })
    expect(replace).toHaveBeenCalledWith({ name: 'cluster-dashboard', params: { cluster: 'prod' } })
  })
})
