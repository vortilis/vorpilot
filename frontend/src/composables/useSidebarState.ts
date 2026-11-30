/**
 * useSidebarState - Sidebar category expansion and active item state
 *
 * Features:
 * - Active resource highlighting based on current route
 * - Auto-expand category containing active resource
 * - Persist manually expanded categories to localStorage
 * - Support explicit user close (overrides auto-expand until route change)
 *
 * State layers:
 * - manuallyExpanded: persisted Set of category keys user explicitly opened
 * - userClosedInSession: temporary Set, reset when route changes
 * - manuallyExpandedSubGroups: persisted Set of sub-group keys (e.g., 'custom:cert-manager.io')
 * - userClosedSubGroupsInSession: temporary Set for sub-group close tracking
 *
 * Open logic: manuallyExpanded OR (hasActiveItem AND !userClosed)
 * Sub-group logic: manuallyExpandedSubGroups OR (activeSubGroup AND !userClosedSubGroup)
 */
import { ref, computed, watch, nextTick, onMounted, onUnmounted, type ComputedRef } from 'vue'
import { useRouteContext } from './useRouteContext'
import { useDiscoveryStore } from '@/stores/discoveryStore'
import type { NavCategory } from './useNavigation'

const STORAGE_KEY = 'vorp:sidebar:expandedCategories'
const SUB_GROUP_STORAGE_KEY = 'vorp:sidebar:expandedSubGroups'

