/**
 * resourceShortName.ts - Resolve short display name for a K8s resource type
 *
 * Fallback chain:
 * 1. User custom alias from aliasStore (user intent has highest priority)
 * 2. K8s API discovery shortNames[0] (dynamic, from cluster)
 * 3. RESOURCE_ALIASES shortest alias (static, hardcoded)
 * 4. Truncation to 4 characters (last resort)
 *
 * Used by QuickAccess grid/badges modes for compact display.
 */
import { useDiscoveryStore } from '@/stores/discoveryStore'
import { useAliasStore } from '@/stores/aliasStore'
import { getAliasesForResource } from '@/services/commandParser'

/**
 * Resolve shortest display name for a resource type.
 * @param name - Resource name (e.g., "pods", "deployments", "configmaps")
 * @param resourceKey - Optional resource key (e.g., "apps.deployments") for custom alias lookup
 * @returns Short name (e.g., "po", "deploy", "cm", or user-defined alias)
 */
export function resolveShortName(name: string, resourceKey?: string): string {
  // 1. Try user custom alias (highest priority — user intent is explicit)
  if (resourceKey) {
    const aliasStore = useAliasStore()
    const customAlias = Object.entries(aliasStore.customAliases)
      .find(([, v]) => v === resourceKey)?.[0]
    if (customAlias) return customAlias
  }

  // 2. Try K8s API discovery short names (dynamic, from cluster)
  const discoveryStore = useDiscoveryStore()
  const apiResource = discoveryStore.getResource(name)
  if (apiResource?.shortNames?.length) {
    return apiResource.shortNames[0]
  }

  // 3. Try built-in RESOURCE_ALIASES (static fallback)
  const aliases = getAliasesForResource(name)
  if (aliases.length > 0) {
    return aliases[0] // Already sorted by length (shortest first)
  }

  // 4. Last resort: truncate to 4 characters
  return name.slice(0, 4)
}
