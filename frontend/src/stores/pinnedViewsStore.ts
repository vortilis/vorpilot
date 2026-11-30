/**
 * pinnedViewsStore.ts - Persistent pinned views for the tab bar
 *
 * Stores up to MAX_PINS pinned views with localStorage persistence.
 * Each pinned view is a full URL snapshot (path + query params) capturing
 * filter state at pin time via buildEffectivePath().
 *
 * activePinId is runtime-only state: NOT persisted, reset to null on reload.
 * Route-aware logic (watchers, effectivePath) lives in PinnedViewsBar.vue.
 *
 * Pattern: follows quickAccessStore.ts (load on init, save after each mutation).
 *
 * The cap (MAX_PINS) is the same for everyone — there are no Free/Pro pin
 * limits or licence tiers.
 *
 * The storage key is per user on an OIDC-managed
 * server (useUserScopedKey) — nothing is read or written while it is unknown,
 * and pins made meanwhile are kept when it resolves. A pin of a cluster the
 * catalog does not hold is hidden, not deleted: `effectivePins` (what the bar
 * shows, `isEmpty`, the cap) holds only visible pins, and the pin returns with
 * its cluster. Hidden pins are bounded too (at most MAX_PINS, oldest dropped).
 * The catalog check is wired by useCatalogMembership; unset, every pin shows.
 */
import { defineStore } from 'pinia'
import { ref, computed, shallowRef, watch } from 'vue'
import { useUserScopedKey } from '@/composables/useUserScopedKey'

const STORAGE_KEY = 'vorp:pinned-views'
const MAX_PINS = 20

export type PinnedViewType = 'list' | 'detail' | 'topology' | 'all-resources'

export interface PinnedView {
  id: string           // nanoid or crypto.randomUUID() - stable across reloads
  type: PinnedViewType // discriminator: list view, detail page, or topology view
  path: string         // Full path+query snapshot: '/c/prod/pods?ns=default&labelSelector=app%3Dnginx'
  cluster: string      // 'prod' (display)
  namespace: string    // 'default' or 'All' (display)
  label: string        // 'Pods' (display, from getViewConfig) / 'Details' / 'Topology'
  icon: string         // lucide icon name: 'Box' (from getViewConfig)
  pinnedAt: number     // Date.now() at pin time (display only, not for sorting)
}

