/**
 * useActionHotkeyLayer.test.ts — the resource action hotkeys as a layer of the
 * real keyboard manager: handlers come from the registry, the detail page
 * acts on the resource it shows, an action that does not apply to the type
 * does nothing, typing in an input never triggers an action, and the table's
 * layer and the detail page's layer never unregister each other.
 */
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { defineComponent, h, ref } from 'vue'
import { mount, type VueWrapper } from '@vue/test-utils'

const executeActionById = vi.fn()
vi.mock('@/services/resourceActions', () => ({
  useResourceActions: () => ({ executeActionById }),
}))

import { hotkeyRegistry, provideKeyboardManager } from '@/composables/keyboard'
import type { ResourceRef } from '@/services/resourceActions'
import { actionHotkeyIds, useActionHotkeyLayer } from '../useActionHotkeyLayer'
import { useDetailActionKeyboard } from '../useDetailActionKeyboard'

const DETAIL_POD: ResourceRef = { clusterId: 'c1', kind: 'pods', name: 'web-0', namespace: 'shop' }
const TABLE_POD: ResourceRef = { clusterId: 'c1', kind: 'pods', name: 'focused-row', namespace: 'shop' }

const Detail = defineComponent({
  setup() {
    useDetailActionKeyboard({
      clusterId: DETAIL_POD.clusterId, resourceType: DETAIL_POD.kind,
      name: DETAIL_POD.name, namespace: DETAIL_POD.namespace,
    })
    return () => h('div')
  },
})

const Table = defineComponent({
  setup() {
    useActionHotkeyLayer({ id: 'resource-action', resourceType: 'pods', getTargets: () => [TABLE_POD] })
    return () => h('div')
  },
})

const showDetail = ref(true)
const showTable = ref(false)
const Host = defineComponent({
  setup() {
    provideKeyboardManager()
    return () => h('div', [
      showDetail.value ? h(Detail) : null,
      showTable.value ? h(Table) : null,
      h('input', { id: 'field' }),
    ])
  },
})

function press(code: string, modifiers: { shift?: boolean, alt?: boolean } = {}): void {
  window.dispatchEvent(new KeyboardEvent('keydown', {
    code, shiftKey: !!modifiers.shift, altKey: !!modifiers.alt, bubbles: true, cancelable: true,
  }))
}

let wrapper: VueWrapper | null = null
async function mountHost(detail: boolean, table: boolean): Promise<void> {
  showDetail.value = detail
  showTable.value = table
  wrapper = mount(Host, { attachTo: document.body })
  await wrapper.vm.$nextTick()
}

beforeEach(() => executeActionById.mockClear())
afterEach(() => {
  wrapper?.unmount()
  wrapper = null
})

describe('actionHotkeyIds', () => {
  it('is every resource-action hotkey with keys, built from the registry', () => {
    const expected = hotkeyRegistry
      .filter(hk => hk.context === 'resource-action' && hk.keys.length > 0)
      .map(hk => hk.id)
    expect(actionHotkeyIds()).toEqual(expected)
    expect(actionHotkeyIds()).toContain('action.logs')
    expect(actionHotkeyIds()).not.toContain('action.describe')
  })
})

describe('detail page action hotkeys', () => {
  it('act on the resource the page shows', async () => {
    await mountHost(true, false)
    press('KeyL', { shift: true })
    expect(executeActionById).toHaveBeenCalledWith('action.logs', [DETAIL_POD])
    press('KeyD', { shift: true })
    expect(executeActionById).toHaveBeenCalledWith('action.delete', [DETAIL_POD])
  })

  it('ignore an action that does not apply to the resource type', async () => {
    await mountHost(true, false)
    press('KeyR', { shift: true }) // Restart: workloads only
    expect(executeActionById).not.toHaveBeenCalled()
  })

  it('never fire while typing in an input', async () => {
    await mountHost(true, false)
    ;(document.getElementById('field') as HTMLInputElement).focus()
    press('KeyL', { shift: true })
    expect(executeActionById).not.toHaveBeenCalled()
    ;(document.getElementById('field') as HTMLInputElement).blur()
  })

  it('give a shared key to the action of the shown resource type', async () => {
    // Shift+S and Shift+T are bound to several actions on disjoint types;
    // useKeyboardLayer chains them and the inapplicable ones pass the key on.
    // Shift+P is Suspend on workloads, Shift+Alt+P Resume (port-forward on
    // pods shares Shift+P but is not offered without an extension).
    const cases: Array<[string, string, string, boolean?]> = [
      ['pods', 'KeyS', 'action.exec'],
      ['deployments', 'KeyS', 'action.scale'],
      ['cronjobs', 'KeyS', 'action.suspend'],
      ['namespaces', 'KeyS', 'action.suspendNamespace'],
      ['cronjobs', 'KeyT', 'action.trigger'],
      ['jobs', 'KeyT', 'action.retrigger'],
      ['deployments', 'KeyP', 'action.suspendWorkload'],
      ['daemonsets', 'KeyP', 'action.suspendWorkload'],
      ['statefulsets', 'KeyP', 'action.resumeWorkload', true],
    ]
    for (const [kind, code, actionId, alt] of cases) {
      const Shown = defineComponent({
        setup() {
          useDetailActionKeyboard({ clusterId: 'c1', resourceType: kind, name: 'x', namespace: 'ns' })
          return () => h('div')
        },
      })
      const host = mount(defineComponent({
        setup() {
          provideKeyboardManager()
          return () => h(Shown)
        },
      }), { attachTo: document.body })
      await host.vm.$nextTick()
      executeActionById.mockClear()
      press(code, { shift: true, alt })
      expect(executeActionById, `${kind} Shift+${code}`).toHaveBeenCalledTimes(1)
      expect(executeActionById.mock.calls[0][0], `${kind} Shift+${code}`).toBe(actionId)
      host.unmount()
    }
  })

  it('survive the table layer going away, and the table survives the detail page', async () => {
    await mountHost(true, true)
    showTable.value = false // the table turns its layer off after the detail page mounted
    await wrapper!.vm.$nextTick()
    press('KeyL', { shift: true })
    expect(executeActionById).toHaveBeenLastCalledWith('action.logs', [DETAIL_POD])

    showTable.value = true
    await wrapper!.vm.$nextTick()
    showDetail.value = false // back to the list: the detail page unmounts
    await wrapper!.vm.$nextTick()
    press('KeyL', { shift: true })
    expect(executeActionById).toHaveBeenLastCalledWith('action.logs', [TABLE_POD])
  })
})
