/**
 * useResourceTableLifecycle — Store synchronization and KeepAlive lifecycle for ResourceTable.
 *
 * Extracted from ResourceTable.vue. Handles:
 * - Filter stats sync to filterStore (with isActive guard)
 * - Focused resource sync to focusedResourceStore (debounced, with isActive guard)
 * - onDeactivated cleanup (clear both stores)
 * - onActivated restoration (restore both stores)
 * - onUnmounted backup cleanup (for non-KeepAlive and KeepAlive eviction)
 * - keyboardEnabled computed (keyboardShortcuts AND isActive)
 */

import { computed, watch, onUnmounted, onActivated, onDeactivated, type Ref, type ComputedRef } from 'vue'
import { useDebounceFn } from '@vueuse/core'
import type { ResourceRow } from '@/services/adapters/types'
import { useFilterStore } from '@/stores/filterStore'
import { useFocusedResourceStore } from '@/stores/focusedResourceStore'

// =============================================================================
// Options Interface
// =============================================================================

export interface UseResourceTableLifecycleOptions {
  isActive: Ref<boolean>
  keyboardShortcuts: Ref<boolean>
  resourceType: Ref<string>
  sortedFilteredItems: Ref<ResourceRow[]>
  totalItemCount: Ref<number>
  focusedUid: Ref<string | null>
  /** When true: skip all store writes (focusedStore, filterStore). Default: false. */
  embedded?: Ref<boolean>
}

// =============================================================================
// Return Interface
// =============================================================================

export interface UseResourceTableLifecycleReturn {
  keyboardEnabled: ComputedRef<boolean>
}

// =============================================================================
// Composable
// =============================================================================

export function useResourceTableLifecycle(options: UseResourceTableLifecycleOptions): UseResourceTableLifecycleReturn {
  const filterStore = useFilterStore()
  const focusedStore = useFocusedResourceStore()

  // ---------------------------------------------------------------------------
  // Filter Stats Sync
  // ---------------------------------------------------------------------------

  watch(
    [options.sortedFilteredItems, () => options.totalItemCount.value],
    ([sorted, total]) => {
      if (!options.isActive.value) return // ← GUARD: don't update stats while deactivated
      if (options.embedded?.value) return  // ← skip for embedded table
      filterStore.setStats(sorted.length, total)
    },
    { immediate: true }
  )

  // Backup cleanup for KeepAlive eviction and non-KeepAlive usage contexts
  // Primary cleanup happens in onDeactivated below
  onUnmounted(() => {
    if (!options.embedded?.value) {  // ← skip for embedded table
      filterStore.clearStats()
    }
  })

  // ---------------------------------------------------------------------------
  // Focused Resource Sync (QuickInfoBar)
  // ---------------------------------------------------------------------------

  // Debounce for rapid j/k navigation
  // isActive guard inside prevents stale update after onDeactivated clears the store
  const updateFocused = useDebounceFn((uid: string | null) => {
    if (!options.isActive.value) return
    if (uid) {
      const row = options.sortedFilteredItems.value.find(r => r.uid === uid)
      if (row) {
        focusedStore.setFocused(row, options.resourceType.value)
      } else {
        focusedStore.clear()
      }
    } else {
      focusedStore.clear()
    }
  }, 50)

  // Watch focusedUid AND items — update store when either changes
  // (fixes QuickInfo not updating when switching resource types)
  watch(
    [() => options.focusedUid.value, options.sortedFilteredItems],
    ([uid]) => {
      if (!options.isActive.value) return // ← GUARD: don't update store when deactivated
      if (options.embedded?.value) return  // ← skip for embedded table
      updateFocused(uid as string | null)
    },
    { immediate: true }
  )

  // Backup cleanup for KeepAlive eviction and non-KeepAlive usage contexts
  // Primary cleanup happens in onDeactivated below
  onUnmounted(() => {
    if (!options.embedded?.value) {  // ← skip for embedded table
      focusedStore.clear()
    }
  })

  // ---------------------------------------------------------------------------
  // KeepAlive Lifecycle - Store Cleanup
  // ---------------------------------------------------------------------------

  // KeepAlive hooks — skip for embedded (it never lives inside KeepAlive)
  onDeactivated(() => {
    if (options.embedded?.value) return  // ← skip for embedded table
    // Clear focused resource so QuickInfoBar doesn't show stale data from cached table
    focusedStore.clear()

    // Clear filter stats so StatusBar doesn't show stale counts
    filterStore.clearStats()
  })

  onActivated(() => {
    if (options.embedded?.value) return  // ← skip for embedded table
    // Recalculate filter stats with current data (may have updated via live stream while cached)
    filterStore.setStats(options.sortedFilteredItems.value.length, options.totalItemCount.value)

    // Restore focused resource in store (cleared by onDeactivated, watch won't re-fire)
    // Scroll position is preserved by KeepAlive + VirtualTable's onActivated dispatchEvent
    // scrollPaddingEnd handles edge cases when QuickInfoBar pushes focused row out on next key press
    updateFocused(options.focusedUid.value)
  })

  // ---------------------------------------------------------------------------
  // Keyboard Enabled
  // ---------------------------------------------------------------------------

  // Keyboard enabled = keyboardShortcuts AND isActive (always false for embedded)
  const keyboardEnabled = computed(() =>
    !options.embedded?.value &&  // ← embedded always disables keyboard
    options.keyboardShortcuts.value &&
    options.isActive.value
  )

  // ---------------------------------------------------------------------------
  // Return
  // ---------------------------------------------------------------------------

  return {
    keyboardEnabled,
  }
}
