/**
 * createResult.ts — reading the answer to a create (ApplyManifest, mode CREATE)
 * for the create form.
 *
 * Success is only a result whose action is CREATED: a hub that predates the
 * CREATE mode applies it as Server-Side Apply and may report UPDATED or
 * UNCHANGED — the form then reports the hub as too old instead of claiming a
 * creation that changed an existing object. Validation causes go to their
 * fields by path — the metadata fields first, then the nodes of a form built
 * from the schema (stage 2); an occupied name goes to the name field;
 * everything else is a general error shown in the dialog (never a toast: the
 * notification history is kept in localStorage).
 */
import type { ApplyManifestResponse } from '@/services/adapters/types'
import { fieldForCause, type FieldErrors } from './buildManifest'
import type { CreateForm } from './fieldModel'
import type { TreeErrors } from './schemaValues'

export type CreateOutcome =
  | { ok: true }
  | { ok: false; fieldErrors: FieldErrors; schemaErrors: TreeErrors; general: string[] }

/** The schema node a cause's path belongs to, or null (no schema form, or not on screen). */
export type SchemaPathFor = (causePath: string) => string | null

export const HUB_TOO_OLD = 'The hub does not support creating resources yet; update it to use this form.'

interface Subject {
  kind: string
  name: string
  namespace: string
}

export function interpretCreateResponse(
  response: ApplyManifestResponse, form: CreateForm, subject: Subject, schemaPathFor: SchemaPathFor = () => null,
): CreateOutcome {
  const result = response.results?.[0]
  if (!result) {
    return { ok: false, fieldErrors: {}, schemaErrors: {}, general: [response.message || 'The server returned no result.'] }
  }
  if (result.status !== 'FAILED') {
    return result.action === 'CREATED' ? { ok: true } : { ok: false, fieldErrors: {}, schemaErrors: {}, general: [HUB_TOO_OLD] }
  }

  const fieldErrors: FieldErrors = {}
  const schemaErrors: TreeErrors = {}
  const general: string[] = []
  if (result.reason === 'AlreadyExists') {
    const where = subject.namespace ? ` in ${subject.namespace}` : ''
    fieldErrors.name = `${subject.kind} "${subject.name}" already exists${where}`
    return { ok: false, fieldErrors, schemaErrors, general }
  }
  for (const cause of result.fieldErrors ?? []) {
    const key = fieldForCause(form, cause.field)
    const node = key ? null : schemaPathFor(cause.field)
    if (key) {
      if (!fieldErrors[key]) fieldErrors[key] = cause.message
    } else if (node) {
      if (!schemaErrors[node]) schemaErrors[node] = cause.message
    } else {
      general.push(cause.field ? `${cause.field}: ${cause.message}` : cause.message)
    }
  }
  if (Object.keys(fieldErrors).length === 0 && Object.keys(schemaErrors).length === 0 && general.length === 0) {
    general.push(result.errorMessage || response.message || 'The server refused to create the resource.')
  }
  return { ok: false, fieldErrors, schemaErrors, general }
}
