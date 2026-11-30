<template>
  <div class="logs-view">
    <header class="detail-header">
      <BackButton @click="goBack" />

      <div class="breadcrumb">
        <span class="resource-type">{{ resource.kind }}</span>
        <span class="separator">/</span>
        <span v-if="resource.namespace" class="namespace">{{ resource.namespace }}</span>
        <span v-if="resource.namespace" class="separator">/</span>
        <span class="name">{{ resource.name }}</span>
      </div>
    </header>

    <!-- LogsPanel in routed view mode (compact=false) -->
    <LogsPanel
      :resource="resource"
      :compact="false"
      class="flex-1"
    />
  </div>
</template>

<script setup lang="ts">
/**
 * LogsView - Full-screen routed view for log viewing.
 *
 * Thin wrapper around LogsPanel with navigation header.
 * Route: /c/:cluster/:resourceType/:name/logs?ns=X
 *
 * Keyboard shortcuts handled by LogsPanel:
 * - / → Focus filter
 * - Escape → Navigate back (when not in filter)
 * - Shift+1..8 → Time range / buffer presets
 */
import { computed } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { BackButton } from '@/components/ui/back-button'
import LogsPanel from '../components/LogsPanel.vue'
import type { ResourceRef } from '@/stores/bottomPanelStore'

const route = useRoute()
const router = useRouter()

// Build ResourceRef from route params
// Route: /c/:cluster/:resourceType/:name/logs?ns=X
const resource = computed<ResourceRef>(() => ({
  clusterId: route.params.cluster as string,
  namespace: (route.query.ns as string) || '',
  name: route.params.name as string,
  kind: route.params.resourceType as string,
}))

function goBack() {
  router.back()
}
</script>

<style scoped>
.logs-view {
  display: flex;
  flex-direction: column;
  height: 100%;
}

.detail-header {
  display: flex;
  align-items: center;
  gap: 16px;
  padding: 12px 16px;
  border-bottom: 1px solid var(--border);
}

.breadcrumb {
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: 0.875rem;
}

.resource-type {
  color: var(--muted-foreground);
  text-transform: capitalize;
}

.separator {
  color: var(--muted-foreground);
}

.namespace {
  color: var(--muted-foreground);
}

.name {
  color: var(--foreground);
  font-weight: 500;
}
</style>
