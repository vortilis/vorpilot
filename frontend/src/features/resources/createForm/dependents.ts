/**
 * dependents.ts — the objects a create page makes after its own object, in a
 * second call (a Namespace's NetworkPolicies): their manifest, the check that
 * they still belong where the object was created, and how the answer to the
 * second call is said. Pure.
 *
 * They go in a second call because Scout applies a manifest's documents one
 * after another and goes on after a failure: sent with a Namespace whose name
 * is taken, a default-deny policy would land in someone else's namespace and
 * cut its traffic. So they are sent only once the object is CREATED, and no
 * dry-run is made of them (their namespace does not exist before).
 *
 * The contract of the notification: the form builds these objects itself and
 * puts no secret in them, so the server's text about them may be shown (it is
 * kept in the notification history). The object's own refusals never are.
 * The API server's warnings of the second call come back with the outcomes
 * (DependentsAnswer) and go to the create's notice, which is modal and kept
 * nowhere — never to the notification history.
 */
import { stringifyManifest } from '@/lib/manifestYaml'
import type { ApplyWarnings } from '@/lib/applyWarnings'
import type { ApplyManifestResponse, ResourceApplyResult } from '@/services/adapters/types'

/** One object made after the page's own. */
export interface DependentObject {
  kind: string
  name: string
  /** Where it is created: the namespace the page creates, or the object's own. */
  namespace: string
  object: Record<string, unknown>
}

/** The objects a form makes after its own, fixed when Create is pressed. */
export interface Dependents {
  objects: DependentObject[]
  /** What follows when only these of the objects were created (by name), or null. */
  consequence(created: readonly string[]): string | null
}

/** One object of the second call and how it went. */
export interface DependentOutcome {
  object: DependentObject
  /** created; there: it existed already (a policy engine made it); failed: why in reason. */
  state: 'created' | 'there' | 'failed'
  reason: string
}

/** How the second call went: each dependent's outcome, and the API server's warnings it drew. */
export interface DependentsAnswer {
  outcomes: DependentOutcome[]
  warnings: ApplyWarnings
}

/** The documents of the page's object and its dependents, as one manifest (preview, Open in YAML). */
export function withDependents(primary: string, dependents: Dependents | null): string {
  if (!dependents || dependents.objects.length === 0) return primary
  const parts = [primary, ...dependents.objects.map(dep => stringifyManifest(dep.object, { lineWidth: 0 }))]
  return parts.map(part => (part.endsWith('\n') ? part : `${part}\n`)).join('---\n')
}

/** The dependents' own manifest (the second call). */
export function dependentsManifest(dependents: Dependents): string {
  return dependents.objects.map(dep => stringifyManifest(dep.object, { lineWidth: 0 })).join('---\n')
}

/** The objects that do not sit in the namespace the page created (or its object's namespace): never sent. */
export function strayDependents(dependents: Dependents, namespace: string): DependentObject[] {
  return dependents.objects.filter(dep => dep.namespace !== namespace
    || (dep.object.metadata as { namespace?: unknown } | undefined)?.namespace !== namespace)
}

function resultFor(response: ApplyManifestResponse, index: number, object: DependentObject): ResourceApplyResult | undefined {
  const results = response.results ?? []
  return results.find(result => result.kind === object.kind && result.name === object.name)
    ?? results.find(result => result.documentIndex === index)
}

/** How each dependent went, from the second call's answer. Only CREATED is a creation. */
export function readDependents(response: ApplyManifestResponse, dependents: Dependents): DependentOutcome[] {
  return dependents.objects.map((object, index) => {
    const result = resultFor(response, index, object)
    if (!result) return { object, state: 'failed', reason: response.message || 'no answer from the server' }
    if (result.status === 'FAILED') {
      if (result.reason === 'AlreadyExists') return { object, state: 'there', reason: '' }
      return { object, state: 'failed', reason: result.errorMessage || response.message || 'refused' }
    }
    if (result.action === 'CREATED') return { object, state: 'created', reason: '' }
    // UPDATED or UNCHANGED: something by this name was there and is not what the form made.
    return { object, state: 'failed', reason: 'not created' }
  })
}

/** Every dependent failed with one reason (the call threw, or never went). */
export function allFailed(dependents: Dependents, reason: string): DependentOutcome[] {
  return dependents.objects.map(object => ({ object, state: 'failed', reason }))
}

/** What the notifications say: the success's note, and the failure's title and text (null: nothing failed). */
export interface DependentsReport {
  /** "with NetworkPolicy default-deny-ingress": the objects created or already there. */
  note: string
  failure: { title: string; message: string } | null
}

export function dependentsReport(outcomes: readonly DependentOutcome[], dependents: Dependents, namespace: string): DependentsReport {
  const present = outcomes.filter(o => o.state !== 'failed')
  const note = present.length > 0
    ? `with ${present.map(o => `${o.object.kind} ${o.object.name}${o.state === 'there' ? ' (already there)' : ''}`).join(', ')}`
    : ''
  const failed = outcomes.filter(o => o.state === 'failed')
  if (failed.length === 0) return { note, failure: null }
  const lines = failed.map(o => `${o.object.kind} ${o.object.name}: ${o.reason.replace(/\.?\s*$/, '')}.`)
  const consequence = dependents.consequence(present.map(o => o.object.name))
  if (consequence) lines.push(consequence)
  const title = failed.length === 1
    ? `${failed[0].object.kind} ${failed[0].object.name} was not created in ${namespace}`
    : `${failed.length} objects were not created in ${namespace}`
  return { note, failure: { title, message: lines.join(' ') } }
}
