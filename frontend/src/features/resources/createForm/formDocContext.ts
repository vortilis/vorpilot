/**
 * formDocContext.ts — what a create page gives the field components it
 * draws: the form's state (formDoc.ts) and, when the kind's schema is loaded,
 * the schema the "Other fields" are drawn from. Provided once by the owner of
 * the state, injected by every field, so a field edits the one object.
 */
import type { InjectionKey } from 'vue'
import type { FormDoc } from './formDoc'
import type { SchemaSource } from './schemaModel'

export interface FormDocContext {
  doc: FormDoc
  /** The kind's schema, once loaded; null without one. */
  source: () => SchemaSource | null
}

export const FORM_DOC: InjectionKey<FormDocContext> = Symbol('formDoc')

/** One option of a choice field; value "" means "not set". */
export interface ChoiceOption {
  value: string
  label: string
}