export const usePinnedViewsStore = defineStore('pinnedViews', () => {
  const pinnedViews = ref<PinnedView[]>([])

  // Runtime-only: which pin is currently "live" (auto-updating with route changes).
  // null = user is not on a pinned tab's view, or on a view not matching any pin.
  const activePinId = ref<string | null>(null)

  // Per-user storage key (null = not decided yet) and the catalog check.
  const storageKey = useUserScopedKey(STORAGE_KEY)
  const catalogHolds = shallowRef<((clusterId: string) => boolean) | null>(null)
  const catalogKnownCheck = shallowRef<() => boolean>(() => true)

  /**
   * Wired by useCatalogMembership: `holds` — the catalog holds the cluster;
   * `known` — a live list arrived at least once. Until then nothing is shown,
   * but the cap counts every stored pin and none is pruned, so pinning before
   * the catalog loads cannot evict a stored pin.
   */
  function setCatalogHolds(holds: (clusterId: string) => boolean, known: () => boolean = () => true): void {
    catalogHolds.value = holds
    catalogKnownCheck.value = known
  }

  const catalogKnown = computed(() => catalogKnownCheck.value())

  function isVisible(pin: PinnedView): boolean {
    return catalogHolds.value?.(pin.cluster) ?? true
  }

  /** The pin cap — the same for everyone (no licence tiers). */
  const maxPins = MAX_PINS

  /**
   * Reactive helper — can the user create a new pin? Counts visible pins only.
   * Used by usePinAction.togglePin() to decide whether to fire the
   * cap toast.
   */
  function canPin(): boolean {
    return countedPins.value < maxPins
  }

  /** Effective pins — what the bar shows. Pins of clusters the catalog
   *  does not hold are left out (kept in storage, shown again when the cluster is). */
  const effectivePins = computed(() => pinnedViews.value.filter(isVisible))
  /** Pins the cap counts: visible ones once the catalog is known, all before. */
  const countedPins = computed(() => (catalogKnown.value ? effectivePins.value : pinnedViews.value).length)

  // --- Persistence ---

  /** Key the current pins were loaded from; null while nothing was read. */
  let loadedKey: string | null = null

  function load(): void {
    const key = storageKey.value
    if (!key) return // Undecided key — read nothing
    try {
      const stored = localStorage.getItem(key)
      // Pins made while the key was undecided belong to this page's user.
      const madeBefore = loadedKey === null ? pinnedViews.value : []
      loadedKey = key
      if (!stored) {
        if (madeBefore.length > 0) save()
        return
      }
      const parsed = JSON.parse(stored) as unknown[]
      // Validate: discard entries missing required fields
      pinnedViews.value = (Array.isArray(parsed) ? parsed : []).filter(
        (item): item is PinnedView =>
          typeof item === 'object' &&
          item !== null &&
          typeof (item as PinnedView).id === 'string' &&
          typeof (item as PinnedView).path === 'string' &&
          typeof (item as PinnedView).cluster === 'string' &&
          typeof (item as PinnedView).namespace === 'string' &&
          typeof (item as PinnedView).label === 'string' &&
          typeof (item as PinnedView).icon === 'string',
      )
      // Backfill pinnedAt for entries saved before this field existed
      // Backfill type for entries saved before type field existed (default: 'list')
      for (const item of pinnedViews.value) {
        if (typeof item.pinnedAt !== 'number') item.pinnedAt = 0
        if (!item.type) (item as PinnedView).type = 'list'
      }
      if (madeBefore.length > 0) {
        const storedPaths = new Set(pinnedViews.value.map(p => p.path))
        pinnedViews.value = [...pinnedViews.value, ...madeBefore.filter(p => !storedPaths.has(p.path))]
        save()
      }
    } catch (e) {
      console.error('[pinnedViewsStore] Failed to load:', e)
    }
  }

  function save(): void {
    const key = storageKey.value
    if (!key) return // Undecided key — write nothing
    try {
      localStorage.setItem(key, JSON.stringify(pinnedViews.value))
    } catch (e) {
      console.error('[pinnedViewsStore] Failed to save:', e)
    }
  }

  /** Hidden pins are kept, but no more than MAX_PINS of them (oldest go). */
  function pruneHidden(): void {
    if (!catalogKnown.value) return // before the first list every pin looks hidden
    const hidden = pinnedViews.value.filter(p => !isVisible(p))
    if (hidden.length <= MAX_PINS) return
    const drop = new Set(
      [...hidden].sort((a, b) => a.pinnedAt - b.pinnedAt).slice(0, hidden.length - MAX_PINS).map(p => p.id),
    )
    pinnedViews.value = pinnedViews.value.filter(p => !drop.has(p.id))
  }

  // --- Actions ---

  /**
   * Pin a view. Caller supplies the full PinnedView data (including effectivePath).
   * Returns the newly created pin or null when over the cap.
   * Sets activePinId to the new pin id.
   *
   * `usePinAction.togglePin()` checks `canPin()` first and surfaces the cap
   * toast, so on UI paths this is a sanity check; direct store calls get a
   * silent null.
   */
  function pin(view: Omit<PinnedView, 'id' | 'pinnedAt'>): PinnedView | null {
    // Visible pins only.
    if (countedPins.value >= maxPins) return null

    const newPin: PinnedView = {
      ...view,
      id: crypto.randomUUID(),
      pinnedAt: Date.now(),
    }
    pinnedViews.value.push(newPin)
    pruneHidden()
    activePinId.value = newPin.id
    save()
    return newPin
  }

  /**
   * Remove pin by id.
   * If removed pin was active, activePinId is cleared.
   */
  function unpin(id: string): void {
    const idx = pinnedViews.value.findIndex(p => p.id === id)
    if (idx === -1) return
    pinnedViews.value.splice(idx, 1)
    if (activePinId.value === id) {
      activePinId.value = null
    }
    save()
  }

  /**
   * Update path and namespace of the active (live) pin.
   * Called by PinnedViewsBar watcher as filters/namespace change.
   * No-op if activePinId is null or pin not found.
   */
  function updateActivePin(effectivePath: string, namespace: string): void {
    if (!activePinId.value) return
    const activePin = pinnedViews.value.find(p => p.id === activePinId.value)
    if (!activePin) return
    const changed = activePin.path !== effectivePath || activePin.namespace !== namespace
    if (!changed) return
    activePin.path = effectivePath
    activePin.namespace = namespace
    save()
  }

  /**
   * Reorder pins (e.g., after drag & drop).
   * Caller supplies new ordered array — possibly only the visible pins: hidden
   * ones it does not list keep their order after it instead of being lost.
   */
  function reorderPins(newOrder: PinnedView[]): void {
    const listed = new Set(newOrder.map(p => p.id))
    pinnedViews.value = [...newOrder, ...pinnedViews.value.filter(p => !listed.has(p.id))]
    save()
  }

  /**
   * Set activePinId explicitly (called by PinnedViewsBar on tab click).
   */
  function setActivePinId(id: string | null): void {
    activePinId.value = id
  }

  // --- Getters ---

  // Emptiness and the cap count visible pins only.
  const isEmpty = computed(() => effectivePins.value.length === 0)
  const isFull = computed(() => countedPins.value >= maxPins)

  // Initialize: load once the key is decided; a later key (another user's,
  // which D turns into a page reload anyway) starts from that user's pins.
  // A key that comes back after being undecided (session reset) merges what
  // was pinned meanwhile instead of overwriting it.
  watch(storageKey, (key, previous) => {
    if (!key) return
    if (previous && previous !== key) {
      pinnedViews.value = []
      activePinId.value = null
    }
    loadedKey = null
    load()
  }, { immediate: true })

  return {
    pinnedViews,
    activePinId,
    isEmpty,
    isFull,
    effectivePins,
    canPin,
    setCatalogHolds,
    maxPins,
    pin,
    unpin,
    updateActivePin,
    reorderPins,
    setActivePinId,
    load,
    save,
  }
})