export function useSidebarState(categories: ComputedRef<NavCategory[]>) {
  const { resourceType } = useRouteContext()
  const discoveryStore = useDiscoveryStore()

  // Persisted: categories manually expanded by user
  const manuallyExpanded = ref<Set<string>>(new Set())

  // Session-only: categories user explicitly closed (prevents auto-expand)
  const userClosedInSession = ref<Set<string>>(new Set())

  // Persisted: sub-groups manually expanded by user
  const manuallyExpandedSubGroups = ref<Set<string>>(new Set())

  // Session-only: sub-groups user explicitly closed (prevents auto-expand)
  const userClosedSubGroupsInSession = ref<Set<string>>(new Set())

  // Timeout ID for scroll debouncing (cleared on rapid navigation)
  let scrollTimeoutId: ReturnType<typeof setTimeout> | null = null

  /** Scroll sidebar to the active item if it's outside the visible area */
  function scrollToActiveItem(): void {
    const sidebarContent = document.querySelector(
      '[data-sidebar="content"]'
    ) as HTMLElement | null
    // Skip if sidebar is collapsed (icon mode applies overflow-hidden)
    if (!sidebarContent || sidebarContent.classList.contains('overflow-hidden')) return

    const activeEl = sidebarContent.querySelector(
      '[data-active="true"]'
    ) as HTMLElement | null
    activeEl?.scrollIntoView({ block: 'nearest', behavior: 'smooth' })
  }

  /** Schedule scroll after DOM update + Collapsible animation start */
  function scheduleScrollToActive(delayMs = 200): void {
    if (scrollTimeoutId) {
      clearTimeout(scrollTimeoutId)
    }
    scrollTimeoutId = setTimeout(() => {
      scrollTimeoutId = null
      scrollToActiveItem()
    }, delayMs)
  }

  // Active resource key from route (e.g., 'pods' or 'apps.deployments')
  const activeResourceKey = computed(() => resourceType.value)

  // Category containing active resource
  // Matches by full key (apps.deployments) OR simple name (deployments).
  // When the simple name is ambiguous (collision across API groups), only
  // the full key match is authoritative to prevent dual-highlighting.
  const activeCategoryKey = computed<string | undefined>(() => {
    if (!activeResourceKey.value) return undefined
    const searchKey = activeResourceKey.value

    // Whether the incoming key is a simple name that collides with another group
    const simpleNameIsAmbiguous = discoveryStore.hasCollision(searchKey)

    for (const cat of categories.value) {
      const found = cat.items.some(item => {
        // Full key match -- always authoritative
        if (item.key === searchKey) return true
        // Simple name match -- only when unambiguous
        if (simpleNameIsAmbiguous) return false
        return item.name === searchKey
      })
      if (found) {
        return cat.key
      }
    }
    return undefined
  })

  // Check if item matches current route
  // resourceKey is item.key (e.g., 'apps.deployments')
  // activeResourceKey could be 'apps.deployments' OR 'deployments'
  function isItemActive(resourceKey: string): boolean {
    const active = activeResourceKey.value
    if (!active) return false
    // Direct match (full key) -- always authoritative
    if (resourceKey === active) return true
    // Fallback: match by simple name only when no name collision exists.
    // If hasCollision(active) is true, the simple name is ambiguous and we
    // must NOT activate based on suffix match -- only the exact key wins.
    if (discoveryStore.hasCollision(active)) return false
    return resourceKey.endsWith(`.${active}`)
  }

  // Check if category should be open
  function isCategoryOpen(categoryKey: string): boolean {
    if (manuallyExpanded.value.has(categoryKey)) return true
    if (activeCategoryKey.value === categoryKey) {
      return !userClosedInSession.value.has(categoryKey)
    }
    return false
  }

  // Handle category open/close (called from @update:open)
  function setCategoryOpen(categoryKey: string, open: boolean): void {
    const next = new Set(manuallyExpanded.value)
    if (open) {
      next.add(categoryKey)
      userClosedInSession.value.delete(categoryKey)
    } else {
      next.delete(categoryKey)
      // Track explicit close of active category
      if (activeCategoryKey.value === categoryKey) {
        userClosedInSession.value.add(categoryKey)
      }
    }
    manuallyExpanded.value = next
    saveToStorage()
  }

  // Active sub-group key (for auto-expand of sub-group containing active CRD)
  const activeSubGroupKey = computed<string | undefined>(() => {
    const activeKey = activeResourceKey.value
    if (activeCategoryKey.value !== 'custom' || !activeKey) return undefined
    const customCat = categories.value.find(c => c.key === 'custom')
    if (!customCat) return undefined
    const item = customCat.items.find(i => {
      if (i.key === activeKey) return true
      if (discoveryStore.hasCollision(activeKey)) return false
      return i.name === activeKey
    })
    if (!item) return undefined
    return `custom:${item.group || 'core'}`
  })

  /**
   * Check if a sub-group should be open.
   * Sub-groups are collapsed by default -- only open if manually expanded
   * or containing the active resource (unless user explicitly closed it).
   *
   * @param subGroupKey - Format: "categoryKey:groupName" (e.g., "custom:events.k8s.io")
   */
  function isSubGroupOpen(subGroupKey: string): boolean {
    if (manuallyExpandedSubGroups.value.has(subGroupKey)) return true
    // Auto-expand sub-group containing active resource
    if (activeSubGroupKey.value === subGroupKey) {
      return !userClosedSubGroupsInSession.value.has(subGroupKey)
    }
    return false
  }

  /**
   * Handle sub-group open/close toggle.
   *
   * @param subGroupKey - Format: "categoryKey:groupName"
   * @param open - New open state
   */
  function setSubGroupOpen(subGroupKey: string, open: boolean): void {
    const next = new Set(manuallyExpandedSubGroups.value)
    if (open) {
      next.add(subGroupKey)
      userClosedSubGroupsInSession.value.delete(subGroupKey)
    } else {
      next.delete(subGroupKey)
      // Track explicit close of auto-expanded sub-group
      if (activeSubGroupKey.value === subGroupKey) {
        userClosedSubGroupsInSession.value.add(subGroupKey)
      }
    }
    manuallyExpandedSubGroups.value = next
    saveSubGroupsToStorage()
  }

  // Load persisted state from localStorage
  function loadFromStorage(): void {
    try {
      const stored = localStorage.getItem(STORAGE_KEY)
      if (stored) {
        const arr = JSON.parse(stored) as string[]
        manuallyExpanded.value = new Set(arr)
      }
    } catch {
      // Ignore parse errors
    }
  }

  // Save state to localStorage
  function saveToStorage(): void {
    try {
      const arr = [...manuallyExpanded.value]
      if (arr.length > 0) {
        localStorage.setItem(STORAGE_KEY, JSON.stringify(arr))
      } else {
        localStorage.removeItem(STORAGE_KEY)
      }
    } catch {
      // Ignore storage errors
    }
  }

  // Load persisted sub-group state from localStorage
  function loadSubGroupsFromStorage(): void {
    try {
      const stored = localStorage.getItem(SUB_GROUP_STORAGE_KEY)
      if (stored) {
        const arr = JSON.parse(stored) as string[]
        manuallyExpandedSubGroups.value = new Set(arr)
      }
    } catch {
      // Ignore parse errors
    }
  }

  // Save sub-group state to localStorage
  function saveSubGroupsToStorage(): void {
    try {
      const arr = [...manuallyExpandedSubGroups.value]
      if (arr.length > 0) {
        localStorage.setItem(SUB_GROUP_STORAGE_KEY, JSON.stringify(arr))
      } else {
        localStorage.removeItem(SUB_GROUP_STORAGE_KEY)
      }
    } catch {
      // Ignore storage errors
    }
  }

  // Reset userClosed on route change + scroll to active item
  watch(activeResourceKey, async (newKey) => {
    userClosedInSession.value = new Set()
    userClosedSubGroupsInSession.value = new Set()

    if (!newKey) return

    // Wait for Vue to render expanded category + active item
    await nextTick()
    scheduleScrollToActive()
  })

  onMounted(() => {
    loadFromStorage()
    loadSubGroupsFromStorage()
    // Scroll to active item on initial page load (deep link)
    if (activeResourceKey.value) {
      // Longer delay: categories need to mount from scratch
      nextTick(() => scheduleScrollToActive(300))
    }
  })

  onUnmounted(() => {
    if (scrollTimeoutId) {
      clearTimeout(scrollTimeoutId)
      scrollTimeoutId = null
    }
  })

  return {
    activeResourceKey,
    activeCategoryKey,
    isItemActive,
    isCategoryOpen,
    setCategoryOpen,
    isSubGroupOpen,
    setSubGroupOpen,
  }
}
