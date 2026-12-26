/**
 * Tests for TopologyOptionsPanel: each option asks for its change alone, and a
 * check that could not be made never looks like "nothing limits it".
 */
import { beforeEach, describe, expect, test } from 'vitest'
import { mount } from '@vue/test-utils'
import { nextTick } from 'vue'
import type { TopologyPolicyCheck } from '@/services/adapters/types'
import { DEFAULT_TOPOLOGY_OPTIONS } from '../../composables/useTopology'
import TopologyOptionsPanel from '../TopologyOptionsPanel.vue'

const show = (props: { policyCheck?: TopologyPolicyCheck; loading?: boolean; check?: boolean } = {}) => mount(TopologyOptionsPanel, {
  props: {
    options: { ...DEFAULT_TOPOLOGY_OPTIONS, checkNetworkPolicies: props.check ?? true },
    loading: props.loading ?? false, hasGraph: true, policyCheck: props.policyCheck,
  },
})

beforeEach(() => { localStorage.clear() })

describe('the options', () => {
  test('a change is of one option', async () => {
    const panel = show()
    await panel.get('[data-testid="topology-depth-4"]').trigger('click')
    await panel.get('[data-testid="topology-includePods"]').trigger('click')
    await panel.get('[data-testid="topology-includeStorage"]').trigger('click')
    await panel.get('[data-testid="topology-checkNetworkPolicies"]').trigger('click')
    expect(panel.emitted('change')).toEqual([
      [{ maxDepth: 4 }], [{ includePods: true }], [{ includeStorage: false }], [{ checkNetworkPolicies: false }],
    ])
    expect(panel.get('[data-testid="topology-depth-2"]').attributes('aria-pressed')).toBe('true')
  })

  test('folds into its header, and the next one is folded too', async () => {
    const panel = show()
    await panel.get('[data-testid="topology-options-toggle"]').trigger('click')
    expect(panel.find('[data-testid="topology-policies"]').exists()).toBe(false)
    await nextTick()
    expect(show().find('[data-testid="topology-policies"]').exists()).toBe(false)
    await panel.get('[data-testid="topology-options-toggle"]').trigger('click')
  })
})

describe('the network policies', () => {
  test('the legend of a full check', () => {
    const text = show({ policyCheck: { failures: [], ignored: [] } }).text()
    expect(text).toContain('No traffic allowed')
    expect(text).not.toContain('Not everything was checked')
    expect(text).not.toContain('Not taken into account')
    expect(text).not.toContain('were not checked')
  })

  test('what was not checked, and other kinds of policies', () => {
    const text = show({
      policyCheck: { failures: ['network policies of namespace a: no permission to read them'], ignored: ['CiliumNetworkPolicy'] },
    }).text()
    expect(text).toContain('Not everything was checked')
    expect(text).toContain('namespace a: no permission')
    expect(text).toContain('Not taken into account: CiliumNetworkPolicy')
  })

  test('a hub that does not answer the question; not while it is asked', () => {
    expect(show().text()).toContain('The network policies were not checked')
    expect(show({ loading: true }).text()).not.toContain('were not checked')
  })

  test('without the check there is no legend', () => {
    expect(show({ check: false }).text()).not.toContain('No traffic allowed')
  })
})
