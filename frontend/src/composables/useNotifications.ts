/**
 * useNotifications - Composable for sending notifications
 *
 * Provides convenient API for creating notifications:
 * - notify() for full control
 * - success(), error(), warning(), info() shortcuts
 *
 * Handles ID generation and timestamp.
 */
import { useNotificationStore } from '@/stores/notificationStore'
import type { NotificationType, NotificationAction } from '@/stores/notificationStore'

interface NotifyOptions {
  type: NotificationType
  title: string
  message?: string
  action?: NotificationAction
}

export function useNotifications() {
  const store = useNotificationStore()

  /**
   * Create notification with full control
   */
  function notify(options: NotifyOptions): void {
    store.addNotification({
      id: crypto.randomUUID(),
      type: options.type,
      title: options.title,
      message: options.message,
      action: options.action,
      createdAt: Date.now(),
      dismissed: false,
    })
  }

  /**
   * Success notification
   */
  function success(title: string, message?: string, action?: NotificationAction): void {
    notify({ type: 'success', title, message, action })
  }

  /**
   * Error notification
   */
  function error(title: string, message?: string, action?: NotificationAction): void {
    notify({ type: 'error', title, message, action })
  }

  /**
   * Warning notification
   */
  function warning(title: string, message?: string, action?: NotificationAction): void {
    notify({ type: 'warning', title, message, action })
  }

  /**
   * Info notification
   */
  function info(title: string, message?: string, action?: NotificationAction): void {
    notify({ type: 'info', title, message, action })
  }

  return {
    notify,
    success,
    error,
    warning,
    info,
  }
}
