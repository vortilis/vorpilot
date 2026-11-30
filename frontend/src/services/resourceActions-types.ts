/**
 * resourceActions-types.ts — Types and shared context for resource action factories.
 *
 * Contains ActionResult, ActionContext interface, and ResourceRef re-export.
 * Used by resourceActions-dialogs, resourceActions-cronjob, resourceActions-node,
 * resourceActions-workload, and the main resourceActions.ts composable.
 */
import type { ResourceRef as BottomPanelResourceRef } from '@/stores/bottomPanelStore'
import type { ResourceRef as KeyboardResourceRef } from '@/composables/keyboard/types'
import type { useActionDialogsStore } from '@/stores/actionDialogsStore'
import type { useNotificationStore } from '@/stores/notificationStore'

// Re-export ResourceRef from bottomPanelStore (used by consumers)
export type { BottomPanelResourceRef as ResourceRef }

/**
 * Resource action result
 */
export interface ActionResult {
  success: boolean
  cancelled?: boolean
  async?: boolean // For operations that continue after return (drain)
  message?: string
}

/**
 * Shared context passed to action factories.
 * Contains stores and helpers initialized in useResourceActions() setup.
 */
export interface ActionContext {
  dialogStore: ReturnType<typeof useActionDialogsStore>
  notifications: ReturnType<typeof useNotificationStore>
  toKeyboardRef: (ref: BottomPanelResourceRef) => KeyboardResourceRef
}
