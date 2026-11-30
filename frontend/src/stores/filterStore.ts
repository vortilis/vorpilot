/**
 * FilterStore - Global filter state for resource list views
 *
 * Provides filter text that views can use to filter their data.
 * Filter is active only on list views (controlled by router hooks).
 * Also tracks filter statistics for StatusBar display.
 *
 * Carry suppression: disableCarry() / consumeCarryDisabled() — one-shot flag
 * used by PinnedViewsBar tab click to prevent filter carry in beforeEach.
 */
import { defineStore } from 'pinia'
import { ref, computed } from 'vue'

export const useFilterStore = defineStore('filter', () => {
  // Filter text (user input)
  const text = ref('')

  // Whether filter is active (on list views only)
  const isActive = ref(false)

  // One-shot flag: suppresses filter carry in beforeEach for pinned tab navigation.
  // Set by PinnedViewsBar.handleTabClick, consumed by router beforeEach.
  const _carryDisabled = ref(false)

  // Filter statistics for StatusBar
  const filteredCount = ref<number | null>(null)
  const totalCount = ref<number | null>(null)

  // Computed: has filter text
  const hasFilter = computed(() => text.value.trim().length > 0)

  // Computed: is data filtered (either by text or showing subset)
  const isFiltered = computed(() => {
    if (filteredCount.value === null || totalCount.value === null) return false
    return filteredCount.value !== totalCount.value
  })

  /**
   * Set filter text
   */
  function setText(value: string): void {
    text.value = value
  }

  /**
   * Clear filter text
   */
  function clear(): void {
    text.value = ''
  }

  /**
   * Set active state (called by router hooks)
   * Filter is active only on list views
   * Note: Does NOT clear filter text - use clear() explicitly
   */
  function setActive(value: boolean): void {
    isActive.value = value
    // Only clear stats, NOT filter text
    if (!value) {
      clearStats()
    }
  }

  /**
   * Set filter statistics (called by ResourceTable)
   */
  function setStats(filtered: number, total: number): void {
    filteredCount.value = filtered
    totalCount.value = total
  }

  /**
   * Clear filter statistics
   */
  function clearStats(): void {
    filteredCount.value = null
    totalCount.value = null
  }

  /**
   * Suppress filter carry for the next navigation.
   * Used by PinnedViewsBar tab click to prevent current filter
   * from being carried to the target pinned view.
   * One-shot: consumed by router beforeEach via consumeCarryDisabled().
   */
  function disableCarry(): void {
    _carryDisabled.value = true
  }

  /**
   * Check and consume the carry-disabled flag (one-shot).
   * Returns true if carry should be skipped for this navigation.
   */
  function consumeCarryDisabled(): boolean {
    if (!_carryDisabled.value) return false
    _carryDisabled.value = false
    return true
  }

  return {
    // State
    text,
    isActive,
    filteredCount,
    totalCount,

    // Computed
    hasFilter,
    isFiltered,

    // Actions
    setText,
    clear,
    setActive,
    setStats,
    clearStats,
    disableCarry,
    consumeCarryDisabled,
  }
})
