/**
 * useSectionCopy - Global per-value copy state manager
 *
 * Provides:
 * - copyValue(key, value): Copy value to clipboard and show feedback
 * - isCopied(key): Check if specific key is currently showing feedback
 * - Single global timer (replaces per-key timers)
 * - Automatic cleanup on component unmount
 *
 * Usage:
 *   const { copyValue, isCopied } = useSectionCopy()
 *   await copyValue('uid', props.uid)
 *   // Shows feedback for 2000ms, automatically cleared on unmount
 */
import { ref, onUnmounted } from 'vue'
import { copyToClipboard } from '@/utils/clipboard'

const FEEDBACK_DURATION = 2000

export function useSectionCopy() {
  const copiedKey = ref<string | null>(null)
  let timer: ReturnType<typeof setTimeout> | null = null

  /**
   * Clear any pending timer
   */
  function clearTimer(): void {
    if (timer) {
      clearTimeout(timer)
      timer = null
    }
  }

  /**
   * Copy value to clipboard and show feedback for specific key
   */
  async function copyValue(key: string, value: string): Promise<void> {
    const success = await copyToClipboard(value)
    if (success) {
      clearTimer()
      copiedKey.value = key
      timer = setTimeout(() => {
        copiedKey.value = null
        timer = null
      }, FEEDBACK_DURATION)
    }
  }

  /**
   * Check if specific key is currently showing copied feedback
   */
  function isCopied(key: string): boolean {
    return copiedKey.value === key
  }

  // Auto-cleanup on unmount
  onUnmounted(() => {
    clearTimer()
    copiedKey.value = null
  })

  return { copyValue, isCopied }
}
