/**
 * QuickAccessStore - Manages favorite resource types
 *
 * Features:
 * - 9 slots for favorite resources (hotkeys 1-9)
 * - Sparse slots (not all slots must be filled)
 * - Global storage in localStorage (not per-cluster)
 * - Stores name + key (routing) + GVR (tooltip)
 *
 * Usage:
 *   const store = useQuickAccessStore()
 *   store.add('pods', 'pods', 'core/v1/pods')
 *   store.add('deployments', 'apps.deployments', 'apps/v1/deployments')
 *   store.getBySlot(1) // => { slot: 1, name: 'pods', key: 'pods', gvr: 'core/v1/pods' }
 */

import { defineStore } from 'pinia'
import { ref, computed } from 'vue'

const STORAGE_KEY = 'vorp:quick-access'
const DISPLAY_MODE_KEY = 'vorp:quick-access-mode'

export type QuickAccessDisplayMode = 'full' | 'grid' | 'badges' | 'hidden'

export const DISPLAY_MODES: QuickAccessDisplayMode[] = ['full', 'grid', 'badges', 'hidden']

export interface QuickAccessItem {
  slot: number // 1-9
  name: string // "pods", "deployments" (display name)
  key: string // "pods", "apps.deployments" (routing key)
  gvr: string // "core/v1/pods", "apps/v1/deployments" (tooltip)
}

