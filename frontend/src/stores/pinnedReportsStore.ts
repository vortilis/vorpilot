/**
 * pinnedReportsStore - Persists pinned report IDs for the sidebar shortcuts area.
 *
 * Stores a Set<string> of report route-name IDs (e.g. 'permissions', 'port-forwards').
 * Follows quickAccessStore.ts pattern: manual load/save, no watchers, no subscriptions.
 * Global persistence (not per-cluster) under 'vorp:pinned-reports' localStorage key.
 */
import { defineStore } from 'pinia'
import { ref, computed } from 'vue'

const STORAGE_KEY = 'vorp:pinned-reports'

export const usePinnedReportsStore = defineStore('pinnedReports', () => {
  const pinnedIds = ref<Set<string>>(new Set())

  function load(): void {
    try {
      const stored = localStorage.getItem(STORAGE_KEY)
      if (!stored) return
      const parsed = JSON.parse(stored)
      if (Array.isArray(parsed)) {
        pinnedIds.value = new Set(parsed.filter((id): id is string => typeof id === 'string'))
      }
    } catch (e) {
      console.error('[pinnedReportsStore] Failed to load:', e)
    }
  }

  function save(): void {
    try {
      localStorage.setItem(STORAGE_KEY, JSON.stringify([...pinnedIds.value]))
    } catch (e) {
      console.error('[pinnedReportsStore] Failed to save:', e)
    }
  }

  function toggle(id: string): void {
    if (pinnedIds.value.has(id)) {
      pinnedIds.value.delete(id)
    } else {
      pinnedIds.value.add(id)
    }
    // Vue reactivity does not track Set mutations natively in Vue 3.4-.
    // Re-assign to trigger reactivity.
    pinnedIds.value = new Set(pinnedIds.value)
    save()
  }

  function isPinned(id: string): boolean {
    return pinnedIds.value.has(id)
  }

  /** Ordered list for v-for rendering. Insertion order preserved. */
  const pinnedList = computed(() => [...pinnedIds.value])

  load()

  return { pinnedList, toggle, isPinned, load, save }
})
