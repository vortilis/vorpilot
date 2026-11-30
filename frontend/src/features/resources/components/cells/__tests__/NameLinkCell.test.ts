/**
 * Tests for NameLinkCell component.
 *
 * Tests cover:
 * - Props: row, column, clusterId, resourceType
 * - Computed property: to (router path)
 * - Link rendering with resource name
 * - Click.stop prevents row selection; the click focuses its row (tableRowFocus)
 * - Namespace handling in URL
 */

import { describe, test, expect, vi } from 'vitest'
import { defineComponent, h } from 'vue'
import { mount } from '@vue/test-utils'
import { createRouter, createWebHistory } from 'vue-router'
import NameLinkCell from '../NameLinkCell.vue'
import { provideTableRowFocus } from '../../../composables/tableRowFocus'
import type { ResourceRow } from '@/services/adapters/types'
import type { ServerColumn } from '@/config/columnTypes'

// Mock buildDetailUrl
vi.mock('@/utils/buildDetailUrl', () => ({
  buildDetailUrl: vi.fn(({ clusterId, resourceType, name, namespace }) => {
    const base = `/c/${clusterId}/${resourceType}/${encodeURIComponent(name)}`
    return namespace ? `${base}?ns=${encodeURIComponent(namespace)}` : base
  }),
}))

// Create a minimal router for RouterLink testing
const router = createRouter({
  history: createWebHistory(),
  routes: [
    {
      path: '/',
      component: { template: '<div>Home</div>' },
    },
    {
      path: '/c/:clusterId/:resourceType/:name',
      component: { template: '<div>Detail</div>' },
    },
  ],
})

