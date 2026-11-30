/**
 * useTopologySelection - Multi-select state for topology nodes.
 *
 * Provides toggle/clear/query API over a reactive Set of node IDs.
 * Watches the graph ref and clears selection on any graph change
 * (new fetch after options update or navigation).
 *
 * Usage:
 *   const selection = useTopologySelection(graph)
 *   provide('topologySelection', selection)
 */
import { ref, computed, watch, type Ref, type ComputedRef, type InjectionKey } from 'vue'
import type { TopologyGraph } from '@/services/adapters/types'

export interface TopologySelection {
  selectedIds: Ref<Set<string>>
  selectedCount: ComputedRef<number>
  hasSelection: ComputedRef<boolean>
  toggle: (id: string) => void
  clear: () => void
  isSelected: (id: string) => boolean
}

export const TOPOLOGY_SELECTION_KEY: InjectionKey<TopologySelection> =
  Symbol('topologySelection')

export function useTopologySelection(
  graph: Ref<TopologyGraph | null>
): TopologySelection {
  const selectedIds = ref<Set<string>>(new Set())

  const selectedCount = computed(() => selectedIds.value.size)
  const hasSelection = computed(() => selectedIds.value.size > 0)

  function toggle(id: string): void {
    const next = new Set(selectedIds.value)
    if (next.has(id)) {
      next.delete(id)
    } else {
      next.add(id)
    }
    selectedIds.value = next
  }

  function clear(): void {
    selectedIds.value = new Set()
  }

  function isSelected(id: string): boolean {
    return selectedIds.value.has(id)
  }

  // Clear selection whenever graph reference changes (options update, navigation)
  watch(graph, () => {
    clear()
  })

  return { selectedIds, selectedCount, hasSelection, toggle, clear, isSelected }
}
