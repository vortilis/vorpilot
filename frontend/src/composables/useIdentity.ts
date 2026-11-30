/**
 * useIdentity.ts — who uses the app, as the installed extension knows it.
 *
 * The core alone (Desktop, Server CE) has one anonymous person per browser
 * profile, an administrator of everything the app shows: no user name, no
 * groups, nothing to wait for. An extension whose deployment tells people apart
 * provides the facts (extensions/types.ts IdentitySource) — the signed-in
 * user, their groups, whether they administer the deployment — and announces a
 * change of them with vorp:connection-recover (reason 'identity').
 *
 * Read the result inside computed refs or templates: the source is reactive
 * through what it reads. Scout enforces every permission on its side; this only
 * decides what the UI shows and under which key it keeps per-person data.
 */
import { computed, type ComputedRef } from 'vue'
import { extension } from '@/extensions/registry'
import type { IdentityFacts, IdentitySource } from '@/extensions/types'

/** The core alone: one anonymous administrator, known at once. */
const ANONYMOUS: IdentityFacts = Object.freeze({
  perUser: false,
  user: '',
  groups: Object.freeze([]) as readonly string[],
  isAdmin: true,
  known: true,
})

const anonymous: IdentitySource = () => ANONYMOUS

export function useIdentity(): ComputedRef<IdentityFacts> {
  // Resolved on every call, never cached at module level: a store or component
  // created before the extension was installed must not keep the core's facts.
  const source = extension().identity ?? anonymous
  return computed(() => source())
}

/** The facts right now, for code outside components (router redirects and guards). */
export function identityNow(): IdentityFacts {
  return (extension().identity ?? anonymous)()
}

/** Admin-only pages are left for a known non-administrator (not while unknown). */
export function isKnownNonAdmin(): boolean {
  return identityNow().isAdmin === false
}
