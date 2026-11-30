/**
 * HelmReleasesView.namespace.test.ts — the report's namespace is the app's
 * ?ns=: it is listed by Scout, the picker writes it, and a namespace the user
 * may not read is no dead end (the picker stays, the refusal names the
 * namespace and offers every namespace).
 */
import { describe, expect, it, vi, beforeEach } from 'vitest'
import { reactive } from 'vue'
import { flushPromises, mount } from '@vue/test-utils'

const route = reactive({ params: { cluster: 'c1' } as Record<string, string>, query: {} as Record<string, string> })
const replace = vi.fn()
const listHelmReleases = vi.fn()

vi.mock('vue-router', () => ({ useRoute: () => route, useRouter: () => ({ replace, push: vi.fn() }) }))
vi.mock('@/services/scoutClient', () => ({ useScoutClient: () => ({ listHelmReleases }) }))
vi.mock('@/lib/clusterDisplay', () => ({ useClusterDisplayName: () => (id: string) => id }))

import HelmReleasesView from '../HelmReleasesView.vue'

const stubs = {
  ReportPageHeader: { template: '<div><slot name="actions" /></div>' },
  HelmUninstallDialog: true, HelmInstallDialog: true,
  HelmPicker: {
    props: ['modelValue', 'options', 'label'],
    emits: ['update:modelValue'],
    template: '<button :data-testid="`picker-${label}`" :data-value="modelValue" @click="$emit(\'update:modelValue\', \'data\')">{{ label }}</button>',
  },
}

describe('HelmReleasesView namespace', () => {
  beforeEach(() => {
    replace.mockReset()
    listHelmReleases.mockReset()
    route.query = {}
  })

  it('lists the ?ns= namespace and writes the picker\'s choice there', async () => {
    route.query = { ns: 'apps', filter: 'x' }
    listHelmReleases.mockResolvedValue({ releases: [], partial: false, unreadable: 0 })
    const wrapper = mount(HelmReleasesView, { global: { stubs } })
    await flushPromises()
    expect(listHelmReleases).toHaveBeenCalledWith('c1', 'apps', false)
    const picker = wrapper.get('[data-testid="picker-Namespace"]')
    expect(picker.attributes('data-value')).toBe('apps')
    await picker.trigger('click')
    expect(replace).toHaveBeenCalledWith({ query: { ns: 'data', filter: 'x' } })
    wrapper.unmount()
  })

  it('keeps the picker on a refused namespace, names it and offers every namespace', async () => {
    route.query = { ns: 'secret-team' }
    listHelmReleases.mockRejectedValue(new Error('rpc error: code = PermissionDenied desc = forbidden'))
    const wrapper = mount(HelmReleasesView, { global: { stubs } })
    await flushPromises()
    expect(wrapper.find('[data-testid="helm-denied"]').text()).toContain('in secret-team')
    expect(wrapper.find('[data-testid="picker-Namespace"]').exists()).toBe(true)
    await wrapper.get('[data-testid="helm-all-namespaces"]').trigger('click')
    expect(replace).toHaveBeenCalledWith({ query: { ns: undefined } })
    wrapper.unmount()
  })
})
