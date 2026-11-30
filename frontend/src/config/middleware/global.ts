/**
 * middleware/global.ts - Global column middleware for all resource types
 *
 * Merged with resource-specific middleware via mergeMiddleware().
 * Specific middleware overrides global per-key.
 */
import AgeCellRenderer from '@/features/resources/components/cells/AgeCellRenderer.vue'
import NameLinkCell from '@/features/resources/components/cells/NameLinkCell.vue'
import type { ColumnMiddlewareConfig } from './types'
import { parseHumanDuration } from '@/utils/parseHumanDuration'

export const globalMiddleware: ColumnMiddlewareConfig = {
  mutateColumns: {
    age: { component: AgeCellRenderer },
    name: { component: NameLinkCell },
  },
  sortTransform: {
    age: (_v, row) => row.creationTimestamp?.getTime() ?? null,
    // HumanDuration columns — parse to seconds for numeric sort
    last_seen: (v) => parseHumanDuration(v),
    first_seen: (v) => parseHumanDuration(v),
    last_schedule: (v) => parseHumanDuration(v),
    duration: (v) => parseHumanDuration(v),
  },
}
