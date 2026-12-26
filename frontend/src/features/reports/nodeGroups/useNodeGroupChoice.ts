/**
 * useNodeGroupChoice — the labels a user last grouped a cluster's nodes by, per
 * cluster. Browser data that names clusters: under useUserScopedKey, and a
 * cluster leaving the catalog drops its entry (useCatalogMembership).
 */
import { useUserScopedKey } from '@/composables/useUserScopedKey'
import { MAX_GROUP_LABELS } from './nodeGroups'

const STORAGE_KEY = 'vorp:node-groups'

type Choices = Record<string, string[]>

function parse(raw: string | null): Choices {
  if (!raw) return {}
  try {
    const parsed = JSON.parse(raw) as unknown
    if (typeof parsed !== 'object' || parsed === null || Array.isArray(parsed)) return {}
    const out: Choices = {}
    for (const [cluster, keys] of Object.entries(parsed)) {
      if (!Array.isArray(keys)) continue
      const valid = keys.filter((k): k is string => typeof k === 'string' && k !== '').slice(0, MAX_GROUP_LABELS)
      if (valid.length > 0) out[cluster] = valid
    }
    return out
  } catch {
    return {}
  }
}

export function useNodeGroupChoice() {
  const storageKey = useUserScopedKey(STORAGE_KEY)

  function read(): Choices {
    if (!storageKey.value) return {}
    try {
      return parse(localStorage.getItem(storageKey.value))
    } catch {
      return {} // storage unavailable
    }
  }

  function write(choices: Choices) {
    if (!storageKey.value) return
    try {
      localStorage.setItem(storageKey.value, JSON.stringify(choices))
    } catch {
      // Storage unavailable or full: the choice lasts as long as the link.
    }
  }

  /** The last choice for a cluster; empty when there is none, or the user is not known yet. */
  function choiceOf(clusterId: string): string[] {
    return read()[clusterId] ?? []
  }

  function remember(clusterId: string, keys: string[]) {
    write({ ...read(), [clusterId]: keys })
  }

  function forgetCluster(clusterId: string) {
    const choices = read()
    if (!(clusterId in choices)) return
    delete choices[clusterId]
    write(choices)
  }

  return { choiceOf, remember, forgetCluster }
}
