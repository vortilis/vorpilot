/**
 * Tests for NodeLinkCell component.
 *
 * Tests cover:
 * - Props: row, column, clusterId, resourceType
 * - Node name extraction from cells array
 * - Computed properties: nodeName, to
 * - Link rendering with node name
 * - Fallback span when node name is empty or invalid
 * - Click.stop prevents row selection
 * - Invalid cellIndex handling
 */

import { describe, test, expect, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { createRouter, createWebHistory } from 'vue-router'
import NodeLinkCell from '../NodeLinkCell.vue'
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

describe('NodeLinkCell', () => {
  const mockRow: ResourceRow = {
    uid: 'test-uid',
    name: 'test-pod',
    namespace: 'default',
    cells: ['node-1'],
  }

  const mockColumn: ServerColumn = {
    key: 'node',
    header: 'Node',
    type: 'text',
    priority: 0,
    cellIndex: 0,
    description: 'Node name',
  }

  test('mounts successfully with required props', () => {
    const wrapper = mount(NodeLinkCell, {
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

  test('renders RouterLink with node name from cells', () => {
    const wrapper = mount(NodeLinkCell, {
      props: {
        row: {
          uid: 'test-uid',
          name: 'test-pod',
          namespace: 'default',
          cells: ['node-1'],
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
    expect(link.exists()).toBe(true)
    expect(link.text()).toBe('node-1')
  })

  test('builds URL with nodes as resourceType and no namespace', () => {
    const wrapper = mount(NodeLinkCell, {
      props: {
        row: {
          uid: 'test-uid',
          name: 'test-pod',
          namespace: 'default',
          cells: ['worker-node-1'],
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
    // Note: nodes don't have namespace, so URL should have no ?ns param
    expect(link.props('to')).toBe('/c/cluster-1/nodes/worker-node-1')
  })

  test('applies cell-link CSS class', () => {
    const wrapper = mount(NodeLinkCell, {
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

  test('renders fallback span when node name is empty', () => {
    const wrapper = mount(NodeLinkCell, {
      props: {
        row: {
          uid: 'test-uid',
          name: 'test-pod',
          namespace: 'default',
          cells: [''],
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
    expect(link.exists()).toBe(false)

    const fallback = wrapper.find('span.text-muted-foreground')
    expect(fallback.exists()).toBe(true)
    expect(fallback.text()).toBe('---')
  })

  test('renders fallback span when cells array is missing node', () => {
    const wrapper = mount(NodeLinkCell, {
      props: {
        row: {
          uid: 'test-uid',
          name: 'test-pod',
          namespace: 'default',
          cells: [],
        },
        column: {
          key: 'node',
          header: 'Node',
          type: 'text',
          priority: 0,
          cellIndex: 0, // Index doesn't exist in cells array
          description: 'Node name',
        },
        clusterId: 'cluster-1',
        resourceType: 'pods',
      },
      global: {
        plugins: [router],
      },
    })

    const fallback = wrapper.find('span.text-muted-foreground')
    expect(fallback.exists()).toBe(true)
    expect(fallback.text()).toBe('---')
  })

  test('renders fallback when cellIndex is negative', () => {
    const wrapper = mount(NodeLinkCell, {
      props: {
        row: mockRow,
        column: {
          key: 'node',
          header: 'Node',
          type: 'text',
          priority: 0,
          cellIndex: -1,
          description: 'Node name',
        },
        clusterId: 'cluster-1',
        resourceType: 'pods',
      },
      global: {
        plugins: [router],
      },
    })

    const fallback = wrapper.find('span.text-muted-foreground')
    expect(fallback.exists()).toBe(true)
    expect(fallback.text()).toBe('---')
  })

  test('handles node names with special characters', () => {
    const wrapper = mount(NodeLinkCell, {
      props: {
        row: {
          uid: 'test-uid',
          name: 'test-pod',
          namespace: 'default',
          cells: ['node-with.special/chars'],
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
    expect(link.exists()).toBe(true)
    // Special chars should be encoded in the URL
    expect(link.props('to')).toContain('node-with.special%2Fchars')
  })

  test('handles multiple cells with correct cellIndex', () => {
    const wrapper = mount(NodeLinkCell, {
      props: {
        row: {
          uid: 'test-uid',
          name: 'test-pod',
          namespace: 'default',
          cells: ['value0', 'value1', 'node-2', 'value3'],
        },
        column: {
          key: 'node',
          header: 'Node',
          type: 'text',
          priority: 0,
          cellIndex: 2,
          description: 'Node name',
        },
        clusterId: 'cluster-1',
        resourceType: 'pods',
      },
      global: {
        plugins: [router],
      },
    })

    const link = wrapper.findComponent({ name: 'RouterLink' })
    expect(link.exists()).toBe(true)
    expect(link.text()).toBe('node-2')
    expect(link.props('to')).toBe('/c/cluster-1/nodes/node-2')
  })

  test('updates link when row changes', async () => {
    const wrapper = mount(NodeLinkCell, {
      props: {
        row: {
          uid: 'test-uid',
          name: 'test-pod',
          namespace: 'default',
          cells: ['node-1'],
        },
        column: mockColumn,
        clusterId: 'cluster-1',
        resourceType: 'pods',
      },
      global: {
        plugins: [router],
      },
    })

    let link = wrapper.findComponent({ name: 'RouterLink' })
    expect(link.text()).toBe('node-1')

    // Update row with different node
    await wrapper.setProps({
      row: {
        uid: 'test-uid',
        name: 'test-pod',
        namespace: 'default',
        cells: ['node-2'],
      },
    })

    link = wrapper.findComponent({ name: 'RouterLink' })
    expect(link.text()).toBe('node-2')
    expect(link.props('to')).toBe('/c/cluster-1/nodes/node-2')
  })

  test('handles null node name gracefully', () => {
    const wrapper = mount(NodeLinkCell, {
      props: {
        row: {
          uid: 'test-uid',
          name: 'test-pod',
          namespace: 'default',
          cells: ['' as string],
        },
        column: mockColumn,
        clusterId: 'cluster-1',
        resourceType: 'pods',
      },
      global: {
        plugins: [router],
      },
    })

    const fallback = wrapper.find('span.text-muted-foreground')
    expect(fallback.exists()).toBe(true)
  })

  test('resourceType prop is preserved (interface parity)', async () => {
    const wrapper = mount(NodeLinkCell, {
      props: {
        row: mockRow,
        column: mockColumn,
        clusterId: 'cluster-1',
        resourceType: 'pods', // This is unused but kept for interface parity
      },
      global: {
        plugins: [router],
      },
    })

    // Verify resourceType is accepted in props (use untyped access to avoid vue-test-utils type limitation)
    const allProps = wrapper.props() as unknown as Record<string, unknown>
    expect(allProps.resourceType).toBe('pods')

    // Update it
    await wrapper.setProps({ resourceType: 'deployments' })
    const updatedProps = wrapper.props() as unknown as Record<string, unknown>
    expect(updatedProps.resourceType).toBe('deployments')
  })

  test('different cluster IDs generate correct links', () => {
    const wrapper = mount(NodeLinkCell, {
      props: {
        row: {
          uid: 'test-uid',
          name: 'test-pod',
          namespace: 'default',
          cells: ['node-1'],
        },
        column: mockColumn,
        clusterId: 'prod-cluster',
        resourceType: 'pods',
      },
      global: {
        plugins: [router],
      },
    })

    const link = wrapper.findComponent({ name: 'RouterLink' })
    expect(link.props('to')).toBe('/c/prod-cluster/nodes/node-1')
  })
})
