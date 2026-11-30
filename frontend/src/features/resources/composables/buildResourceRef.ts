/**
 * buildResourceRef — Build ResourceRef from ResourceRow.
 * Shared between useTableActions and useResourceActionKeyboard.
 */
import type { ResourceRef } from '@/services/resourceActions'
import type { ResourceRow } from '@/services/adapters/types'

const WORKLOAD_PATTERNS = ['deployments', 'statefulsets', 'replicasets']

export function buildResourceRef(
  row: ResourceRow,
  clusterId: string,
  resourceType: string,
): ResourceRef {
  const ref: ResourceRef = {
    clusterId,
    namespace: row.namespace ?? '',
    name: row.name,
    kind: resourceType,
  }

  const isWorkload = WORKLOAD_PATTERNS.some(p => resourceType.endsWith(p))
  if (isWorkload && row.cells) {
    const readyCell = row.cells.find(c => /^\d+\/\d+$/.test(c))
    if (readyCell) {
      const parts = readyCell.split('/')
      ref.replicas = parseInt(parts[1], 10)
    }
  }

  return ref
}
