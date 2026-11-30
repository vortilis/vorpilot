/**
 * dialogContext.ts — what opens the create dialog: its custom-dialog
 * id and context. Kept apart from the form code so the table and the dialog
 * host import only this, and the form loads with the dialog.
 */
import type { FormTarget } from './fieldModel'

/** The custom-dialog id the create dialog is opened under (actionDialogsStore). */
export const CREATE_RESOURCE_DIALOG = 'action.createResource'

/** The table's kind as the create form needs it, with its plural for the access review. */
export interface CreateTarget extends FormTarget {
  resource: string
}

export interface CreateResourceContext {
  clusterId: string
  target: CreateTarget
  /** The table filter's namespace; null = all namespaces. */
  namespace: string | null
}
