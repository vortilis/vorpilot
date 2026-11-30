/**
 * useIdentityState.ts — whether the app knows who is using it.
 *
 * - 'unknown' — not decided yet: the extension does not know yet whether its
 *   deployment tells people apart, or it does but has not named the user (the
 *   server has not answered, or failed). Act as if nothing is known: anything
 *   that writes per-person data or names a resource after the person waits.
 * - 'anonymous' — Desktop, Server CE and any deployment that does not tell
 *   people apart: one person per browser profile as far as the app can tell.
 * - 'user' — the extension named the signed-in user.
 *
 * Reads the same facts as useUserScopedKey and agrees with its key: the key is
 * null exactly when this is 'unknown' (pinned by a test). It is a separate
 * composable on purpose: useUserScopedKey also deletes the shared key as soon
 * as the facts say people are told apart, before the user is named, and that
 * moment must not move.
 */
import { computed, type ComputedRef } from 'vue'
import { useIdentity } from '@/composables/useIdentity'
import { isDesktopMode } from '@/composables/usePlatform'

export type IdentityState = 'unknown' | 'anonymous' | 'user'

export function useIdentityState(): ComputedRef<IdentityState> {
  const identity = useIdentity()

  return computed<IdentityState>(() => {
    if (isDesktopMode()) return 'anonymous'
    const facts = identity.value
    if (facts.perUser === null) return 'unknown'
    if (!facts.perUser) return 'anonymous'
    return facts.known && facts.user ? 'user' : 'unknown'
  })
}
