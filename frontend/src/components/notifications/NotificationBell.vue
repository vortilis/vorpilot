/**
 * NotificationBell - Bell icon with badge for StatusBar
 *
 * Features:
 * - Bell icon with notification count badge
 * - Click toggles NotificationHistory dropdown
 * - Dropdown opens upward (positioned above StatusBar)
 * - Closes on click outside
 */
<script setup lang="ts">
import { ref } from 'vue'
import { storeToRefs } from 'pinia'
import { onClickOutside } from '@vueuse/core'
import { Bell } from 'lucide-vue-next'
import { useNotificationStore } from '@/stores/notificationStore'
import NotificationHistory from './NotificationHistory.vue'

const store = useNotificationStore()
const { notifications, activeCount } = storeToRefs(store)

const isOpen = ref(false)
const containerRef = ref<HTMLElement | null>(null)

// Close dropdown when clicking outside
onClickOutside(containerRef, () => {
  isOpen.value = false
})

function toggle(): void {
  isOpen.value = !isOpen.value
}

function handleRemove(id: string): void {
  store.removeNotification(id)
}

function handleClearAll(): void {
  store.clearAll()
  isOpen.value = false
}
</script>

<template>
  <div
    ref="containerRef"
    class="relative"
  >
    <!-- Bell button -->
    <button
      class="relative flex items-center justify-center rounded-xs p-1 text-muted-foreground hover:bg-muted hover:text-foreground"
      aria-label="Notifications"
      :aria-expanded="isOpen"
      @click="toggle"
    >
      <Bell class="h-4 w-4" />

      <!-- Badge -->
      <span
        v-if="activeCount > 0"
        class="absolute -right-0.5 -top-0.5 flex h-3.5 min-w-3.5 items-center justify-center rounded-full bg-status-error px-1 text-[10px] font-medium text-white"
      >
        {{ activeCount > 99 ? '99+' : activeCount }}
      </span>
    </button>

    <!-- Dropdown (opens upward) -->
    <Transition
      enter-active-class="transition duration-100 ease-out"
      enter-from-class="opacity-0 translate-y-1"
      enter-to-class="opacity-100 translate-y-0"
      leave-active-class="transition duration-75 ease-in"
      leave-from-class="opacity-100 translate-y-0"
      leave-to-class="opacity-0 translate-y-1"
    >
      <div
        v-if="isOpen"
        class="absolute bottom-full right-0 mb-2"
      >
        <NotificationHistory
          :notifications="notifications"
          @remove="handleRemove"
          @clear-all="handleClearAll"
        />
      </div>
    </Transition>
  </div>
</template>
