<script lang="ts" setup>
/**
 * ResourceTableFooter — Footer status bar for ResourceTable.
 *
 * Extracted from ResourceTable.vue. Displays:
 * - Item count (filtered vs total)
 * - Selected count (when > 0, hidden for embedded tables)
 * - Context chips: cluster / namespace / resource (center)
 * - Connection status icon (Cable/Unplug glyph) with tooltip
 * - Last update time
 * - Refresh button
 */
import { computed } from 'vue'
import { Cable, Unplug, CloudOff } from 'lucide-vue-next'
import ScopeLimitHint from '@/components/ScopeLimitHint.vue'
import type { ScopeLimit } from '@/composables/useResourceAccessState'

const props = withDefaults(
  defineProps<{
    itemCountText: string
    /** Cluster name for context chip */
    footerCluster?: string
    /** Namespace name for context chip */
    footerNamespace?: string
    /**
     * Label and tooltip of the namespace chip when it shows the readable
     * namespaces of an "All namespaces" table instead of one name
     */
    footerNamespaceLabel?: string
    footerNamespaceTitle?: string
    /**
     * Set when that list stops at the hub's namespace limit: an
     * info popover — the variable for an admin, what to do for everybody else.
     */
    footerNamespaceLimit?: ScopeLimit
    /** Resource type for context chip */
    footerResource?: string
    isStreaming: boolean
    connectionHealth: 'live' | 'reconnecting' | 'error' | 'stale' | 'needs-auth' | 'unreachable' | 'degraded'
    connectionTooltip: string
    formattedLastUpdate: string | null
    loading: boolean
    selectedCount?: number
    /** Count of selected items on pages other than the current page */
    selectedOnOtherPages?: number
  }>(),
  { selectedCount: 0, selectedOnOtherPages: 0 },
)

const hasContext = computed(() =>
  props.footerCluster || props.footerNamespace || props.footerResource,
)

const emit = defineEmits<{
  'refresh': []
}>()

/** CloudOff for an unreachable control-plane, Unplug for a stream error, Cable otherwise */
const statusIcon = computed(() => {
  if (props.connectionHealth === 'unreachable') return CloudOff
  if (props.connectionHealth === 'error') return Unplug
  return Cable
})
</script>

<template>
  <div class="resource-table__footer">
    <!-- Left: item count -->
    <div class="footer-left">
      <span class="footer-count">{{ itemCountText }}</span>
      <span v-if="selectedCount > 0" class="footer-count">
        | {{ selectedCount }} selected<span
          v-if="selectedOnOtherPages > 0"
          class="other-pages-hint"
        > ({{ selectedOnOtherPages }} on other pages)</span>
      </span>
    </div>

    <!-- Center: context chips -->
    <div v-if="hasContext" class="footer-center">
      <span v-if="footerCluster" class="context-chip">
        <span class="context-chip__label">cluster</span>
        <span class="context-chip__value">{{ footerCluster }}</span>
      </span>
      <span
        v-if="footerNamespace"
        class="context-chip"
        :class="{ 'context-chip--warning': footerNamespaceLimit }"
        :title="footerNamespaceTitle"
        data-testid="footer-namespace-chip"
      >
        <span class="context-chip__label">{{ footerNamespaceLabel ?? 'namespace' }}</span>
        <span class="context-chip__value">{{ footerNamespace }}</span>
      </span>
      <ScopeLimitHint
        v-if="footerNamespace && footerNamespaceLimit"
        kind="namespaces"
        :admin="footerNamespaceLimit.admin"
        :limit="footerNamespaceLimit.limit"
      />
      <span v-if="footerResource" class="context-chip">
        <span class="context-chip__label">resource</span>
        <span class="context-chip__value">{{ footerResource }}</span>
      </span>
    </div>

    <!-- Right: status + refresh -->
    <div class="footer-right">
      <component
        :is="statusIcon"
        class="status-icon"
        :class="{
          'status-icon--active': isStreaming && connectionHealth === 'live',
          'status-icon--reconnecting': connectionHealth === 'reconnecting',
          'status-icon--stale': connectionHealth === 'stale',
          'status-icon--error': connectionHealth === 'error',
          'status-icon--unreachable': connectionHealth === 'unreachable',
          'status-icon--needs-auth': connectionHealth === 'needs-auth',
          'status-icon--degraded': connectionHealth === 'degraded',
        }"
        :title="connectionTooltip"
      />
      <span v-if="formattedLastUpdate" class="status-time">{{ formattedLastUpdate }}</span>
      <button class="refresh-btn" :disabled="loading" @click="emit('refresh')">
        ↻
      </button>
    </div>
  </div>
