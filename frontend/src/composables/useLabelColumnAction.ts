/**
 * useLabelColumnAction - Composable for adding label columns from context menus
 *
 * Provides addLabelColumn() action that:
 * 1. Checks if mapping already exists (info toast if yes)
 * 2. Extracts header from label key (part after last `/`)
 * 3. Deduplicates header per resource type (zone, zone-2, zone-3)
 * 4. Calls labelMappingsStore.addMapping()
 * 5. Shows success toast
 *
 * IMPORTANT: useLabelColumnAction() must be called within Vue component setup context
 * (it initializes Pinia store and useNotifications internally).
 *
 * @see stores/labelMappingsStore.ts - data layer
 * @see composables/useNotifications.ts - toast notifications
 */
import { useLabelMappingsStore } from '@/stores/labelMappingsStore'
import { useNotifications } from '@/composables/useNotifications'

/**
 * Extract column header from a Kubernetes label key.
 * Takes the part after the last `/`, or the full key if no `/`.
 *
 * Examples:
 *   'topology.kubernetes.io/zone' -> 'zone'
 *   'app' -> 'app'
 *   'app.kubernetes.io/name' -> 'name'
 */
export function extractHeaderFromKey(labelKey: string): string {
  const slashIndex = labelKey.lastIndexOf('/')
  return slashIndex >= 0 ? labelKey.substring(slashIndex + 1) : labelKey
}

/**
 * Deduplicate header within existing mappings for a resource type.
 * If 'zone' exists, returns 'zone-2'. If 'zone-2' exists, returns 'zone-3', etc.
 */
export function deduplicateHeader(header: string, existingHeaders: string[]): string {
  if (!existingHeaders.includes(header)) return header
  let counter = 2
  while (existingHeaders.includes(`${header}-${counter}`)) {
    counter++
  }
  return `${header}-${counter}`
}

export function useLabelColumnAction() {
  const store = useLabelMappingsStore()
  const { success, info } = useNotifications()

  /**
   * Add a label as a column for the given resource type.
   * Shows info toast if already mapped, success toast on add.
   */
  function addLabelColumn(resourceType: string, labelKey: string): void {
    if (store.hasMapping(resourceType, labelKey)) {
      const header = extractHeaderFromKey(labelKey)
      info(`Column '${header}' already exists`, `Label ${labelKey} is already mapped for ${resourceType}`)
      return
    }

    const baseHeader = extractHeaderFromKey(labelKey)
    const existingHeaders = store.getMappings(resourceType).map(m => m.header)
    const header = deduplicateHeader(baseHeader, existingHeaders)

    store.addMapping(resourceType, { labelKey, header })
    success(`Column '${header}' added`, `Label column added for ${resourceType}`)
  }

  return { addLabelColumn }
}
