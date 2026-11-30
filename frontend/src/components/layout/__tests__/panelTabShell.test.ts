/**
 * panelTabShell.test.ts — bottom-panel tabs render through a
 * shell named after the tab id inside <KeepAlive :include="open tab ids">,
 * the same shape as BottomPanel. Closing a tab — inactive or the active one —
 * unmounts its content at once (its onUnmounted frees Monaco / keyboard
 * layers); open tabs stay cached and are not remounted when switched back to.
 */
import { describe, it, expect, beforeEach } from 'vitest'
import { computed, defineComponent, h, KeepAlive, nextTick, onMounted, onUnmounted, ref } from 'vue'
import { mount } from '@vue/test-utils'
import { panelTabShell, forgetPanelTabShells, mountedPanelTabs } from '../panelTabShell'

const life = { mounted: [] as string[], unmounted: [] as string[] }

const Content = defineComponent({
  props: { tabId: { type: String, required: true } },
  setup(props) {
    onMounted(() => life.mounted.push(props.tabId))
    onUnmounted(() => life.unmounted.push(props.tabId))
    return () => h('div', props.tabId)
  },
})

function harness(initial: string[]) {
  const tabs = ref([...initial])
  const active = ref(initial[0])
  const live = computed(() => tabs.value)
  const Panel = defineComponent({
    setup() {
      return () => h(KeepAlive, { max: 10, include: live.value }, [
        active.value
          ? h(panelTabShell(active.value), { key: active.value, content: Content, tabId: active.value })
          : null,
      ])
    },
  })
  const wrapper = mount(Panel)
  async function show(id: string) {
    active.value = id
    await nextTick()
  }
  async function close(id: string) {
    tabs.value = tabs.value.filter(t => t !== id)
    if (active.value === id) active.value = tabs.value[0]
    forgetPanelTabShells(new Set(tabs.value))
    await nextTick()
    await nextTick() // KeepAlive prunes in a post-flush watcher
  }
  return { wrapper, show, close }
}

describe('panelTabShell — closed tabs leave the KeepAlive cache', () => {
  beforeEach(() => {
    life.mounted = []
    life.unmounted = []
    mountedPanelTabs.clear()
  })

  // Tab ids name the shell components, so they avoid HTML element names
  // ("a", "b"), which Vue refuses as component names.
  it('keeps open tabs cached across switches', async () => {
    const { show } = harness(['tab-a', 'tab-b'])
    await show('tab-b')
    await show('tab-a')
    await show('tab-b')
    expect(life.mounted).toEqual(['tab-a', 'tab-b'])
    expect(life.unmounted).toEqual([])
    expect([...mountedPanelTabs].sort()).toEqual(['tab-a', 'tab-b'])
  })

  it('unmounts an inactive tab as soon as it is closed', async () => {
    const { show, close } = harness(['tab-a', 'tab-b', 'tab-c'])
    await show('tab-b')
    await show('tab-c')
    await close('tab-b')
    expect(life.unmounted).toEqual(['tab-b'])
    expect([...mountedPanelTabs].sort()).toEqual(['tab-a', 'tab-c'])
  })

  it('unmounts the active tab when it is closed', async () => {
    const { show, close } = harness(['tab-a', 'tab-b'])
    await show('tab-b')
    await close('tab-b')
    expect(life.unmounted).toEqual(['tab-b'])
    expect(life.mounted.filter(id => id === 'tab-a')).toHaveLength(1) // tab-a was cached, not remounted
  })

  it('gives each tab its own named shell and forgets the closed ones', () => {
    const a = panelTabShell('tab-a')
    expect(panelTabShell('tab-a')).toBe(a)
    expect((a as { name?: string }).name).toBe('tab-a')
    forgetPanelTabShells(new Set())
    expect(panelTabShell('tab-a')).not.toBe(a)
  })
})
