/**
 * Help Modal Store
 *
 * Controls visibility of the keyboard shortcuts help modal.
 * Opened by F1 key via useGlobalKeyboard.
 */

import { defineStore } from 'pinia'
import { ref } from 'vue'

export const useHelpModalStore = defineStore('helpModal', () => {
  // State
  const isOpen = ref(false)

  // Actions
  function open(): void {
    isOpen.value = true
  }

  function close(): void {
    isOpen.value = false
  }

  function toggle(): void {
    isOpen.value = !isOpen.value
  }

  return {
    // State
    isOpen,

    // Actions
    open,
    close,
    toggle,
  }
})