export const useQuickAccessStore = defineStore('quickAccess', () => {
  // Favorites array (max 9 items)
  const favorites = ref<QuickAccessItem[]>([])

  // Display mode: full (draggable list) | grid (3x3) | badges (numbered row)
  const displayMode = ref<QuickAccessDisplayMode>(loadDisplayMode())

  function loadDisplayMode(): QuickAccessDisplayMode {
    try {
      const stored = localStorage.getItem(DISPLAY_MODE_KEY)
      if (stored && DISPLAY_MODES.includes(stored as QuickAccessDisplayMode)) {
        return stored as QuickAccessDisplayMode
      }
    } catch (e) {
      console.error('[QuickAccessStore] Failed to load display mode:', e)
    }
    return 'full'
  }

  function saveDisplayMode(): void {
    try {
      localStorage.setItem(DISPLAY_MODE_KEY, displayMode.value)
    } catch (e) {
      console.error('[QuickAccessStore] Failed to save display mode:', e)
    }
  }

  /** Cycle display mode: full -> grid -> badges -> hidden -> full (follows themeStore.cycleTheme pattern) */
  function cycleDisplayMode(): void {
    const currentIndex = DISPLAY_MODES.indexOf(displayMode.value)
    const nextIndex = (currentIndex + 1) % DISPLAY_MODES.length
    displayMode.value = DISPLAY_MODES[nextIndex]
    saveDisplayMode()
  }

  // Load from localStorage on init.
  //
  // First-run seeding: when STORAGE_KEY is absent (first run, fresh install),
  // seed the 3 default presets (pods, deployments, services) so the empty
  // state shows useful Quick Access entries out of the box.
  //
  // CRITICAL distinction: key absent (`null`) → first run → seed.
  //                       key present as '[]' → user cleared → respect, do not re-seed.
  function load(): void {
    try {
      const stored = localStorage.getItem(STORAGE_KEY)
      if (stored === null) {
        seedDefaults()
        return
      }
      favorites.value = JSON.parse(stored)
    } catch (e) {
      console.error('[QuickAccessStore] Failed to load:', e)
    }
  }

  // Seed the default presets on first run (pods, deployments, services).
  // Persists immediately so the next load() sees a non-null key
  // (key === '[]' iff user later clears all favorites).
  function seedDefaults(): void {
    favorites.value = [
      { slot: 1, name: 'pods', key: 'core.pods', gvr: 'core/v1/pods' },
      { slot: 2, name: 'deployments', key: 'apps.deployments', gvr: 'apps/v1/deployments' },
      { slot: 3, name: 'services', key: 'core.services', gvr: 'core/v1/services' },
    ]
    save()
  }

  // Save to localStorage
  function save(): void {
    try {
      localStorage.setItem(STORAGE_KEY, JSON.stringify(favorites.value))
    } catch (e) {
      console.error('[QuickAccessStore] Failed to save:', e)
    }
  }

  // Get item by slot number (1-9)
  function getBySlot(slot: number): QuickAccessItem | undefined {
    return favorites.value.find((f) => f.slot === slot)
  }

  // Get item by resource name
  function getByName(name: string): QuickAccessItem | undefined {
    return favorites.value.find((f) => f.name === name)
  }

  // Check if resource is favorited
  function isFavorite(name: string): boolean {
    return favorites.value.some((f) => f.name === name)
  }

  // Find first available slot (1-9)
  function findNextSlot(): number | null {
    const usedSlots = new Set(favorites.value.map((f) => f.slot))
    for (let i = 1; i <= 9; i++) {
      if (!usedSlots.has(i)) return i
    }
    return null // All slots used
  }

  /**
   * Internal slot-write helper — places an item into the favorites array at
   * the requested slot. Used by both `add()` and `moveToSlot()`.
   */
  function _writeSlot(name: string, key: string, gvr: string, slot: number): void {
    remove(slot)
    favorites.value.push({ slot, name, key, gvr })
    favorites.value.sort((a, b) => a.slot - b.slot)
    save()
  }

  // Add to favorites (auto-assigns slot if not specified).
  function add(name: string, key: string, gvr: string, slot?: number): boolean {
    if (isFavorite(name)) return false

    const targetSlot = slot ?? findNextSlot()
    if (targetSlot === null) return false // No slots available

    _writeSlot(name, key, gvr, targetSlot)
    return true
  }

  // Remove by slot number
  function remove(slot: number): void {
    const index = favorites.value.findIndex((f) => f.slot === slot)
    if (index !== -1) {
      favorites.value.splice(index, 1)
      save()
    }
  }

  // Remove by resource name
  function removeByName(name: string): void {
    const index = favorites.value.findIndex((f) => f.name === name)
    if (index !== -1) {
      favorites.value.splice(index, 1)
      save()
    }
  }

  // Move item to new slot (for drag & drop).
  function moveToSlot(name: string, newSlot: number): void {
    const item = getByName(name)
    if (!item) return
    removeByName(name)
    _writeSlot(name, item.key, item.gvr, newSlot)
  }

  // Reorder items (for drag & drop within list).
  //
  // Items the caller did not list are kept, not dropped: the reordered list
  // defines the order/slot of what it names, and the rest keep their relative
  // order with fresh slots after it — writing back only a subset never loses data.
  function reorder(items: QuickAccessItem[]): void {
    const visibleNames = new Set(items.map(i => i.name))
    const hiddenItems = favorites.value.filter(f => !visibleNames.has(f.name))
    const hiddenSorted = [...hiddenItems].sort((a, b) => a.slot - b.slot)
    const merged: QuickAccessItem[] = [
      ...items,
      ...hiddenSorted.map((h, idx) => ({ ...h, slot: items.length + 1 + idx })),
    ]
    favorites.value = merged
    save()
  }

  // Computed: sorted favorites
  const sortedFavorites = computed(() => {
    return [...favorites.value].sort((a, b) => a.slot - b.slot)
  })

  /** Can the user add a new favorite? (all nine slots are open to everyone) */
  function canAddSlot(): boolean {
    return findNextSlot() !== null
  }

  // Initialize on store creation
  load()

  return {
    favorites,
    sortedFavorites,
    displayMode,
    canAddSlot,

    // Getters
    getBySlot,
    getByName,
    isFavorite,
    findNextSlot,

    // Actions
    add,
    remove,
    removeByName,
    moveToSlot,
    reorder,
    cycleDisplayMode,
    load,
    save,
  }
})
