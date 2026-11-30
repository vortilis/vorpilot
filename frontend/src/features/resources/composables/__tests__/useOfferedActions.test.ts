/**
 * useOfferedActions.test.ts — port-forward is not offered on Server CE.
 *
 * Covers the rule itself and its two list consumers: the table toolbar
 * (useTableActions.availableActions, which also feeds the embedded pods table)
 * and the detail page's Actions menu (useDetailActions.actions). The hotkey
 * path (useActionHotkeyLayer) reads the same isOffered().
 */
import { describe, test, expect, vi, beforeEach } from 'vitest'
import { ref, computed } from 'vue'

const portForwardAvailable = ref(true)
vi.mock('@/composables/useAppEdition', () => ({
  useAppEdition: () => ({ portForwardAvailable }),
}))

vi.mock('@/services/resourceActions', () => ({
  useResourceActions: () => ({ executeActionById: vi.fn() }),
}))

import { useOfferedActions, PORT_FORWARD_ACTION } from '../useOfferedActions'
import { useTableActions } from '../useTableActions'
import { useDetailActions } from '../useDetailActions'

describe('useOfferedActions', () => {
  beforeEach(() => {
    portForwardAvailable.value = true
  })

  test('offers every action where port-forward is available', () => {
    const { isOffered } = useOfferedActions()
    expect(isOffered(PORT_FORWARD_ACTION)).toBe(true)
    expect(isOffered('action.logs')).toBe(true)
  })

  test('hides only port-forward on Server CE', () => {
    portForwardAvailable.value = false
    const { isOffered } = useOfferedActions()
    expect(isOffered(PORT_FORWARD_ACTION)).toBe(false)
    expect(isOffered('action.logs')).toBe(true)
    expect(isOffered('action.delete')).toBe(true)
  })

  test('table toolbar drops port-forward on Server CE and keeps it elsewhere', () => {
    const { availableActions } = useTableActions({
      clusterId: computed(() => 'c1'),
      resourceType: computed(() => 'pods'),
      getFocusedItem: () => undefined,
      getSelectedItems: () => [],
      selectedCount: computed(() => 0),
    })
    const ids = () => availableActions.value.map((a) => a.id)
    expect(ids()).toContain(PORT_FORWARD_ACTION)

    portForwardAvailable.value = false
    expect(ids()).not.toContain(PORT_FORWARD_ACTION)
    expect(ids().length).toBeGreaterThan(0)
  })

  test('detail page Actions menu drops port-forward on Server CE', () => {
    const { actions } = useDetailActions({
      clusterId: 'c1',
      resourceType: 'pods',
      name: 'p1',
      namespace: 'default',
    })
    expect(actions.value.map((a) => a.id)).toContain(PORT_FORWARD_ACTION)

    portForwardAvailable.value = false
    expect(actions.value.map((a) => a.id)).not.toContain(PORT_FORWARD_ACTION)
  })
})
