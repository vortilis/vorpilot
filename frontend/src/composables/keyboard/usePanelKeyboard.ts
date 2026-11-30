/**
 * Panel Keyboard Layer
 *
 * Handles bottom panel keyboard shortcuts (Priority 40):
 * - Escape → Close panel (when not in input)
 * - Ctrl+Tab → Next tab
 * - Ctrl+Shift+Tab → Previous tab
 * - Ctrl+W → Close current tab
 *
 * Layer is enabled only when panel is expanded.
 */

import { computed, type MaybeRefOrGetter } from 'vue'
import { storeToRefs } from 'pinia'
import { useKeyboardLayer } from './useKeyboardLayer'
import { useBottomPanelStore } from '@/stores/bottomPanelStore'

// Double-tap detection for Escape
const DOUBLE_TAP_THRESHOLD = 300 // ms
let lastPanelEscapeTime = 0
let lastPanelEscapeTabId: string | null = null // For auto-reset on tab change

export interface UsePanelKeyboardOptions {
  /** Override enabled state (default: auto based on panel state) */
  enabled?: MaybeRefOrGetter<boolean>
}

/**
 * Register panel keyboard layer.
 * Call in BottomPanel component.
 */
export function usePanelKeyboard(options: UsePanelKeyboardOptions = {}) {
  const panelStore = useBottomPanelStore()
  const { isExpanded, hasAnyTabs, activeTab } = storeToRefs(panelStore)

  // Auto-enable when panel is expanded and has tabs
  const enabled: MaybeRefOrGetter<boolean> = options.enabled ?? computed(() => isExpanded.value && hasAnyTabs.value)

  useKeyboardLayer({
    id: 'panel',
    enabled,
    handlers: {
      /**
       * Escape - Close panel with double-tap
       * First Escape passes through to terminal/vim, second closes panel.
       * Skip if YAML tab is in edit mode (let YamlEditor handle ESC for discard dialog)
       */
      'panel.close': () => {
        // Don't close panel if active tab is YAML in edit mode
        // Let YamlEditor handle ESC instead (shows discard confirmation)
        if (activeTab.value?.type === 'yaml' && activeTab.value?.yamlMode === 'edit') {
          return false // Let event bubble to YamlEditor layer
        }

        const now = Date.now()
        const currentTabId = activeTab.value?.id ?? null

        // Auto-reset if tab changed since last Escape
        if (lastPanelEscapeTabId !== currentTabId) {
          lastPanelEscapeTime = 0
        }

        if (now - lastPanelEscapeTime < DOUBLE_TAP_THRESHOLD && lastPanelEscapeTime > 0) {
          // Double-tap: close panel
          lastPanelEscapeTime = 0
          lastPanelEscapeTabId = null
          panelStore.collapse()
          return true
        }

        // First Escape: pass through for vim/terminal
        lastPanelEscapeTime = now
        lastPanelEscapeTabId = currentTabId
        return false
      },

      /**
       * Ctrl+Tab - Next tab
       */
      'panel.nextTab': () => {
        panelStore.nextTab()
        return true
      },

      /**
       * Ctrl+Shift+Tab - Previous tab
       */
      'panel.prevTab': () => {
        panelStore.prevTab()
        return true
      },

      /**
       * Ctrl+W - Close current tab
       */
      'panel.closeTab': () => {
        panelStore.closeActiveTab()
        return true
      },
    },
  })
}
