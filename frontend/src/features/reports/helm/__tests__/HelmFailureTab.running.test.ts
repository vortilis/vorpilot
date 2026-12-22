/**
 * HelmFailureTab.running.test.ts — how long a pending revision has waited:
 * progress while Scout says its operation runs, a possible interruption when
 * it does not.
 */
import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import type { HelmReleaseFailure } from '@/services/adapters/types-helm'

vi.mock('@/composables/useResourceNavigation', () => ({ useResourceNavigation: () => ({ navigateToByKindKey: vi.fn() }) }))

import HelmFailureTab from '../HelmFailureTab.vue'

const failure: HelmReleaseFailure = {
  summary: {
    name: 'web', namespace: 'apps', revision: 3, status: 'pending-upgrade', chart: 'web', chartVersion: '1.0.0',
    appVersion: '1', updated: '', description: 'Preparing upgrade',
  },
  pendingSeconds: 14, hooks: [], resources: [], resourcesChecked: 0, truncated: false,
}

const stubs = { HelmHookDiagnostics: true, HelmResourceLink: true }

describe('HelmFailureTab pending time', () => {
  it('reads as progress while the operation runs', () => {
    const wrapper = mount(HelmFailureTab, {
      props: { cluster: 'c1', failure, loading: false, error: null, running: true }, global: { stubs },
    })
    expect(wrapper.find('[data-testid="helm-running-for"]').text()).toBe('Running for 14s.')
    expect(wrapper.text()).not.toContain('interrupted')
  })

  it('warns of an interruption otherwise', () => {
    const wrapper = mount(HelmFailureTab, {
      props: { cluster: 'c1', failure, loading: false, error: null }, global: { stubs },
    })
    expect(wrapper.find('[data-testid="helm-running-for"]').exists()).toBe(false)
    expect(wrapper.text()).toContain('Waiting for 14s. If no Helm operation is running, it was interrupted.')
  })
})
