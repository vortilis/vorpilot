/**
 * NotificationCenter - Container for toast notifications
 *
 * Renders visible toasts in bottom-right corner.
 * Manages auto-dismiss timers (5 seconds).
 * Uses flex-col-reverse so newest toast appears at bottom.
 */
<script setup lang="ts">
import { watch, onUnmounted } from 'vue'
import { storeToRefs } from 'pinia'
import { useNotificationStore } from '@/stores/notificationStore'
import NotificationToast from './NotificationToast.vue'

const AUTO_DISMISS_MS = 5000

const store = useNotificationStore()
const { visibleToasts } = storeToRefs(store)

// Track active timers by notification id
const timers = new Map<string, ReturnType<typeof setTimeout>>()

// Start auto-dismiss timer for a notification
function startTimer(id: string): void {
  // Clear existing timer if any
  clearTimer(id)

  const timer = setTimeout(() => {
    store.dismissNotification(id)
    timers.delete(id)
  }, AUTO_DISMISS_MS)

  timers.set(id, timer)
}

// Clear timer for a notification
function clearTimer(id: string): void {
  const timer = timers.get(id)
  if (timer) {
    clearTimeout(timer)
    timers.delete(id)
  }
}

// Watch for new toasts and start timers
watch(
  visibleToasts,
  (toasts) => {
    // Start timers for new toasts
    for (const toast of toasts) {
      if (!timers.has(toast.id)) {
        startTimer(toast.id)
      }
    }

    // Clean up timers for removed toasts
    for (const id of timers.keys()) {
      if (!toasts.some(t => t.id === id)) {
        clearTimer(id)
      }
    }
  },
  { immediate: true }
)

// Clean up all timers on unmount
onUnmounted(() => {
  for (const timer of timers.values()) {
    clearTimeout(timer)
  }
  timers.clear()
})

function handleDismiss(id: string): void {
  clearTimer(id)
  store.dismissNotification(id)
}

function handleAction(id: string): void {
  // Action was triggered, dismiss the toast
  clearTimer(id)
  store.dismissNotification(id)
}
</script>

<template>
  <div
    v-if="visibleToasts.length > 0"
    class="fixed bottom-12 right-4 z-50 flex w-80 flex-col-reverse gap-2"
    aria-live="polite"
    aria-label="Notifications"
  >
    <NotificationToast
      v-for="toast in visibleToasts"
      :key="toast.id"
      :notification="toast"
      @dismiss="handleDismiss"
      @action="handleAction"
    />
  </div>
</template>
