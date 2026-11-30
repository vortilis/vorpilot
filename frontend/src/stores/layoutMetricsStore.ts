/**
 * layoutMetricsStore - Tracks pixel heights of layout overlay elements
 *
 * Used by VirtualTable to set scrollPaddingEnd so that keyboard-navigated
 * rows are not hidden behind QuickInfoBar or other bottom overlays.
 *
 * Each overlay component reports its rendered height via ResizeObserver.
 * Consumers read bottomOverlayHeight to adjust scroll padding.
 */
import { defineStore } from 'pinia'
import { ref, computed } from 'vue'

export const useLayoutMetricsStore = defineStore('layoutMetrics', () => {
  /** QuickInfoBar rendered height in pixels (0 when hidden) */
  const quickInfoBarHeight = ref(0)

  /** Total height of elements below the table that occlude content */
  const bottomOverlayHeight = computed(() => quickInfoBarHeight.value)

  function setQuickInfoBarHeight(height: number): void {
    quickInfoBarHeight.value = height
  }

  return {
    quickInfoBarHeight,
    bottomOverlayHeight,
    setQuickInfoBarHeight,
  }
})
