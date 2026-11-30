<template>
  <div class="yaml-view">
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

    <YamlEditor
      :resource="resource"
      :mode="mode"
      @update:mode="mode = $event"
      @saved="handleSaved"
    />
  </div>
</template>

<script setup lang="ts">
/**
 * YamlView - Full-screen routed view for YAML editing.
 *
 * Wraps YamlEditor component with navigation header.
 * Route: /c/:cluster/:resourceType/:name/yaml?ns=X&mode=edit
 */
import { ref, computed, defineAsyncComponent } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { BackButton } from '@/components/ui/back-button'
// Async for the same reason as in YamlPanel — see the comment there.
const YamlEditor = defineAsyncComponent(() => import('../components/YamlEditor.vue'))
import type { ResourceRef } from '@/stores/bottomPanelStore'

const route = useRoute()
const router = useRouter()

// Build ResourceRef from route params
// Route: /c/:cluster/:resourceType/:name/yaml?ns=X
const resource = computed<ResourceRef>(() => ({
  clusterId: route.params.cluster as string,
  namespace: (route.query.ns as string) || '',
  name: route.params.name as string,
  kind: route.params.resourceType as string,
}))

const mode = ref<'view' | 'edit'>(route.query.mode === 'edit' ? 'edit' : 'view')

function goBack() {
  router.back()
}

function handleSaved() {
  // Optionally navigate back or show success state
}
</script>

<style scoped>
.yaml-view {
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