</template>

<style scoped>
.resource-table__footer {
  display: grid;
  grid-template-columns: 1fr auto 1fr;
  align-items: center;
  padding: 8px 12px;
  border-top: 1px solid var(--border);
  background: var(--card);
  font-size: 0.8125rem;
  color: var(--foreground);
  flex-shrink: 0;
}

.footer-left {
  display: flex;
  align-items: center;
  gap: 8px;
}

.footer-center {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 6px;
}

.footer-right {
  display: flex;
  align-items: center;
  justify-content: flex-end;
  gap: 8px;
}

.status-icon {
  width: 20px;
  height: 20px;
  color: var(--muted-foreground);
  opacity: 0.6;
}

.status-icon--active {
  color: var(--status-success);
  opacity: 1;
  animation: pulse 2s ease-in-out infinite;
}

.status-icon--reconnecting {
  color: var(--status-warning);
  opacity: 1;
  animation: pulse 1s ease-in-out infinite;
}

.status-icon--error {
  color: var(--status-error);
  opacity: 1;
}

.status-icon--stale {
  color: var(--status-error);
  opacity: 1;
  animation: blink 2s ease-in-out infinite;
}

/* Control-plane unreachable: authoritative cluster-status red, solid (no blink,
   distinct from the heartbeat-derived 'stale'). */
.status-icon--unreachable {
  color: var(--status-error);
  opacity: 1;
}

/* needs-auth: calm gray, solid, no animation. Distinct from the
   emerald 'live' pulse and the red 'stale'/'error' blink. Reuses the existing
   --muted-foreground token (no new status token). */
.status-icon--needs-auth {
  color: var(--muted-foreground);
  opacity: 1;
}

/* Remote connection DEGRADED: amber, solid. Recoverable and nothing is torn
   down, so no blink — distinct from the pulsing 'reconnecting' of one stream. */
.status-icon--degraded {
  color: var(--status-warning);
  opacity: 1;
}

@keyframes blink {
  0%, 100% { opacity: 1; }
  50% { opacity: 0.3; }
}

@keyframes pulse {
  0%, 100% { opacity: 1; }
  50% { opacity: 0.5; }
}

.status-time {
  font-size: 0.8125rem;
  color: var(--foreground);
}

.context-chip {
  display: inline-flex;
  align-items: center;
  border: 1px solid var(--border);
  border-radius: 4px;
  overflow: hidden;
  font-size: 0.75rem;
  line-height: 1;
}

.context-chip__label {
  padding: 2px 5px;
  background: var(--muted);
  color: var(--muted-foreground);
  font-weight: 500;
}

.context-chip__value {
  padding: 2px 6px;
  color: var(--foreground);
}

/* A list cut at a hub limit: warning, so it is not mistaken for all of it. */
.context-chip--warning {
  border-color: var(--status-warning);
}

.context-chip--warning .context-chip__value {
  color: var(--status-warning);
}

.refresh-btn {
  padding: 4px 10px;
  font-size: 0.875rem;
  background: transparent;
  border: 1px solid var(--border);
  border-radius: 4px;
  color: var(--foreground);
  cursor: pointer;
  transition: all 0.15s ease;
}

.refresh-btn:hover:not(:disabled) {
  background: var(--accent);
}

.refresh-btn:disabled {
  opacity: 0.5;
  cursor: not-allowed;
}

.other-pages-hint {
  color: var(--muted-foreground);
}
</style>
