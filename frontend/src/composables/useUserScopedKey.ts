/**
 * useUserScopedKey.ts — the localStorage key of browser data that names
 * clusters or actions of one person (pinned views, notification history), or
 * that a person made (YAML templates).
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
 *
 * With adoptShared the first user named takes over what `base` holds, once.
 * Only for what a person made by hand and would miss, in a store that kept it
 * under `base` where people are told apart: everyone of this browser could read
 * it there, so the one who takes it over learns nothing new.
 */
import { computed, watch, type ComputedRef } from 'vue'
import { useIdentity } from '@/composables/useIdentity'
import { isDesktopMode } from '@/composables/usePlatform'

export function useUserScopedKey(base: string, { adoptShared = false } = {}): ComputedRef<string | null> {
  const identity = useIdentity()

  const perUser = computed(() => !isDesktopMode() && identity.value.perUser === true)

  const key = computed<string | null>(() => {
    if (isDesktopMode()) return base
    const facts = identity.value
    if (facts.perUser === null) return null
    if (!facts.perUser) return base
    return facts.known && facts.user ? `${base}:${facts.user}` : null
  })

  if (adoptShared) {
    // Before any watcher of the key reads what is under it.
    watch(key, (own) => { if (own && own !== base) adopt(base, own) }, { immediate: true, flush: 'sync' })
    return key
  }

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

/** Moves what `base` holds under `own`, unless there is something already. */
function adopt(base: string, own: string): void {
  try {
    const shared = localStorage.getItem(base)
    if (shared === null) return
    // Removed first: there may be no room for two copies.
    localStorage.removeItem(base)
    if (localStorage.getItem(own) === null) localStorage.setItem(own, shared)
  } catch {
    // Storage unavailable: nothing to move.
  }
}
