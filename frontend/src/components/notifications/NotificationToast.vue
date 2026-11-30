/**
 * NotificationToast - Single toast notification component
 *
 * Displays a notification with:
 * - Type-based icon and border color
 * - Title and optional message
 * - Optional action button
 * - Close button and click-to-dismiss
 */
<script setup lang="ts">
import { computed } from 'vue'
import { CircleCheck, CircleX, TriangleAlert, Info, X } from 'lucide-vue-next'
import type { Notification, NotificationType } from '@/stores/notificationStore'

const props = defineProps<{
  notification: Notification
}>()

const emit = defineEmits<{
  dismiss: [id: string]
  action: [id: string]
}>()

// Icon mapping by notification type
const iconMap = {
  success: CircleCheck,
  error: CircleX,
  warning: TriangleAlert,
  info: Info,
} as const

const icon = computed(() => iconMap[props.notification.type])

// Border color class by type
const borderClass = computed(() => {
  const classes: Record<NotificationType, string> = {
    success: 'border-l-status-success',
    error: 'border-l-status-error',
    warning: 'border-l-status-warning',
    info: 'border-l-status-info',
  }
  return classes[props.notification.type]
})

// Icon color class by type
const iconClass = computed(() => {
  const classes: Record<NotificationType, string> = {
    success: 'text-status-success',
    error: 'text-status-error',
    warning: 'text-status-warning',
    info: 'text-status-info',
  }
  return classes[props.notification.type]
})

// Format time as HH:MM:SS
const formattedTime = computed(() => {
  const date = new Date(props.notification.createdAt)
  return date.toLocaleTimeString('en-GB', {
    hour: '2-digit',
    minute: '2-digit',
    second: '2-digit',
  })
})

function handleDismiss(): void {
  emit('dismiss', props.notification.id)
}

function handleAction(): void {
  if (props.notification.action) {
    props.notification.action.handler()
    emit('action', props.notification.id)
  }
}
</script>

<template>
  <div
    :class="[
      'relative flex items-start gap-3 rounded-sm border-l-4 bg-card p-3 shadow-sm',
      'cursor-pointer transition-opacity hover:opacity-90',
      'animate-in slide-in-from-right-5 duration-200',
      borderClass,
    ]"
    role="alert"
    @click="handleDismiss"
  >
    <!-- Icon -->
    <component
      :is="icon"
      :class="['h-5 w-5 shrink-0', iconClass]"
    />

    <!-- Content -->
    <div class="min-w-0 flex-1">
      <div class="flex items-center justify-between gap-2">
        <p class="text-sm font-medium text-foreground">
          {{ notification.title }}
        </p>
        <span class="shrink-0 text-xs text-muted-foreground/70">
          {{ formattedTime }}
        </span>
      </div>
      <p
        v-if="notification.message"
        class="mt-1 text-xs text-muted-foreground"
      >
        {{ notification.message }}
      </p>

      <!-- Action button -->
      <button
        v-if="notification.action"
        class="mt-2 text-xs font-medium text-primary hover:underline"
        @click.stop="handleAction"
      >
        {{ notification.action.label }}
      </button>
    </div>

    <!-- Close button -->
    <button
      class="shrink-0 rounded-xs p-0.5 text-muted-foreground hover:bg-muted hover:text-foreground"
      aria-label="Dismiss notification"
      @click.stop="handleDismiss"
    >
      <X class="h-4 w-4" />
    </button>
  </div>
</template>
