/**
 * middleware/events.ts — Column middleware for Events resource.
 *
 * Adds RelativeTimeCell for LAST SEEN and FIRST SEEN columns
 * to enable live-ticking relative time display.
 */
import RelativeTimeCell from '@/features/resources/components/cells/RelativeTimeCell.vue'
import type { ColumnMiddlewareConfig } from './types'

export const eventsMiddleware: ColumnMiddlewareConfig = {
  mutateColumns: {
    last_seen: { component: RelativeTimeCell },
    first_seen: { component: RelativeTimeCell },
  },
}
