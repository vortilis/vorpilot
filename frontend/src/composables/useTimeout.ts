/**
 * useTimeout - Safe setTimeout composable with automatic cleanup
 *
 * Provides:
 * - set(): Schedule a callback with delay
 * - clear(): Cancel pending timeout
 * - Automatic cleanup on component unmount
 *
 * Prevents memory leaks from orphaned timers when components unmount
 * before setTimeout fires.
 *
 * Usage:
 *   const focusTimeout = useTimeout()
 *   focusTimeout.set(() => inputRef.value?.focus(), 100)
 *   // Automatically cleared on unmount
 */
import { onUnmounted } from 'vue'

export function useTimeout() {
  let timer: ReturnType<typeof setTimeout> | null = null

  /**
   * Clear any pending timeout
   */
  function clear(): void {
    if (timer) {
      clearTimeout(timer)
      timer = null
    }
  }

  /**
   * Schedule callback after delay
   * Cancels any previously scheduled timeout
   */
  function set(callback: () => void, delay: number): void {
    clear()
    timer = setTimeout(() => {
      timer = null
      callback()
    }, delay)
  }

  // Auto-cleanup on unmount
  onUnmounted(clear)

  return { set, clear }
}
