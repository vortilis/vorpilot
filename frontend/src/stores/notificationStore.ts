/**
 * Notification Store (Pinia)
 *
 * Manages toast notifications with history and localStorage persistence.
 * - Notifications have types: success, error, warning, info
 * - Auto-dismiss after 5 seconds (managed by NotificationCenter)
 * - History persisted to localStorage (excluding action handlers)
 *
 * The history names clusters and actions, so on an
 * OIDC-managed server it is kept per user (useUserScopedKey). Until the key is
 * decided the history lives in memory only; once it is, that user's stored
 * history is loaded and this page's notifications are added to it.
 */
import { defineStore } from 'pinia'
import { ref, computed, watch } from 'vue'
import { useUserScopedKey } from '@/composables/useUserScopedKey'

// Notification types
export type NotificationType = 'success' | 'error' | 'warning' | 'info'

export interface NotificationAction {
  label: string
  handler: () => void
}

export interface Notification {
  id: string
  type: NotificationType
  title: string
  message?: string
  action?: NotificationAction
  createdAt: number
  dismissed: boolean
}

// Persisted notification (without action handler - closures can't be serialized)
type PersistedNotification = Omit<Notification, 'action'>

// Storage constants
const STORAGE_KEY = 'vorp-notifications'
const MAX_NOTIFICATIONS = 100
const MAX_AGE_MS = 24 * 60 * 60 * 1000 // 24 hours

function loadFromStorage(key: string): PersistedNotification[] {
  try {
    const raw = localStorage.getItem(key)
    if (!raw) return []

    const data = JSON.parse(raw) as PersistedNotification[]
    const now = Date.now()

    // Filter old notifications and limit count
    return data
      .filter(n => now - n.createdAt < MAX_AGE_MS)
      .slice(-MAX_NOTIFICATIONS)
  } catch {
    return []
  }
}

function saveToStorage(key: string | null, notifications: Notification[]): void {
  if (!key) return // Undecided key — memory only
  try {
    // Exclude action handlers (closures can't be serialized)
    const data: PersistedNotification[] = notifications.map(
      ({ action: _action, ...rest }) => rest
    )
    localStorage.setItem(key, JSON.stringify(data))
  } catch {
    // Ignore storage errors
  }
}

export const useNotificationStore = defineStore('notifications', () => {
  const storageKey = useUserScopedKey(STORAGE_KEY)
  const notifications = ref<Notification[]>([])

  function persist(): void {
    saveToStorage(storageKey.value, notifications.value)
  }

  // Load the stored history once the key is decided (at once on Desktop and CE)
  // and add this page's notifications to it.
  watch(storageKey, (key, previous) => {
    if (!key) return
    const page = previous ? [] : notifications.value
    const stored = loadFromStorage(key)
    const storedIds = new Set(stored.map(n => n.id))
    notifications.value = [...stored, ...page.filter(n => !storedIds.has(n.id))].slice(-MAX_NOTIFICATIONS)
    if (page.length > 0) persist()
  }, { immediate: true })

  // Visible toasts: last 3 non-dismissed notifications
  const visibleToasts = computed(() =>
    notifications.value.filter(n => !n.dismissed).slice(-3)
  )

  // Count of non-dismissed notifications (for badge)
  const activeCount = computed(() =>
    notifications.value.filter(n => !n.dismissed).length
  )

  // Add notification to history
  function addNotification(notification: Notification): void {
    notifications.value.push(notification)

    // Trim to max notifications
    if (notifications.value.length > MAX_NOTIFICATIONS) {
      notifications.value = notifications.value.slice(-MAX_NOTIFICATIONS)
    }

    persist()
  }

  // Dismiss notification (hide from toasts, keep in history)
  function dismissNotification(id: string): void {
    const notification = notifications.value.find(n => n.id === id)
    if (notification) {
      notification.dismissed = true
      persist()
    }
  }

  // Remove notification from history completely
  function removeNotification(id: string): void {
    notifications.value = notifications.value.filter(n => n.id !== id)
    persist()
  }

  // Clear all notifications
  function clearAll(): void {
    notifications.value = []
    persist()
  }

  return {
    // State
    notifications,

    // Getters
    visibleToasts,
    activeCount,

    // Actions
    addNotification,
    dismissNotification,
    removeNotification,
    clearAll,
  }
})
