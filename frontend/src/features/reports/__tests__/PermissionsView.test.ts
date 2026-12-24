/**
 * PermissionsView.test.ts — the Permissions page: the cluster-wide permissions
 * come first and open, the namespaces that have nothing more in one line that
 * opens, the others in groups; what was not checked and what is not known are
 * said, and a failure does not take the report away.
 */
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { reactive, ref, type Ref } from 'vue'
import PermissionsView from '../PermissionsView.vue'
import type { PermissionsReport, VerbSetGroup } from '../composables/usePermissions'

const route = reactive({ params: { cluster: 'prod' } })
vi.mock('vue-router', () => ({ useRoute: () => route }))

const state = {
  loading: ref(false),
  error: ref<string | null>(null),
  report: ref(null) as Ref<PermissionsReport | null>,
  refresh: vi.fn(),
  checkingRest: ref(false),
  restError: ref<string | null>(null),
  checkRest: vi.fn(),
}
vi.mock('../composables/usePermissions', () => ({ usePermissions: () => state }))

const verbSet = (label: string): VerbSetGroup =>
  ({ verbGroup: 'readOnly', label, verbs: ['get'], resources: [{ apiGroup: '', resource: 'pods', verbs: ['get'] }] })

function reportOf(overrides: Partial<PermissionsReport> = {}): PermissionsReport {
  return {
    clusterWide: [verbSet('cluster-wide set')], withoutOwn: [], groups: [], namespaceCount: 0,
    unchecked: [], incomplete: false, notices: [], ...overrides,
  }
}

function mountView() {
  return mount(PermissionsView, {
    global: {
      stubs: {
        ReportPageHeader: { template: '<header><slot name="actions" /></header>' },
        PermissionGroupCard: { template: '<article data-testid="card">{{ group.label }}</article>', props: ['group'] },
      },
    },
  })
}
const cards = (wrapper: ReturnType<typeof mountView>) => wrapper.findAll('[data-testid="card"]').map(card => card.text())

beforeEach(() => {
  route.params.cluster = 'prod'
  state.loading.value = false
  state.error.value = null
  state.report.value = null
  state.checkingRest.value = false
  state.restError.value = null
  state.checkRest.mockReset()
})

describe('PermissionsView', () => {
  it('cluster-wide first and open; the namespaces without more in one line that opens', async () => {
    state.report.value = reportOf({ withoutOwn: ['dev', 'prod'], namespaceCount: 2 })
    const wrapper = mountView()
    expect(cards(wrapper)).toEqual(['cluster-wide set'])
    const line = wrapper.get('[data-testid="permissions-without-own"]')
    expect(line.text()).toBe('and 2 namespaces with no permissions of their own')
    await line.get('button').trigger('click')
    expect(line.text()).toContain('dev')
    expect(wrapper.find('[data-testid="permissions-group"]').exists()).toBe(false)
  })

  it('a group of namespaces opens on its own, and closes with another cluster', async () => {
    const group = (fingerprint: string, namespaces: string[]) => ({ fingerprint, namespaces, verbSets: [verbSet(`set of ${fingerprint}`)] })
    state.report.value = reportOf({ groups: [group('one', ['team-a', 'team-b']), group('two', ['team-c'])] })
    const wrapper = mountView()
    await wrapper.findAll('[data-testid="permissions-group"] > button')[1].trigger('click')
    expect(cards(wrapper)).toEqual(['cluster-wide set', 'set of two'])
    route.params.cluster = 'other'
    await wrapper.vm.$nextTick()
    expect(cards(wrapper)).toEqual(['cluster-wide set'])
  })

  it('names what was not checked and offers to check it; its failure stays beside it', async () => {
    state.report.value = reportOf({ unchecked: ['slow'] })
    const wrapper = mountView()
    const rest = wrapper.get('[data-testid="permissions-unchecked"]')
    expect(rest.text()).toContain('1 namespace not checked')
    expect(rest.text()).not.toContain('slow')
    const [names, check] = rest.findAll('button')
    await names.trigger('click')
    expect(rest.text()).toContain('slow')
    await check.trigger('click')
    expect(state.checkRest).toHaveBeenCalledOnce()
    state.restError.value = 'no contact'
    await wrapper.vm.$nextTick()
    expect(wrapper.get('[data-testid="permissions-rest-error"]').text()).toBe('no contact')
    expect(cards(wrapper)).toEqual(['cluster-wide set'])
  })

  it('says what is not known, and that no permissions cluster-wide are none', () => {
    state.report.value = reportOf({ clusterWide: [], incomplete: true, notices: ['Refresh in a moment.'] })
    const wrapper = mountView()
    expect(wrapper.get('[data-testid="permissions-notice"]').text()).toBe('Refresh in a moment.')
    expect(wrapper.find('[data-testid="permissions-incomplete"]').exists()).toBe(true)
    expect(wrapper.text()).toContain('No cluster-wide permissions')
  })

  it('an error without a report, and beside the one already read', async () => {
    state.error.value = 'no contact'
    const wrapper = mountView()
    expect(wrapper.get('[data-testid="permissions-error"]').text()).toBe('no contact')
    state.report.value = reportOf()
    await wrapper.vm.$nextTick()
    expect(wrapper.find('[data-testid="permissions-error"]').exists()).toBe(true)
    expect(cards(wrapper)).toEqual(['cluster-wide set'])
  })
})
