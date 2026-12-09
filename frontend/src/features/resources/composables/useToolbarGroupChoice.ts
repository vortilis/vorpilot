/**
 * useToolbarGroupChoice — which action of each toolbar group the user chose
 * (Logs or Logs (Panel), …). One choice per group for the whole app — every
 * kind and cluster — kept in localStorage: showing logs in the panel is the
 * user's habit, not a property of a view. Shared state at module level, so
 * every table shows the same choice at once.
 */
import { readonly, ref } from 'vue'

export const TOOLBAR_GROUP_KEY = 'vorp:toolbar-group-choice'

function load(): Record<string, string> {
  try {
    const parsed: unknown = JSON.parse(localStorage.getItem(TOOLBAR_GROUP_KEY) ?? '{}')
    if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) return {}
    return Object.fromEntries(Object.entries(parsed).filter((e): e is [string, string] => typeof e[1] === 'string'))
  } catch {
    return {}
  }
}

const chosen = ref<Record<string, string>>(load())

export function useToolbarGroupChoice() {
  function choose(group: string, actionId: string): void {
    chosen.value = { ...chosen.value, [group]: actionId }
    try {
      localStorage.setItem(TOOLBAR_GROUP_KEY, JSON.stringify(chosen.value))
    } catch {
      // Storage refused (quota, privacy mode): the choice lasts this session.
    }
  }
  return { chosen: readonly(chosen), choose }
}

/** Reads the stored choice again (tests). */
export function reloadToolbarGroupChoice(): void {
  chosen.value = load()
}
