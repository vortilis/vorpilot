/**
 * focusedResourceStore.ts - Global state for focused resource in table
 *
 * Connects ResourceTable selection to QuickInfoBar display.
 * Data comes from ResourceRow.structuredData (table-only mode).
 */
import { defineStore } from 'pinia'
import { ref } from 'vue'
import type { FocusedResource } from '@/types/focusedResource'
import type { ResourceRow, StructuredData } from '@/services/adapters/types'

export const useFocusedResourceStore = defineStore('focusedResource', () => {
  const resource = ref<FocusedResource | null>(null)
  const resourceType = ref<string | null>(null)
  const isEnabled = ref(true) // QuickInfoBar enabled by default

  /**
   * Sets focused resource from ResourceRow.
   * Extracts data from structuredData.
   *
   * @param row - ResourceRow from table selection (or null to clear)
   * @param type - Resource type (e.g., 'pods', 'nodes', 'services')
   */
  function setFocused(row: ResourceRow | null, type?: string): void {
    if (!row) {
      clear()
      return
    }

    const sd = row.structuredData as StructuredData | undefined

    resource.value = {
      name: row.name,
      namespace: row.namespace,
      uid: row.uid,
      labels: sd?.labels,
      podStatus: sd?.status,
      taints: sd?.taints,
      nodeName: sd?.nodeName,
      externalIPs: sd?.externalIPs,
      selector: sd?.selector,
      endpoints: sd?.endpoints,
      workloadContainers: row.workloadContainers,
      creationTimestamp: row.creationTimestamp,
      // Pod UI status (computed in handleGenericCellsEvent via computePodUIStatus)
      uiStatus: row.uiStatus,
      uiColor: row.uiColor,
    }
    resourceType.value = type ?? null
  }

  /**
   * Clears focused resource state.
   * Called on table unmount or when selection is cleared.
   */
  function clear(): void {
    resource.value = null
    resourceType.value = null
  }

  /**
   * Toggle QuickInfoBar enabled state.
   * Called by double-tap Backquote in useGlobalKeyboard.
   */
  function toggleEnabled(): void {
    isEnabled.value = !isEnabled.value
  }

  return {
    resource,
    resourceType,
    isEnabled,
    setFocused,
    clear,
    toggleEnabled,
  }
})
