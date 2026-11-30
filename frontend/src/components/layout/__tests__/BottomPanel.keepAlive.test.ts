/**
 * BottomPanel.keepAlive.test.ts — the real BottomPanel and
 * store: each tab renders through its named shell inside
 * <KeepAlive :include="open tab ids">. A closed tab's content unmounts at once
 * (its onUnmounted frees Monaco / keyboard layers); open tabs stay cached and
 * get onDeactivated / onActivated through the shell (LogsPanel suspends and
 * resumes its stream on them); props and class reach the content component.
 * Panel components are stubbed with a lifecycle recorder.
 */
import { describe, it, expect, beforeEach, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { nextTick } from 'vue'
import { setActivePinia, createPinia } from 'pinia'
import { useBottomPanelStore } from '@/stores/bottomPanelStore'

const life = vi.hoisted(() => ({ events: [] as string[], props: [] as Array<{ tabId: string; cls: string }> }))

vi.mock('@/stores/shellSessionStore', () => ({ useShellSessionStore: () => ({ destroySession: vi.fn() }) }))
vi.mock('@/stores/execSessionStore', () => ({ useExecSessionStore: () => ({ destroySession: vi.fn() }) }))
vi.mock('@/stores/xtermStore', () => ({ useXtermStore: () => ({ destroy: vi.fn() }) }))
vi.mock('@/stores/xtermLogsStore', () => ({ useXtermLogsStore: () => ({ destroy: vi.fn() }) }))
vi.mock('@/features/resources/components/LogsPanel.vue', async () => {
  const { defineComponent, h, onMounted, onUnmounted, onActivated, onDeactivated } = await import('vue')
  return {
    default: defineComponent({
      props: { tabId: { type: String, required: true }, resource: { type: Object, required: true } },
      setup(props, { attrs }) {
        onMounted(() => {
          life.events.push(`mounted:${props.tabId}`)
          life.props.push({ tabId: props.tabId, cls: String(attrs.class ?? '') })
        })
        onUnmounted(() => life.events.push(`unmounted:${props.tabId}`))
        onActivated(() => life.events.push(`activated:${props.tabId}`))
        onDeactivated(() => life.events.push(`deactivated:${props.tabId}`))
        return () => h('div', { 'data-testid': 'LogsPanel' }, props.tabId)
      },
    }),
  }
})
vi.mock('@/features/resources/components/YamlPanel.vue', () => ({ default: { template: '<div />' } }))
vi.mock('@/features/resources/components/DeployPanel.vue', () => ({ default: { template: '<div />' } }))
vi.mock('@/features/shell/components/ShellPanel.vue', () => ({ default: { template: '<div />' } }))
vi.mock('@/features/resources/components/ExecPanel.vue', () => ({ default: { template: '<div />' } }))
vi.mock('@/components/layout/PlaceholderPanel.vue', () => ({ default: { template: '<div />' } }))
vi.mock('@/composables/keyboard', () => ({ usePanelKeyboard: () => {} }))

import BottomPanel from '@/components/layout/BottomPanel.vue'

const ref = (name: string) => ({ clusterId: 'c1', namespace: 'ns', name, kind: 'pods' })

describe('BottomPanel — KeepAlive keeps only open tabs', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    life.events = []
    life.props = []
  })

  it('forwards props and class, keeps open tabs cached, unmounts a closed one at once', async () => {
    const store = useBottomPanelStore()
    const a = store.openLogsTab(ref('a'))!
    mount(BottomPanel)
    await nextTick()
    const b = store.openLogsTab(ref('b'))!
    await nextTick()

    expect(life.props).toEqual([{ tabId: a, cls: 'h-full' }, { tabId: b, cls: 'h-full' }])
    expect(life.events).toContain(`deactivated:${a}`)

    store.setActiveTab(a)
    await nextTick()
    expect(life.events).toContain(`activated:${a}`)
    expect(life.events.filter(e => e === `mounted:${a}`)).toHaveLength(1) // cached, not remounted

    store.removeTab(b) // inactive tab
    await nextTick()
    await nextTick()
    expect(life.events).toContain(`unmounted:${b}`)
    expect(life.events).not.toContain(`unmounted:${a}`)

    store.removeTab(a) // the active one
    await nextTick()
    await nextTick()
    expect(life.events).toContain(`unmounted:${a}`)
  })
})
