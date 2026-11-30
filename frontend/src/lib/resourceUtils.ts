/**
 * resourceUtils - Shared resource name utilities
 *
 * Consolidates resource name extraction that was duplicated across:
 * - composables/keyboard/hotkeyRegistry.ts (extractResourceName)
 * - config/resourceViewConfig.ts (extractResourceName)
 * - composables/useDrilldown.ts (extractSimpleName)
 */

/**
 * Extract simple resource name from full key format.
 * 'apps.deployments' -> 'deployments'
 * 'pods' -> 'pods'
 * 'batch.cronjobs' -> 'cronjobs'
 * 'cert-manager.io.certificates' -> 'certificates'
 */
export function extractSimpleName(resourceKey: string): string {
  const lastDotIndex = resourceKey.lastIndexOf('.')
  return lastDotIndex === -1 ? resourceKey : resourceKey.substring(lastDotIndex + 1)
}
