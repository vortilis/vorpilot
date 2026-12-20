/**
 * createResult.ts — reading the answer to a create (ApplyManifest, mode CREATE)
 * for the create form.
 *
 * Success is only a result whose action is CREATED: a hub that predates the
 * CREATE mode applies it as Server-Side Apply and may report UPDATED or
 * UNCHANGED — the form then reports the hub as too old instead of claiming a
 * creation that changed an existing object. Validation causes go to the field
 * whose path covers them (readCreateAnswer: the form's route). An occupied
 * name goes to the name field; everything else is a general error shown in
 * the form (never a toast: the notification history is kept in localStorage).
 */
import type { ApplyManifestResponse } from '@/services/adapters/types'

export const HUB_TOO_OLD = 'The hub does not support creating resources yet; update it to use this form.'

interface Subject {
  kind: string
  name: string
  namespace: string
}

export type Refusal = { ok: true } | { ok: false; errors: Record<string, string>; general: string[] }

/**
 * The answer to a create: no result, success, an older hub, an occupied name
 * (on metadata.name), the causes on the field paths route() gives — the first
 * one per field wins — and the server's message when nothing else says what
 * went wrong. route: the field path a cause lands on, or null (a general error).
 * alias: a cause path the server spells apart from the object's own path
 * ("spec.resources[storage]" for spec.resources.requests.storage), rewritten
 * before it is routed.
 */
export function readCreateAnswer(
  response: ApplyManifestResponse, subject: Subject, route: (causePath: string) => string | null,
  alias: (causePath: string) => string = causePath => causePath,
): Refusal {
  const result = response.results?.[0]
  if (!result) return { ok: false, errors: {}, general: [response.message || 'The server returned no result.'] }
  if (result.status !== 'FAILED') {
    return result.action === 'CREATED' ? { ok: true } : { ok: false, errors: {}, general: [HUB_TOO_OLD] }
  }
  const errors: Record<string, string> = {}
  const general: string[] = []
  if (result.reason === 'AlreadyExists') {
    const where = subject.namespace ? ` in ${subject.namespace}` : ''
    errors['metadata.name'] = `${subject.kind} "${subject.name}" already exists${where}`
    return { ok: false, errors, general }
  }
  for (const cause of result.fieldErrors ?? []) {
    const field = cause.field ? alias(cause.field) : cause.field
    const path = route(field)
    if (!path) {
      general.push(cause.field ? `${cause.field}: ${cause.message}` : cause.message)
      continue
    }
    errors[path] ??= withRest(field, path, cause.message)
  }
  if (Object.keys(errors).length === 0 && general.length === 0) {
    general.push(result.errorMessage || response.message || 'The server refused to create the resource.')
  }
  return { ok: false, errors, general }
}

/**
 * A cause that landed above its field (one not on screen) names the rest of
 * its path: "hostname: must be no more than 63 characters"; a map key comes
 * without its brackets ("cpu: …").
 */
function withRest(causePath: string, landedAt: string, message: string): string {
  const rest = causePath.replace(/^\./, '').slice(landedAt.length).replace(/^\./, '').replace(/^\[([^\]]*)\]\.?/, '$1.').replace(/\.$/, '')
  return rest ? `${rest}: ${message}` : message
}
