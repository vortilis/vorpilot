/**
 * ClusterHealthView.tabs.test.ts — Cluster Health's tab bar follows the route
 * (each tab is a child route), and picking a tab replaces the history entry
 * with that tab's route, leaving the other tab's query behind.
 */
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { reactive } from 'vue'
import { mount } from '@vue/test-utils'

const route = reactive({ name: 'cluster-health-upgrade', params: { cluster: 'prod' }, query: { target: '1.33' } })
const replace = vi.fn(async () => {})
vi.mock('vue-router', () => ({ useRoute: () => route, useRouter: () => ({ replace }) }))

import ClusterHealthView from '../ClusterHealthView.vue'

const stubs = {
  ReportPageHeader: { template: '<div><slot name="icon" /></div>' },
  RouterView: { template: '<div data-testid="tab-body" />' },
}

describe('ClusterHealthView tabs', () => {
  beforeEach(() => {
    replace.mockClear()
    route.name = 'cluster-health-upgrade'
  })

  it('shows the route\'s tab as active and its body', () => {
    const wrapper = mount(ClusterHealthView, { global: { stubs } })
    expect(wrapper.find('[data-testid="cluster-health-tab-upgrade"]').attributes('data-state')).toBe('active')
    expect(wrapper.find('[data-testid="cluster-health-tab-overview"]').attributes('data-state')).toBe('inactive')
    expect(wrapper.find('[data-testid="tab-body"]').exists()).toBe(true)
  })

  it('switches tabs by replacing the route, without the other tab\'s query', async () => {
    const wrapper = mount(ClusterHealthView, { global: { stubs } })
    await wrapper.find('[data-testid="cluster-health-tab-overview"]').trigger('mousedown', { button: 0 })
    expect(replace).toHaveBeenCalledWith({ name: 'cluster-health', params: { cluster: 'prod' } })
  })
})
