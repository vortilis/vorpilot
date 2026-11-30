/**
 * useUserScopedKey.ts — the localStorage key of browser data that names
 * clusters or actions of one person (pinned views, notification history).
 *
 * localStorage belongs to the browser profile, not to the signed-in user, so
 * on a server several people may share it. The key has three states:
 * - null — not decided yet: the extension does not know yet whether people
 *   are told apart, or they are and the user is not named yet: read nothing,
 *   write nothing;
 * - `base` — Desktop, Server CE and any deployment that does not tell people
 *   apart: one key per browser profile (CE has users but nothing names them);
 * - `${base}:${user}` — the extension named the signed-in user.
 * Where people are told apart the shared `base` key is deleted and never read:
 * it may hold someone else's data, and handing it to whoever signs in first
 * would leak it.
 */
import { computed, watch, type ComputedRef } from 'vue'
import { useIdentity } from '@/composables/useIdentity'
import { isDesktopMode } from '@/composables/usePlatform'

export function useUserScopedKey(base: string): ComputedRef<string | null> {
  const identity = useIdentity()

  const perUser = computed(() => !isDesktopMode() && identity.value.perUser === true)

  const key = computed<string | null>(() => {
    if (isDesktopMode()) return base
    const facts = identity.value
    if (facts.perUser === null) return null
    if (!facts.perUser) return base
    return facts.known && facts.user ? `${base}:${facts.user}` : null
  })

  watch(perUser, (separate) => {
    if (!separate) return
    try {
      localStorage.removeItem(base)
    } catch {
      // Storage unavailable: nothing to delete.
    }
  }, { immediate: true })

  return key
}
