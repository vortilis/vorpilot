/**
 * panelTabShell.ts — one named shell component per bottom-panel tab.
 *
 * BottomPanel keeps tab contents in <KeepAlive :max="10">. KeepAlive's
 * include/exclude match the cached component's NAME, never its key, and the
 * panel components are shared by every tab of a type. Without a name per tab,
 * a closed tab stayed mounted in the cache until LRU pushed it out — up to ten
 * closed tabs, a YAML one with a live Monaco instance, a logs one with its
 * keyboard layer still registered. A shell named after tab.id that renders the
 * tab's component lets `:include="<live tab ids>"` prune a closed tab at once,
 * so its onUnmounted runs as the component expects.
 *
 * Shells are cached per id (KeepAlive needs a stable component type for a
 * tab) and forgotten once their tab is gone. `mountedPanelTabs` holds the ids
 * of mounted shells (cached ones included) for the leak probe.
 */
import { defineComponent, h, onMounted, onUnmounted, type Component, type PropType } from 'vue'

const shells = new Map<string, Component>()

/** Ids of the tab shells currently mounted (active or kept alive). */
export const mountedPanelTabs = new Set<string>()

/**
 * The shell component for a tab. Pass the tab's content component as the
 * `content` prop; every other attribute goes to the content component.
 */
export function panelTabShell(tabId: string): Component {
  let shell = shells.get(tabId)
  if (!shell) {
    shell = defineComponent({
      name: tabId,
      inheritAttrs: false,
      props: {
        content: { type: [Object, Function] as PropType<Component>, required: true },
      },
      setup(props, { attrs }) {
        onMounted(() => { mountedPanelTabs.add(tabId) })
        onUnmounted(() => { mountedPanelTabs.delete(tabId) })
        return () => h(props.content, attrs)
      },
    })
    shells.set(tabId, shell)
  }
  return shell
}

/** Drop the shells of tabs that no longer exist. */
export function forgetPanelTabShells(liveIds: ReadonlySet<string>): void {
  for (const id of Array.from(shells.keys())) {
    if (!liveIds.has(id)) shells.delete(id)
  }
}
