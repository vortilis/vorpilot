/**
 * ResourceKindRail.test.ts — Component smoke tests for the master pane.
 *
 * Contract:
 *  - groups Kinds by family in FAMILY_ORDER;
 *  - shows a red error dot for an errored Kind (re-homed from KindGroupBlock);
 *  - emits select(kindKey) on item click;
 *  - renders a count badge per Kind.
 */
import { describe, it, expect } from 'vitest'
import { mount } from '@vue/test-utils'
import ResourceKindRail from '../ResourceKindRail.vue'
import type { KindGroup } from '@/composables/useNamespaceAllResources'

function g(over: Partial<KindGroup> & Pick<KindGroup, 'kindKey' | 'kind'>): KindGroup {
  return { group: '', items: [], loading: false, error: null, ...over }
}

const groups: KindGroup[] = [
  g({ kindKey: 'services', kind: 'Service', items: [{ name: 'a', creationTimestamp: undefined }] }), // network
  g({ kindKey: 'configmaps', kind: 'ConfigMap', error: 'boom' }), // config, errored
]

describe('ResourceKindRail', () => {
  it('groups kinds by family in §4.4 family order', () => {
    const w = mount(ResourceKindRail, { props: { groups, selectedKey: null } })
    const labels = w.findAll('.rail-family-label').map(n => n.text())
    expect(labels).toEqual(['Network', 'Config']) // FAMILY_ORDER: network before config
  })

  it('shows red error dot for an errored kind', () => {
    const w = mount(ResourceKindRail, { props: { groups, selectedKey: null } })
    expect(w.find('.text-status-error[aria-label="error"]').exists()).toBe(true)
  })

  it('emits select(kindKey) on rail item click', async () => {
    const w = mount(ResourceKindRail, { props: { groups, selectedKey: null } })
    await w.findAll('.rail-item')[0].trigger('click')
    expect(w.emitted('select')?.[0]).toEqual(['services'])
  })

  it('renders count badge per kind', () => {
    const w = mount(ResourceKindRail, { props: { groups, selectedKey: null } })
    expect(w.find('.rail-item-count').text()).toBe('1')
  })
})
