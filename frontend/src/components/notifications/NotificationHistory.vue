/**
 * NotificationHistory - Dropdown showing notification history
 *
 * Features:
 * - Full notification history (newest first)
 * - Individual delete buttons
 * - Clear all button
 * - Empty state
 * - Max height with scroll
 */
<script setup lang="ts">
import { computed } from 'vue'
import { CircleCheck, CircleX, TriangleAlert, Info, Trash2 } from 'lucide-vue-next'
import type { Notification, NotificationType } from '@/stores/notificationStore'

const props = defineProps<{
  notifications: Notification[]
}>()

const emit = defineEmits<{
  remove: [id: string]
  clearAll: []
}>()

// Sort by newest first
const sortedNotifications = computed(() =>
  [...props.notifications].sort((a, b) => b.createdAt - a.createdAt)
)

// Icon mapping by notification type
const iconMap = {
  success: CircleCheck,
  error: CircleX,
  warning: TriangleAlert,
  info: Info,
} as const

function getIcon(type: NotificationType) {
  return iconMap[type]
}

// Icon color class by type
function getIconClass(type: NotificationType): string {
  const classes: Record<NotificationType, string> = {
    success: 'text-status-success',
    error: 'text-status-error',
    warning: 'text-status-warning',
    info: 'text-status-info',
  }
  return classes[type]
}

// Format time as HH:MM:SS or date if older than today
function formatTime(timestamp: number): string {
  const date = new Date(timestamp)
  const today = new Date()
  const isToday = date.toDateString() === today.toDateString()

  if (isToday) {
    return date.toLocaleTimeString('en-GB', {
      hour: '2-digit',
      minute: '2-digit',
      second: '2-digit',
    })
  }

  return date.toLocaleDateString('en-US', {
    day: 'numeric',
    month: 'short',
    hour: '2-digit',
    minute: '2-digit',
    hourCycle: 'h23',
  })
}
</script>

<template>
  <div class="w-80 rounded-sm border border-border bg-card shadow-lg">
    <!-- Header -->
    <div class="flex items-center justify-between border-b border-border px-3 py-2">
      <span class="text-sm font-medium text-foreground">Notifications</span>
      <button
        v-if="notifications.length > 0"
        class="text-xs text-muted-foreground hover:text-foreground"
        @click="emit('clearAll')"
      >
        Clear all
      </button>
    </div>

    <!-- List -->
    <div class="max-h-80 overflow-y-auto">
      <!-- Empty state -->
      <div
        v-if="notifications.length === 0"
        class="px-3 py-8 text-center text-sm text-muted-foreground"
      >
        No notifications
      </div>

      <!-- Notification items -->
      <div
        v-for="notification in sortedNotifications"
        :key="notification.id"
        class="flex items-start gap-2 border-b border-border/50 px-3 py-2 last:border-b-0 hover:bg-muted/50"
      >
        <!-- Icon -->
        <component
          :is="getIcon(notification.type)"
          :class="['mt-0.5 h-4 w-4 shrink-0', getIconClass(notification.type)]"
        />

        <!-- Content -->
        <div class="min-w-0 flex-1">
          <p class="text-sm text-foreground">
            {{ notification.title }}
          </p>
          <p
            v-if="notification.message"
            class="text-xs text-muted-foreground"
          >
            {{ notification.message }}
          </p>
          <p class="mt-1 text-xs text-muted-foreground/70">
            {{ formatTime(notification.createdAt) }}
          </p>
        </div>

        <!-- Delete button -->
        <button
          class="shrink-0 rounded-xs p-1 text-muted-foreground hover:bg-muted hover:text-foreground"
          aria-label="Remove notification"
          @click="emit('remove', notification.id)"
        >
          <Trash2 class="h-3.5 w-3.5" />
        </button>
      </div>
    </div>
  </div>
</template>
