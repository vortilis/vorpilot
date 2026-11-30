/**
 * useTableCompare — the resource table's way into the compare page:
 * - exactly two selected rows (on any page) → Compare, straight away;
 * - one row → "Compare with…" (CompareWithDialog), whose answer is the other
 *   side, possibly in another cluster.
 * Both open /compare with the two sides in the query (lib/resourceCompare.ts).
 */
import { computed, type ComputedRef, type Ref } from 'vue'
import { useRouter } from 'vue-router'
import type { ResourceRow } from '@/services/adapters/types'
import { useActionDialogsStore } from '@/stores/actionDialogsStore'
import { COMPARE_WITH_DIALOG, compareQuery, type CompareSide } from '@/lib/resourceCompare'

export interface UseTableCompareOptions {
  clusterId: Ref<string> | ComputedRef<string>
  resourceType: Ref<string> | ComputedRef<string>
  /** Every row the filters keep, all pages. */
  items: Ref<ResourceRow[]> | ComputedRef<ResourceRow[]>
  selectedIds: Ref<Set<string>>
}

export function useTableCompare(options: UseTableCompareOptions) {
  const router = useRouter()
  const dialogs = useActionDialogsStore()

  function sideOf(row: ResourceRow): CompareSide {
    return { clusterId: options.clusterId.value, resourceType: options.resourceType.value, namespace: row.namespace ?? '', name: row.name }
  }

  const selectedRows = computed(() => options.items.value.filter(r => options.selectedIds.value.has(r.uid)))
  /** Exactly two rows selected: they can be compared right away. */
  const canCompareSelected = computed(() => selectedRows.value.length === 2)

  function open(left: CompareSide, right: CompareSide): void {
    void router.push({ name: 'compare', query: compareQuery(left, right) })
  }

  function compareSelected(): void {
    const [a, b] = selectedRows.value
    if (a && b && selectedRows.value.length === 2) open(sideOf(a), sideOf(b))
  }

  /** Asks for the other side of the row with this uid, then opens the comparison. */
  async function compareWith(uid: string): Promise<void> {
    const row = options.items.value.find(r => r.uid === uid)
    if (!row) return
    const source = sideOf(row)
    const target = await dialogs.showCustomDialog<CompareSide>(COMPARE_WITH_DIALOG, { source })
    if (target) open(source, target)
  }

  return { canCompareSelected, compareSelected, compareWith }
}
