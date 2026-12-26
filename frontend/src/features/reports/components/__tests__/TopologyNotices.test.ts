/**
 * Tests for TopologyNotices: what the graph lacks is said, in words.
 */
import { describe, expect, test } from 'vitest'
import { mount } from '@vue/test-utils'
import type { TopologyError } from '@/services/adapters/types'
import { isTopologyAvailable } from '../../utils/kindMapping'
import TopologyNotices from '../TopologyNotices.vue'

const show = (errors: TopologyError[] = [], truncated = false) => mount(TopologyNotices, {
  props: { errors, graph: { rootId: 'a', nodes: [], edges: [], truncated } },
})
const error = (resourceId: string, code: TopologyError['code']): TopologyError => ({ resourceId, code, message: 'raw words' })

describe('TopologyNotices', () => {
  test('nothing to say', () => {
    expect(show().text()).toBe('')
  })

  test('each resource that was not loaded is named, under the reason', () => {
    const text = show([error('Secret/ns/a', 'FORBIDDEN'), error('StorageClass//fast', 'NOT_FOUND'), error('httproutes/', 'FORBIDDEN')]).text()
    expect(text).toContain('You have no permission to read: Secret a (ns), httproutes (whole cluster)')
    expect(text).toContain('Does not exist: StorageClass fast')
    expect(show([error('pods/ns', 'UNSPECIFIED')]).text()).toContain('raw words: pods (ns)')
  })

  test('many of them: the first ones, and all when asked', async () => {
    const notices = show(['a', 'b', 'c', 'd', 'e'].map((name) => error(`Secret/ns/${name}`, 'NOT_FOUND')))
    expect(notices.text()).not.toContain('Secret d')
    expect(notices.get('button').text()).toBe('and 2 more')
    await notices.get('button').trigger('click')
    expect(notices.text()).toContain('Secret d (ns), Secret e (ns)')
    expect(notices.text()).not.toContain('more')
  })

  test('the names can be put away, not that the graph is incomplete', async () => {
    const notices = show([error('Secret/ns/a', 'FORBIDDEN'), error('context', 'TIMEOUT')])
    await notices.get('[data-testid="topology-missing-hide"]').trigger('click')
    expect(notices.text()).toBe('The graph is not complete: the cluster did not answer in time')
  })

  test('the time ran out', () => {
    expect(show([error('context', 'TIMEOUT')]).text()).toBe('The graph is not complete: the cluster did not answer in time')
  })

  test('there are more resources than are shown', () => {
    expect(show([], true).text()).toContain('Only 0 resources are shown')
  })
})

describe('isTopologyAvailable', () => {
  test('the Gateway API by its group, not a type that shares the name', () => {
    expect(isTopologyAvailable('gateway.networking.k8s.io.gateways')).toBe(true)
    expect(isTopologyAvailable('gateway.networking.k8s.io.httproutes')).toBe(true)
    expect(isTopologyAvailable('networking.istio.io.gateways')).toBe(false)
    expect(isTopologyAvailable('apps.deployments')).toBe(true)
  })
})
