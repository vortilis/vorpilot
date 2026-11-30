/**
 * useActionHotkeyLayer.offered.test.ts — the port-forward hotkey does nothing on
 * Server CE: the layer asks useOfferedActions before dispatching.
 */
import { describe, test, expect, vi, beforeEach } from 'vitest'
import { ref } from 'vue'

const portForwardAvailable = ref(true)
const executeActionById = vi.fn()
let handlers: Record<string, () => boolean> = {}

vi.mock('@/composables/useAppEdition', () => ({
  useAppEdition: () => ({ portForwardAvailable }),
}))
vi.mock('@/services/resourceActions', () => ({
  useResourceActions: () => ({ executeActionById }),
}))
vi.mock('@/composables/keyboard', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/composables/keyboard')>()),
  useKeyboardLayer: (opts: { handlers: Record<string, () => boolean> }) => { handlers = opts.handlers },
}))

import { useActionHotkeyLayer } from '../useActionHotkeyLayer'

const target = [{ clusterId: 'c1', kind: 'pods', name: 'p1', namespace: 'default' }]

describe('useActionHotkeyLayer — offered actions', () => {
  beforeEach(() => {
    portForwardAvailable.value = true
    executeActionById.mockClear()
    handlers = {}
    useActionHotkeyLayer({ id: 'resource-action', resourceType: 'pods', getTargets: () => target })
  })

  test('the port-forward hotkey dispatches where port-forward is offered', () => {
    expect(handlers['action.portForward']).toBeDefined()
    expect(handlers['action.portForward']()).toBe(true)
    expect(executeActionById).toHaveBeenCalledWith('action.portForward', target)
  })

  test('on Server CE the port-forward hotkey passes the key on and dispatches nothing', () => {
    portForwardAvailable.value = false
    expect(handlers['action.portForward']()).toBe(false)
    expect(executeActionById).not.toHaveBeenCalled()
  })
})
