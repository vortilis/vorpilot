/**
 * Tests for NamespaceLinkCell component.
 *
 * Tests cover:
 * - Renders namespace name from row.namespace as a router-link
 * - URL targets /c/{clusterId}/namespaces/{name} (no ?ns=, namespace is cluster-scoped)
 * - Special-character names are URL-encoded
 * - Empty/null namespace → fallback '---' (no link)
 * - cell-link CSS class applied
 * - Updates when row props change
 */

import { describe, test, expect, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { createRouter, createWebHistory } from 'vue-router'
import NamespaceLinkCell from '../NamespaceLinkCell.vue'
import type { ResourceRow } from '@/services/adapters/types'
import type { ServerColumn } from '@/config/columnTypes'

vi.mock('@/utils/buildDetailUrl', () => ({
  buildDetailUrl: vi.fn(({ clusterId, resourceType, name, namespace }) => {
    const base = `/c/${clusterId}/${resourceType}/${encodeURIComponent(name)}`
    return namespace ? `${base}?ns=${encodeURIComponent(namespace)}` : base
  }),
}))

const router = createRouter({
  history: createWebHistory(),
  routes: [
    { path: '/', component: { template: '<div>Home</div>' } },
    { path: '/c/:clusterId/:resourceType/:name', component: { template: '<div>Detail</div>' } },
  ],
})

const mockColumn: ServerColumn = {
  key: 'namespace',
  header: 'Namespace',
  type: 'text',
  priority: 0,
  cellIndex: 1,
  description: 'Namespace of the resource',
}

function mountCell(row: ResourceRow, opts?: { clusterId?: string; resourceType?: string }) {
  return mount(NamespaceLinkCell, {
    props: {
      row,
      column: mockColumn,
      clusterId: opts?.clusterId ?? 'cluster-1',
      resourceType: opts?.resourceType ?? 'pods',
    },
    global: { plugins: [router] },
  })
}

describe('NamespaceLinkCell', () => {
  test('mounts successfully with required props', () => {
    const wrapper = mountCell({ uid: 'u1', name: 'pod-1', namespace: 'default', cells: [] })
    expect(wrapper.exists()).toBe(true)
  })

  test('renders RouterLink with namespace name', () => {
    const wrapper = mountCell({ uid: 'u1', name: 'pod-1', namespace: 'kube-system', cells: [] })
    const link = wrapper.findComponent({ name: 'RouterLink' })
    expect(link.exists()).toBe(true)
    expect(link.text()).toBe('kube-system')
  })

  test('builds URL targeting namespaces resource without ?ns= (cluster-scoped)', () => {
    const wrapper = mountCell({ uid: 'u1', name: 'pod-1', namespace: 'kube-system', cells: [] })
    const link = wrapper.findComponent({ name: 'RouterLink' })
    expect(link.props('to')).toBe('/c/cluster-1/namespaces/kube-system')
  })

  test('ignores prop resourceType — always links to namespaces', () => {
    const wrapper = mountCell(
      { uid: 'u1', name: 'svc-1', namespace: 'monitoring', cells: [] },
      { resourceType: 'services' },
    )
    const link = wrapper.findComponent({ name: 'RouterLink' })
    expect(link.props('to')).toBe('/c/cluster-1/namespaces/monitoring')
  })

  test('URL-encodes namespace names with special characters', () => {
    const wrapper = mountCell({ uid: 'u1', name: 'pod-1', namespace: 'ns/with-slash', cells: [] })
    const link = wrapper.findComponent({ name: 'RouterLink' })
    expect(link.props('to')).toBe('/c/cluster-1/namespaces/ns%2Fwith-slash')
  })

  test('renders fallback when namespace is undefined (cluster-scoped row)', () => {
    const wrapper = mountCell({ uid: 'u1', name: 'node-1', namespace: undefined, cells: [] })
    expect(wrapper.findComponent({ name: 'RouterLink' }).exists()).toBe(false)
    expect(wrapper.text()).toBe('---')
    expect(wrapper.find('span').classes()).toContain('text-muted-foreground')
  })

  test('renders fallback when namespace is empty string', () => {
    const wrapper = mountCell({ uid: 'u1', name: 'res-1', namespace: '', cells: [] })
    expect(wrapper.findComponent({ name: 'RouterLink' }).exists()).toBe(false)
    expect(wrapper.text()).toBe('---')
  })

  test('applies cell-link CSS class to the link', () => {
    const wrapper = mountCell({ uid: 'u1', name: 'pod-1', namespace: 'default', cells: [] })
    const link = wrapper.findComponent({ name: 'RouterLink' })
    expect(link.classes()).toContain('cell-link')
  })

  test('updates URL when row.namespace changes', async () => {
    const wrapper = mountCell({ uid: 'u1', name: 'pod-1', namespace: 'default', cells: [] })
    let link = wrapper.findComponent({ name: 'RouterLink' })
    expect(link.props('to')).toBe('/c/cluster-1/namespaces/default')

    await wrapper.setProps({
      row: { uid: 'u1', name: 'pod-1', namespace: 'kube-system', cells: [] },
    })

    link = wrapper.findComponent({ name: 'RouterLink' })
    expect(link.props('to')).toBe('/c/cluster-1/namespaces/kube-system')
  })

  test('updates URL when clusterId changes', async () => {
    const wrapper = mountCell({ uid: 'u1', name: 'pod-1', namespace: 'default', cells: [] })
    expect(wrapper.findComponent({ name: 'RouterLink' }).props('to'))
      .toBe('/c/cluster-1/namespaces/default')

    await wrapper.setProps({ clusterId: 'cluster-2' })

    expect(wrapper.findComponent({ name: 'RouterLink' }).props('to'))
      .toBe('/c/cluster-2/namespaces/default')
  })

  test('falls back to ---' + ' when row switches from namespaced to cluster-scoped', async () => {
    const wrapper = mountCell({ uid: 'u1', name: 'pod-1', namespace: 'default', cells: [] })
    expect(wrapper.findComponent({ name: 'RouterLink' }).exists()).toBe(true)

    await wrapper.setProps({
      row: { uid: 'u1', name: 'node-1', namespace: undefined, cells: [] },
    })

    expect(wrapper.findComponent({ name: 'RouterLink' }).exists()).toBe(false)
    expect(wrapper.text()).toBe('---')
  })
})
