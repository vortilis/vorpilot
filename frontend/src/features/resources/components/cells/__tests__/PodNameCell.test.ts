/**
 * PodNameCell.test.ts — the icon of who runs the pod before its name,
 * and the pods table wired to it.
 */
import { describe, expect, test, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { getMiddleware } from '@/config/middleware'
import type { ResourceRow } from '@/services/adapters/types'
import PodNameCell from '../PodNameCell.vue'

vi.mock('../NameLinkCell.vue', () => ({ default: { template: '<a class="name-link" />' } }))

function mountCell(structuredData?: ResourceRow['structuredData']) {
  const row = { name: 'web-1', uid: 'u', namespace: 'ns', cells: [], structuredData } as unknown as ResourceRow
  return mount(PodNameCell, {
    props: { row, column: { key: 'name' } as never, clusterId: 'c1', resourceType: 'pods' },
  })
}

describe('PodNameCell', () => {
  test('shows who runs the pod in the tooltip, and the name', () => {
    const wrapper = mountCell({ owner: { kind: 'Deployment', name: 'web' } })
    expect(wrapper.find('[role="img"]').attributes('title')).toBe('Deployment web')
    expect(wrapper.find('.name-link').exists()).toBe(true)
  })

  test('marks a pod nobody owns', () => {
    expect(mountCell({ owner: {} }).find('[role="img"]').attributes('title')).toBe('No owner')
  })

  test('shows no icon when Scout does not report the owner', () => {
    const wrapper = mountCell({})
    expect(wrapper.find('[role="img"]').exists()).toBe(false)
    expect(wrapper.find('.name-link').exists()).toBe(true)
  })

  test('is the name cell of the pods table only', () => {
    expect(getMiddleware('pods').mutateColumns?.name?.component).toBe(PodNameCell)
    expect(getMiddleware('deployments').mutateColumns?.name?.component).not.toBe(PodNameCell)
  })
})