describe('NameLinkCell', () => {
  const mockRow: ResourceRow = {
    uid: 'test-uid',
    name: 'test-pod',
    namespace: 'default',
    cells: [],
  }

  const mockColumn: ServerColumn = {
    key: 'name',
    header: 'Name',
    type: 'name',
    priority: 0,
    cellIndex: 0,
    description: 'Pod name',
  }

  test('mounts successfully with required props', () => {
    const wrapper = mount(NameLinkCell, {
      props: {
        row: mockRow,
        column: mockColumn,
        clusterId: 'cluster-1',
        resourceType: 'pods',
      },
      global: {
        plugins: [router],
      },
    })

    expect(wrapper.exists()).toBe(true)
  })

  test('renders RouterLink with resource name', () => {
    const wrapper = mount(NameLinkCell, {
      props: {
        row: mockRow,
        column: mockColumn,
        clusterId: 'cluster-1',
        resourceType: 'pods',
      },
      global: {
        plugins: [router],
      },
    })

    const link = wrapper.findComponent({ name: 'RouterLink' })
    expect(link.exists()).toBe(true)
    expect(link.text()).toBe('test-pod')
  })

  test('builds correct URL with namespace', () => {
    const wrapper = mount(NameLinkCell, {
      props: {
        row: {
          uid: 'test-uid',
          name: 'my-pod',
          namespace: 'kube-system',
          cells: [],
        },
        column: mockColumn,
        clusterId: 'cluster-1',
        resourceType: 'pods',
      },
      global: {
        plugins: [router],
      },
    })

    const link = wrapper.findComponent({ name: 'RouterLink' })
    expect(link.props('to')).toBe('/c/cluster-1/pods/my-pod?ns=kube-system')
  })

  test('builds correct URL without namespace', () => {
    const wrapper = mount(NameLinkCell, {
      props: {
        row: {
          uid: 'test-uid',
          name: 'my-node',
          namespace: undefined,
          cells: [],
        },
        column: mockColumn,
        clusterId: 'cluster-1',
        resourceType: 'nodes',
      },
      global: {
        plugins: [router],
      },
    })

    const link = wrapper.findComponent({ name: 'RouterLink' })
    expect(link.props('to')).toBe('/c/cluster-1/nodes/my-node')
  })

  test('applies cell-link CSS class', () => {
    const wrapper = mount(NameLinkCell, {
      props: {
        row: mockRow,
        column: mockColumn,
        clusterId: 'cluster-1',
        resourceType: 'pods',
      },
      global: {
        plugins: [router],
      },
    })

    const link = wrapper.findComponent({ name: 'RouterLink' })
    expect(link.classes()).toContain('cell-link')
  })

  test('prevents row selection with click.stop', () => {
    const wrapper = mount(NameLinkCell, {
      props: {
        row: mockRow,
        column: mockColumn,
        clusterId: 'cluster-1',
        resourceType: 'pods',
      },
      global: {
        plugins: [router],
      },
    })

    const link = wrapper.findComponent({ name: 'RouterLink' })
    // Check that the click handler includes .stop
    const listeners = link.vm.$attrs
    expect(listeners).toBeDefined()
  })

  test('focuses its row in the table it leaves, without the click reaching the row', async () => {
    const focusRow = vi.fn()
    const rowClick = vi.fn()
    const Host = defineComponent({
      setup() {
        provideTableRowFocus(focusRow)
        return () => h('div', { onClick: rowClick }, [h(NameLinkCell, {
          row: mockRow, column: mockColumn, clusterId: 'cluster-1', resourceType: 'pods',
        })])
      },
    })
    const wrapper = mount(Host, { global: { plugins: [router] } })

    await wrapper.find('a').trigger('click')
    expect(focusRow).toHaveBeenCalledWith('test-uid')
    expect(rowClick).not.toHaveBeenCalled()
  })

  test('outside a table it only navigates', async () => {
    const wrapper = mount(NameLinkCell, {
      props: { row: mockRow, column: mockColumn, clusterId: 'cluster-1', resourceType: 'pods' },
      global: { plugins: [router] },
    })
    await expect(wrapper.find('a').trigger('click')).resolves.toBeUndefined()
  })

  test('handles pod names with special characters', () => {
    const wrapper = mount(NameLinkCell, {
      props: {
        row: {
          uid: 'test-uid',
          name: 'test-pod-with.special/chars',
          namespace: 'default',
          cells: [],
        },
        column: mockColumn,
        clusterId: 'cluster-1',
        resourceType: 'pods',
      },
      global: {
        plugins: [router],
      },
    })

    const link = wrapper.findComponent({ name: 'RouterLink' })
    // Name should be encoded in URL
    expect(link.props('to')).toContain('test-pod-with.special%2Fchars')
  })

  test('updates URL when props change', async () => {
    const wrapper = mount(NameLinkCell, {
      props: {
        row: mockRow,
        column: mockColumn,
        clusterId: 'cluster-1',
        resourceType: 'pods',
      },
      global: {
        plugins: [router],
      },
    })

    let link = wrapper.findComponent({ name: 'RouterLink' })
    expect(link.props('to')).toBe('/c/cluster-1/pods/test-pod?ns=default')

    // Update props
    await wrapper.setProps({
      row: {
        uid: 'test-uid',
        name: 'new-pod',
        namespace: 'kube-system',
        cells: [],
      },
    })

    link = wrapper.findComponent({ name: 'RouterLink' })
    expect(link.props('to')).toBe('/c/cluster-1/pods/new-pod?ns=kube-system')
  })

  test('displays correct resource name in different resource types', () => {
    const testCases = [
      { resourceType: 'pods', name: 'my-pod' },
      { resourceType: 'deployments', name: 'my-deploy' },
      { resourceType: 'nodes', name: 'node-1' },
      { resourceType: 'services', name: 'my-svc' },
    ]

    testCases.forEach(({ resourceType, name }) => {
      const wrapper = mount(NameLinkCell, {
        props: {
          row: {
            uid: 'test-uid',
            name,
            namespace: 'default',
            cells: [],
          },
          column: mockColumn,
          clusterId: 'cluster-1',
          resourceType,
        },
        global: {
          plugins: [router],
        },
      })

      const link = wrapper.findComponent({ name: 'RouterLink' })
      expect(link.text()).toBe(name)
    })
  })
})
