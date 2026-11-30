/**
 * usePinAction.dom.test.ts — DOM integration test: an aria-disabled pin button
 * at the cap still reaches togglePin(), which surfaces the cap toast.
 *
 * Pre-fix bug: HTML `:disabled` button blocked the native click event, so
 * togglePin() never ran and the toast never fired. Fix: `:aria-disabled` +
 * visual class — the click still reaches togglePin().
 *
 * Mounts a component that wires the shadcn Button exactly as the 4 sites
 * (CommandPaletteHeader, ResourceDetailPage, TopologyRouteView,
 * NamespaceAllResourcesView) do, clicks it while isPinDisabled=true, and
 * asserts the informational cap toast. The cap is the same for everyone
 * (MAX_PINS); there are no licence tiers.
 */
import { describe, it, expect, beforeEach, vi } from 'vitest'
import { defineComponent, h } from 'vue'
import { mount } from '@vue/test-utils'
import { setActivePinia, createPinia } from 'pinia'
import { useNotificationStore } from '@/stores/notificationStore'
import { usePinnedViewsStore, type PinnedView } from '@/stores/pinnedViewsStore'
import { usePinAction } from '@/composables/usePinAction'
import Button from '@/components/ui/button/Button.vue'

const mockRoute = {
  name: 'resource-list' as string,
  params: { cluster: 'prod', resourceType: 'pods' } as Record<string, string>,
  query: { ns: 'default' } as Record<string, string>,
  meta: {} as Record<string, unknown>,
  fullPath: '/c/prod/pods?ns=default',
}
vi.mock('vue-router', () => ({
  useRoute: () => mockRoute,
}))

vi.mock('@/stores/contextStore', () => ({
  useContextStore: () => ({ namespace: 'default' }),
}))
vi.mock('@/stores/filterStore', () => ({
  useFilterStore: () => ({ text: '' }),
}))
vi.mock('@/config/resourceViewConfig', () => ({
  getViewConfig: () => ({ label: 'Pods', icon: 'Box' }),
}))
vi.mock('@/lib/parseViewFilters', () => ({
  buildEffectivePath: (p: string) => p,
  stripDrilldownParam: (p: string) => p,
}))

function createPin(i: number): PinnedView {
  return {
    id: `pin-${i}`,
    type: 'list',
    path: `/c/prod/pods-${i}`,
    cluster: 'prod',
    namespace: 'default',
    label: 'Pods',
    icon: 'Box',
    pinnedAt: i,
  }
}

const PinButtonHarness = defineComponent({
  setup() {
    const { isPinDisabled, togglePin } = usePinAction()
    return () => h(Button, {
      'aria-disabled': isPinDisabled.value,
      onClick: togglePin,
      'data-testid': 'pin-button',
    }, () => 'Pin')
  },
})

describe('usePinAction DOM click (aria-disabled does not block click)', () => {
  beforeEach(() => {
    localStorage.clear()
    setActivePinia(createPinia())
    mockRoute.name = 'resource-list'
    mockRoute.meta = {}
    mockRoute.params = { cluster: 'prod', resourceType: 'pods' }
  })

  it('at the cap: click on the aria-disabled pin button fires the cap toast', async () => {
    const pinned = usePinnedViewsStore()
    for (let i = 0; i < pinned.maxPins; i++) pinned.pinnedViews.push(createPin(i))

    const notify = useNotificationStore()
    const spy = vi.spyOn(notify, 'addNotification')

    const wrapper = mount(PinButtonHarness)

    // aria-disabled (visual + a11y), not the native `disabled` that would block the click.
    const btn = wrapper.find('[data-testid="pin-button"]')
    expect(btn.exists()).toBe(true)
    expect(btn.attributes('aria-disabled')).toBe('true')
    expect(btn.attributes('disabled')).toBeUndefined()

    await btn.trigger('click')

    expect(spy).toHaveBeenCalledTimes(1)
    const call = spy.mock.calls[0][0]
    expect(call.type).toBe('info')
    expect(call.title).toBe('Maximum pins reached')
    expect(call.message).toContain(`maximum of ${pinned.maxPins} pinned views`)
    expect(call.action).toBeUndefined()
  })
})
