<template>
  <fieldset class="section-card">
    <legend class="section-title">
      Events
      <span class="events-subtitle">— last {{ events.length }} of max {{ maxEvents }}</span>
    </legend>

    <p v-if="events.length === 0" class="section-empty">No events</p>

    <table v-else class="events-table">
      <thead>
        <tr>
          <th class="events-th">Last Seen</th>
          <th class="events-th">Type</th>
          <th class="events-th">Reason</th>
          <th class="events-th">Message</th>
          <th class="events-th events-th-right">Count</th>
        </tr>
      </thead>
      <tbody>
        <tr
          v-for="event in events"
          :key="event.uid ?? `${event.reason}:${event.involvedObjectKind}:${event.involvedObjectName}:${event.message}`"
          :class="['events-row', event.type === 'Warning' && 'events-row-warning']"
        >
          <td class="events-td events-td-muted">{{ formatTime(event.lastTimestamp ?? event.firstTimestamp) }}</td>
          <td class="events-td">
            <span :class="['event-type-badge', event.type === 'Warning' ? 'badge-warning' : 'badge-normal']">
              {{ event.type }}
            </span>
          </td>
          <td class="events-td events-td-reason">{{ event.reason }}</td>
          <td class="events-td events-message">{{ event.message }}</td>
          <td class="events-td events-td-count">{{ event.count }}</td>
        </tr>
      </tbody>
    </table>
  </fieldset>
</template>

<script setup lang="ts">
/**
 * EventsSection - Live Kubernetes events table for detail view.
 *
 * Receives pre-sorted EventEntry[] from useDetailEvents (newest first).
 * Warning events highlighted via row background.
 * Empty state shown when no events received yet.
 * Rendering only — no subscription logic here.
 */
import { computed } from 'vue'
import { formatRelativeTime } from '@/utils/formatRelativeTime'
import { MAX_DETAIL_EVENTS } from '@/composables/useDetailEvents'
import type { EventEntry } from '@/services/adapters/types'

const props = defineProps<{
  events: EventEntry[]
  maxEvents?: number
}>()

const maxEvents = computed(() => props.maxEvents ?? MAX_DETAIL_EVENTS)

function formatTime(ts?: string): string {
  if (!ts) return '—'
  return formatRelativeTime(ts)
}
</script>

<style scoped>
/* .section-card, .section-title, .section-empty — globals.css */

.events-subtitle {
  font-size: 0.75rem;
  font-weight: 400;
  color: var(--muted-foreground);
  margin-left: 0.5rem;
}

.events-table {
  width: 100%;
  border-collapse: collapse;
  font-size: 0.8rem;
}

.events-th {
  text-align: left;
  padding: 0.25rem 0.5rem;
  font-weight: 500;
  color: var(--muted-foreground);
  border-bottom: 1px solid var(--border);
}

.events-th-right {
  text-align: right;
}

.events-row:hover {
  background: var(--muted);
}

.events-row-warning {
  background: color-mix(in oklch, var(--status-warning) 8%, transparent);
}

.events-row-warning:hover {
  background: color-mix(in oklch, var(--status-warning) 14%, transparent);
}

.events-td {
  padding: 0.375rem 0.5rem;
  vertical-align: top;
}

.events-td-muted {
  color: var(--muted-foreground);
}

.events-td-reason {
  font-weight: 500;
}

.events-td-count {
  text-align: right;
  color: var(--muted-foreground);
}

.events-message {
  word-break: break-word;
}

.event-type-badge {
  display: inline-flex;
  align-items: center;
  padding: 0.1rem 0.4rem;
  border-radius: 0.25rem;
  font-size: 0.7rem;
  font-weight: 500;
}

.badge-warning {
  background: color-mix(in oklch, var(--status-warning) 15%, transparent);
  color: var(--status-warning);
}

.badge-normal {
  background: color-mix(in oklch, var(--muted-foreground) 15%, transparent);
  color: var(--muted-foreground);
}
</style>
