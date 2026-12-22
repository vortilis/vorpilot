/**
 * HelmOverviewTab.status.test.ts — the block at the top of Overview for a
 * revision that is not settled: progress while its operation runs (no word of
 * failure), "has not finished" for a stuck pending one, "failed" for a failed
 * one; each links to the same tab.
 */
import { describe, expect, it } from 'vitest'
import { mount } from '@vue/test-utils'
import type { HelmReleaseDetail } from '@/services/adapters/types-helm'
import HelmOverviewTab from '../HelmOverviewTab.vue'

function detail(status: string): HelmReleaseDetail {
  return {
    summary: {
      name: 'web', namespace: 'apps', revision: 3, status, chart: 'web', chartVersion: '1.0.0',
      appVersion: '1', updated: '', description: 'Preparing upgrade',
    },
    notes: '', firstDeployed: '', chartDescription: '', kubeVersion: '',
    userValuesYaml: '', defaultValuesYaml: '', computedValuesYaml: '', manifest: '',
    subcharts: [], hooks: [], resources: [], readme: '', unservedApis: [], operationRunning: false,
  }
}

const stubs = { HelmChartVersions: true, HelmStatusBadge: true }

describe('HelmOverviewTab status block', () => {
  it('speaks of progress while the operation runs', async () => {
    const wrapper = mount(HelmOverviewTab, { props: { detail: detail('pending-upgrade'), running: true }, global: { stubs } })
    const block = wrapper.find('[data-testid="helm-in-progress"]')
    expect(block.text()).toContain('The operation is still running')
    expect(block.text()).toContain('Preparing upgrade')
    expect(wrapper.find('[data-testid="helm-why-failed"]').exists()).toBe(false)
    expect(wrapper.text()).not.toMatch(/fail/i)
    await block.find('button').trigger('click')
    expect(wrapper.emitted('show-failure')).toHaveLength(1)
  })

  it('calls a stuck pending revision unfinished, not failed', () => {
    const wrapper = mount(HelmOverviewTab, { props: { detail: detail('pending-rollback') }, global: { stubs } })
    const block = wrapper.find('[data-testid="helm-why-failed"]')
    expect(block.text()).toContain('This revision has not finished')
    expect(block.find('button').text()).toBe('Why it has not finished')
    expect(wrapper.find('[data-testid="helm-in-progress"]').exists()).toBe(false)
  })

  it('calls a failed revision failed, whatever the flag', () => {
    const wrapper = mount(HelmOverviewTab, { props: { detail: detail('failed'), running: true }, global: { stubs } })
    const block = wrapper.find('[data-testid="helm-why-failed"]')
    expect(block.text()).toContain('This revision failed')
    expect(block.find('button').text()).toBe('Why it failed')
  })

  it('shows nothing for a settled revision', () => {
    const wrapper = mount(HelmOverviewTab, { props: { detail: detail('deployed'), running: false }, global: { stubs } })
    expect(wrapper.find('[data-testid="helm-why-failed"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="helm-in-progress"]').exists()).toBe(false)
  })
})
