/**
 * usePinAction - Composable for pin/unpin actions on the current view.
 *
 * Provides reactive pin state and toggle action based on current route context.
 * Used by CommandPaletteHeader (list pins), ResourceDetailPage (detail pins),
 * and TopologyRouteView (topology pins).
 *
 * Pin type is inferred from route (ORDER MATTERS -- route-name checks first):
 * - route.name === 'resource-topology' -> 'topology'
 * - route.name === 'resource-all-resources' -> 'all-resources'
 * - route.meta.isDetail === true (catches resource-detail, yaml, logs, etc.) -> 'detail'
 * - otherwise -> 'list'
 *
 * Note: resource-topology and resource-all-resources also have meta.isDetail=true
 * in the router, so the name checks MUST come before the meta check.
 *
 * isPinDisabled follows `pinnedStore.canPin()` (the pin cap); togglePin()
 * surfaces a toast on a disabled click instead of returning silently.
 */
import { computed } from 'vue'
import { useRoute } from 'vue-router'
import { storeToRefs } from 'pinia'
import { usePinnedViewsStore } from '@/stores/pinnedViewsStore'
import { useContextStore } from '@/stores/contextStore'
import { useFilterStore } from '@/stores/filterStore'
import { useNotificationStore } from '@/stores/notificationStore'
import { getViewConfig } from '@/config/resourceViewConfig'
import { buildEffectivePath, stripDrilldownParam } from '@/lib/parseViewFilters'
import type { PinnedViewType } from '@/stores/pinnedViewsStore'

export function usePinAction() {
  const route = useRoute()
  const pinnedStore = usePinnedViewsStore()
  const contextStore = useContextStore()
  const filterStore = useFilterStore()
  const notify = useNotificationStore()
  const { activePinId } = storeToRefs(pinnedStore)

  /** Infer pin type from current route (order matters: route-name checks before isDetail) */
  const pinType = computed<PinnedViewType>(() => {
    if (route.name === 'resource-topology') return 'topology'
    if (route.name === 'resource-all-resources') return 'all-resources'
    if (route.meta.isDetail) return 'detail'
    return 'list'
  })

  /** Whether the current view supports pinning */
  const isPinnable = computed(() => {
    // Must have a resourceType param
    if (!route.params.resourceType) return false
    // List view: always pinnable
    if (pinType.value === 'list') return true
    // Detail/topology: must also have a resource name
    return !!route.params.name
  })

  /** Whether the current view is already pinned (active pin) */
  const isCurrentViewPinned = computed(() => activePinId.value !== null)

  /** Disabled at the pin cap — except on the active pin, whose toggle unpins. */
  const isPinDisabled = computed(() => {
    if (isCurrentViewPinned.value) return false   // unpin always allowed
    return !pinnedStore.canPin()
  })

  /** Build display label based on pin type */
  function buildPinLabel(): string {
    if (pinType.value === 'detail') return 'Details'
    if (pinType.value === 'topology') return 'Topology'
    if (pinType.value === 'all-resources') return 'All Resources'
    // List: use resource type label from view config
    const resourceType = route.params.resourceType as string
    return getViewConfig(resourceType).label
  }

  /** Toggle pin: unpin if active, pin if not. At the cap, an informational
   *  toast instead of a silent return. */
  function togglePin(): void {
    if (activePinId.value) {
      pinnedStore.unpin(activePinId.value)
      return
    }
    if (isPinDisabled.value) {
      notify.addNotification({
        id: crypto.randomUUID(),
        type: 'info',
        title: 'Maximum pins reached',
        message: `You have reached the maximum of ${pinnedStore.maxPins} pinned views. Unpin one to add another.`,
        createdAt: Date.now(),
        dismissed: false,
      })
      return
    }
    const cluster = route.params.cluster as string
    const resourceType = route.params.resourceType as string
    if (!cluster || !resourceType) return

    const config = getViewConfig(resourceType)
    pinnedStore.pin({
      type: pinType.value,
      path: stripDrilldownParam(buildEffectivePath(route.fullPath, filterStore.text)),
      cluster,
      namespace: contextStore.namespace ?? 'All',
      label: buildPinLabel(),
      icon: config.icon ?? 'Box',
    })
  }

  const pinTooltip = computed(() => {
    if (isPinDisabled.value) return `Maximum pins reached (${pinnedStore.maxPins})`
    if (isCurrentViewPinned.value) return 'Unpin view'
    return 'Pin this view'
  })

  return {
    isPinnable,
    isCurrentViewPinned,
    isPinDisabled,
    pinType,
    pinTooltip,
    togglePin,
  }
}
