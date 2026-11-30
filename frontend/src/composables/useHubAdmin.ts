/**
 * useHubAdmin.ts — whether the signed-in user is an administrator of a
 * deployment that tells people apart: the extension named the user's role
 * (its server answered) and the answer says admin.
 *
 * Until the server answers, isAdmin may be a stand-in, so only the answer
 * counts here. False on Desktop and on Server CE, which have no
 * administrators to tell apart. Scout enforces admin on every admin RPC; this
 * only decides what the UI shows (admin hints, the admin pages' entries).
 */
import { computed, type ComputedRef } from 'vue'
import { isDesktopMode } from '@/composables/usePlatform'
import { useIdentity } from '@/composables/useIdentity'

export function useHubAdmin(): ComputedRef<boolean> {
  const identity = useIdentity()
  return computed(() => {
    const facts = identity.value
    return !isDesktopMode() && facts.perUser === true && facts.known && facts.isAdmin === true
  })
}
