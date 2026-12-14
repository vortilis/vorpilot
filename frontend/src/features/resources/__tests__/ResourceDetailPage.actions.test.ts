/**
 * ResourceDetailPage.actions.test.ts — the detail page shows the resource's
 * actions as the table's toolbar, not a menu: the kind's actions from the
 * registry (Describe excluded), view / panel pairs as split buttons, and a
 * button runs its action on the resource the page shows.
 */
import { describe, it, expect, vi, beforeEach } from 'vitest'
import { computed, ref } from 'vue'
import { mount } from '@vue/test-utils'

const route = { params: {} as Record<string, string>, query: {} as Record<string, string>, meta: {} }
vi.mock('vue-router', () => ({
  useRoute: () => route,
  useRouter: () => ({ back: vi.fn(), push: vi.fn() }),
}))
vi.mock('@/composables/useResourceDetailLive', () => ({
  useResourceDetailLive: () => ({
    resource: ref(null), containerMetrics: ref(new Map()), status: ref('loading'), error: ref(null), reconnect: vi.fn(),
  }),
}))
vi.mock('../composables/useDetailActionKeyboard', () => ({ useDetailActionKeyboard: () => {} }))
const executeActionById = vi.fn()
vi.mock('@/services/resourceActions', () => ({ useResourceActions: () => ({ executeActionById }) }))
vi.mock('../composables/useOfferedActions', () => ({ useOfferedActions: () => ({ isOffered: () => true }) }))
vi.mock('@/composables/useDetailSubscriptions', () => ({ useDetailSubscriptions: () => ({ events: ref([]) }) }))
vi.mock('@/composables/usePinAction', () => ({
  usePinAction: () => ({
    isPinnable: computed(() => true), isCurrentViewPinned: computed(() => false),
    isPinDisabled: computed(() => false), pinTooltip: computed(() => 'Pin'), togglePin: vi.fn(),
  }),
}))
vi.mock('@/stores/notificationStore', () => ({ useNotificationStore: () => ({}) }))
vi.mock('@/features/reports/utils/kindMapping', () => ({ isTopologyAvailable: () => true }))

import ResourceDetailPage from '../ResourceDetailPage.vue'
import { TOOLBAR_GROUP_KEY, reloadToolbarGroupChoice } from '../composables/useToolbarGroupChoice'

function open(resourceType: string, name: string, ns?: string) {
  route.params = { cluster: 'c1', resourceType, name }
  route.query = ns ? { ns } : {}
  return mount(ResourceDetailPage, { global: { stubs: { GenericDetail: true } } })
}

describe('ResourceDetailPage actions', () => {
  beforeEach(() => {
    executeActionById.mockClear()
    localStorage.removeItem(TOOLBAR_GROUP_KEY)
    reloadToolbarGroupChoice()
  })

  it('a pod shows its actions as the toolbar, not a menu', () => {
    const page = open('pods', 'web', 'default')
    const toolbar = page.get('[data-testid="detail-actions"]')
    expect(page.text()).not.toContain('Actions')
    const splits = toolbar.findAll('[data-testid="action-split-run"] .split__label').map(s => s.text())
    expect(splits).toEqual(['Logs', 'Exec', 'Edit', 'YAML'])
    for (const id of ['action.fileBrowser', 'action.delete', 'action.portForward', 'action.label']) {
      expect(toolbar.find(`[data-testid="toolbar-action-${id}"]`).exists(), id).toBe(true)
    }
    expect(toolbar.find('[data-testid="toolbar-action-action.describe"]').exists()).toBe(false)
  })

  it('a button runs its action on the resource the page shows', async () => {
    const page = open('pods', 'web', 'default')
    await page.get('[data-testid="toolbar-action-action.delete"]').trigger('click')
    expect(executeActionById).toHaveBeenCalledWith('action.delete', [
      { clusterId: 'c1', kind: 'pods', name: 'web', namespace: 'default' },
    ])
    await page.get('[data-testid="action-split-run"]').trigger('click')
    expect(executeActionById).toHaveBeenLastCalledWith('action.logs', [
      { clusterId: 'c1', kind: 'pods', name: 'web', namespace: 'default' },
    ])
  })

  it('a node: its own actions, on the cluster-scoped resource', async () => {
    const page = open('nodes', 'node-1')
    const toolbar = page.get('[data-testid="detail-actions"]')
    for (const id of ['action.cordon', 'action.uncordon', 'action.drain']) {
      expect(toolbar.find(`[data-testid="toolbar-action-${id}"]`).exists(), id).toBe(true)
    }
    await toolbar.get('[data-testid="toolbar-action-action.drain"]').trigger('click')
    expect(executeActionById).toHaveBeenCalledWith('action.drain', [
      { clusterId: 'c1', kind: 'nodes', name: 'node-1', namespace: '' },
    ])
  })
})
