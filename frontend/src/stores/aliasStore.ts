/**
 * AliasStore - User-defined custom resource aliases
 *
 * Stores custom aliases as Record<alias, resourceKey>.
 * Merges with built-in RESOURCE_ALIASES; custom takes priority.
 * Warns on conflict but saves anyway (user intent is explicit).
 *
 * Display alias logic (getDisplayAlias) lives in NavMain as a local function,
 * not here — only NavMain needs it currently (YAGNI).
 *
 * Persistence: localStorage 'vorp:custom-aliases'
 * Global (not per-cluster).
 */
import { defineStore } from 'pinia'
import { ref, computed } from 'vue'
import { RESOURCE_ALIASES } from '@/services/commandParser'

const STORAGE_KEY = 'vorp:custom-aliases'

export interface AliasConflict {
  alias: string
  builtInTarget: string
  customTarget: string
}

export const useAliasStore = defineStore('alias', () => {
  // state: alias → resourceKey (e.g., 'cert' → 'cert-manager.certificates')
  const customAliases = ref<Record<string, string>>({})

  // Load from localStorage on init
  function load(): void {
    try {
      const stored = localStorage.getItem(STORAGE_KEY)
      if (stored) {
        const parsed = JSON.parse(stored)
        if (typeof parsed === 'object' && parsed !== null && !Array.isArray(parsed)) {
          customAliases.value = parsed as Record<string, string>
        } else {
          console.warn('[AliasStore] Invalid data in localStorage, ignoring')
        }
      }
    } catch (e) {
      console.error('[AliasStore] Failed to load:', e)
    }
  }

  function save(): void {
    try {
      localStorage.setItem(STORAGE_KEY, JSON.stringify(customAliases.value))
    } catch (e) {
      console.error('[AliasStore] Failed to save:', e)
    }
  }

  // computed: merged map — custom overrides built-in
  const mergedAliases = computed<Record<string, string>>(() => ({
    ...RESOURCE_ALIASES,
    ...customAliases.value,
  }))

  // computed: list of conflicts (alias exists in both maps, different targets)
  const conflicts = computed<AliasConflict[]>(() => {
    const result: AliasConflict[] = []
    for (const [alias, customTarget] of Object.entries(customAliases.value)) {
      const builtInTarget = RESOURCE_ALIASES[alias]
      if (builtInTarget && builtInTarget !== customTarget) {
        result.push({ alias, builtInTarget, customTarget })
      }
    }
    return result
  })

  // Set a custom alias for a resourceKey
  function setAlias(alias: string, resourceKey: string): void {
    const normalized = alias.toLowerCase().trim()
    if (!normalized || normalized.length > 20 || /\s/.test(normalized)) return

    if (RESOURCE_ALIASES[normalized] && RESOURCE_ALIASES[normalized] !== resourceKey) {
      console.warn(
        `[AliasStore] Custom alias "${normalized}" overrides built-in alias for "${RESOURCE_ALIASES[normalized]}"`,
      )
    }
    customAliases.value = { ...customAliases.value, [normalized]: resourceKey }
    save()
  }

  // Remove a specific custom alias by its short name
  function removeAlias(alias: string): void {
    const copy = { ...customAliases.value }
    delete copy[alias]
    customAliases.value = copy
    save()
  }

  // Remove all custom aliases pointing to a given resourceKey
  function removeAliasForResource(resourceKey: string): void {
    const filtered = Object.fromEntries(
      Object.entries(customAliases.value).filter(([, v]) => v !== resourceKey),
    )
    customAliases.value = filtered
    save()
  }

  // Check if resource has a custom alias set
  function hasCustomAlias(resourceKey: string): boolean {
    return Object.values(customAliases.value).includes(resourceKey)
  }

  // Initialize on store creation
  load()

  return {
    customAliases,
    mergedAliases,
    conflicts,
    setAlias,
    removeAlias,
    removeAliasForResource,
    hasCustomAlias,
  }
})
