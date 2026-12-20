/**
 * ResourceTable.toolbar.test.ts — the table's toolbar wired through
 * ResourceActionToolbar and ToolbarButton: actions are disabled without a
 * target and run through executeToolbarAction with one; Create keeps its
 * label, title and disabled reason, and opens the kind's create page by its
 * key in the table's namespace; Deploy is the primary button with its icon
 * and hotkey.
 */
import { describe, test, expect, beforeEach, vi } from 'vitest'
import { ref, computed } from 'vue'
import { mount } from '@vue/test-utils'
import type { HotkeyDefinition } from '@/composables/keyboard'
import type { ResourceRow } from '@/services/adapters/types'
import type { ServerColumn } from '@/config/columnTypes'

const toolbar = vi.hoisted(() => ({
  actions: [] as unknown[],
  hasTarget: false,
  execute: undefined as unknown,
  createDisabledReason: '',
  push: vi.fn(),
}))

vi.mock('../components/VirtualTable.vue', () => ({
  default: { name: 'VirtualTable', props: ['items', 'columns', 'keyboardEnabled'], template: '<div />' },
}))
vi.mock('../components/MacroToolbar.vue', () => ({
  default: { name: 'MacroToolbar', template: '<div class="macro-toolbar" />' },
}))
vi.mock('vue-router', () => ({ useRouter: () => ({ currentRoute: { value: {} }, push: toolbar.push }) }))
vi.mock('@/composables/useTableSelection', () => ({
  useTableSelection: () => ({
    selectedIds: ref(new Set()), selectedCount: computed(() => 0), focusedUid: ref(null), isKeyboardNav: ref(false),
    isSelected: vi.fn(() => false), isFocused: vi.fn(() => false), handleRowClick: vi.fn(), handleRowDoubleClick: vi.fn(),
    handleContextMenu: vi.fn(), selectAll: vi.fn(), clearSelection: vi.fn(), toggleRowSelection: vi.fn(),
    exitKeyboardNav: vi.fn(), moveFocus: vi.fn(), goToFirst: vi.fn(), goToLast: vi.fn(), toggleFocusedSelection: vi.fn(),
    openFocusedItem: vi.fn(), getFocusedItem: vi.fn(() => null), getSelectedItems: vi.fn(() => []),
    restoreSelection: vi.fn(), restoreFocus: vi.fn(), suppressFocusRecalc: vi.fn(),
  }),
}))
vi.mock('@/features/resources/composables/useTableActions', () => ({
  useTableActions: () => ({
    availableActions: computed(() => toolbar.actions),
    executeToolbarAction: toolbar.execute,
    hasActionTarget: computed(() => toolbar.hasTarget),
  }),
}))
vi.mock('@/features/resources/composables/useTableKeyboard', () => ({ useTableKeyboard: vi.fn() }))
vi.mock('@/features/resources/composables/useResourceActionKeyboard', () => ({ useResourceActionKeyboard: vi.fn() }))
vi.mock('@/features/resources/composables/useCreateAccess', () => ({
  useCreateButton: () => ({
    target: computed(() => ({ group: 'apps', version: 'v1', kind: 'Deployment', namespaced: true, resource: 'deployments' })),
    visible: computed(() => true),
    disabledReason: computed(() => toolbar.createDisabledReason),
  }),
}))
vi.mock('@/stores/contextStore', () => ({ useContextStore: () => ({ namespace: ref('default') }) }))
vi.mock('@/stores/portForwardStore', () => ({
  usePortForwardStore: () => ({
    getPodPfStatus: vi.fn(() => null), getServicePfStatus: vi.fn(() => null),
    getSessionForPod: vi.fn(() => null), getSessionForService: vi.fn(() => null),
  }),
}))
vi.mock('@/services/scoutClient', () => ({ isWailsMode: false, useScoutClient: () => ({}) }))
vi.mock('@/composables/useColumnOrder', () => ({
  useColumnOrder: () => ({ reorderedColumns: ref([]), updateOrder: vi.fn(), resetOrder: vi.fn() }),
}))
vi.mock('@/composables/useColumnVisibility', () => ({
  useColumnVisibility: () => ({ visibleColumns: ref([]), menuItems: ref([]), toggleColumn: vi.fn(), resetVisibility: vi.fn() }),
}))
vi.mock('@/lib/filterParser', () => ({ parseFilter: vi.fn(() => ({})), matchFilter: vi.fn(() => true) }))

import ResourceTable from '../ResourceTable.vue'

const deleteAction = { id: 'action.delete', keys: ['KeyD'], label: 'Delete', context: 'resource-action', category: 'Actions' } as HotkeyDefinition

/** The toolbar button whose label is exactly `label` ("Deploy" is also in "Create Deployment"). */
function button(table: ReturnType<typeof mountTable>, label: string) {
  return table.findAll('button').find(b => b.find('.action-label').exists() && b.get('.action-label').text() === label)
}

function mountTable() {
  return mount(ResourceTable, {
    props: {
      items: [] as ResourceRow[], columns: [] as ServerColumn[], clusterId: 'c1', resourceType: 'deployments',
      isActive: true, selectable: true, showToolbar: true, showFooter: true, keyboardShortcuts: true, enableFiltering: true,
    },
  })
}

describe('ResourceTable toolbar', () => {
  beforeEach(() => {
    toolbar.actions = [deleteAction]
    toolbar.hasTarget = false
    toolbar.execute = vi.fn()
    toolbar.createDisabledReason = ''
  })

  test('an action is disabled without a target', () => {
    const table = mountTable()
    expect(table.get('[data-testid="toolbar-action-action.delete"]').attributes('disabled')).toBeDefined()
  })

  test('with a target an action runs through executeToolbarAction', async () => {
    toolbar.hasTarget = true
    const table = mountTable()
    await table.get('[data-testid="toolbar-action-action.delete"]').trigger('click')
    expect(toolbar.execute).toHaveBeenCalledTimes(1)
    expect(toolbar.execute).toHaveBeenCalledWith(deleteAction)
  })

  test('Create keeps its label, title and disabled reason', () => {
    const enabled = button(mountTable(), 'Create Deployment')
    expect(enabled?.attributes('title')).toBe('Create Deployment from a form')
    expect(enabled?.attributes('disabled')).toBeUndefined()
    expect(enabled?.find('.action-icon').exists()).toBe(true)
    expect(enabled?.find('.action-hotkey').exists()).toBe(false)

    toolbar.createDisabledReason = 'No permission to create deployments'
    const disabled = button(mountTable(), 'Create Deployment')
    expect(disabled?.attributes('title')).toBe('No permission to create deployments')
    expect(disabled?.attributes('disabled')).toBeDefined()
  })

  test('Create opens the kind’s create page by its key, in the table’s namespace', async () => {
    toolbar.push.mockClear()
    await button(mountTable(), 'Create Deployment')!.trigger('click')
    expect(toolbar.push).toHaveBeenCalledWith({ path: '/c/c1/create/apps.deployments', query: { ns: 'default' } })
  })

  test('Deploy is the primary button with its icon and hotkey', () => {
    const deploy = button(mountTable(), 'Deploy')
    expect(deploy).toBeDefined()
    expect(deploy?.classes()).toContain('action-btn--primary')
    expect(deploy?.find('.action-icon').exists()).toBe(true)
    expect(deploy?.get('.action-hotkey').text()).toBe('Ctrl+Shift+N')
    expect(deploy?.attributes('title')).toBe('Deploy YAML manifest (Ctrl+Shift+N)')
  })
})
