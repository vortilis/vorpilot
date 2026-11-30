<template>
  <div class="yaml-panel">
    <YamlEditor
      :resource="resource"
      :mode="mode"
      :is-active="isActive"
      compact
      @update:mode="mode = $event"
      @unsaved-change="handleUnsavedChange"
      @saved="handleSaved"
    />
  </div>
</template>

<script setup lang="ts">
/**
 * YamlPanel - Bottom panel tab for YAML view/edit.
 *
 * Wraps YamlEditor component with bottom panel integration:
 * - Updates tab label based on mode (YAML: / Edit:)
 * - Emits unsaved changes for (*) indicator
 * - Compact mode for smaller header
 * - Passes isActive to YamlEditor for keyboard layer activation
 */
import { ref, computed, watch, defineAsyncComponent } from 'vue'
import { storeToRefs } from 'pinia'
import { useBottomPanelStore } from '@/stores/bottomPanelStore'
import type { ResourceRef } from '@/stores/bottomPanelStore'
// Async on purpose: YamlEditor carries monaco (about 4 MB), and a
// static import here reaches the app entry through BottomPanel → AppLayout →
// router, putting the whole editor on the boot critical path. Props and events
// are unaffected; no template ref points at it.
const YamlEditor = defineAsyncComponent(() => import('./YamlEditor.vue'))

const props = defineProps<{
  resource: ResourceRef
  initialMode?: 'view' | 'edit'
  tabId: string
}>()

const bottomPanelStore = useBottomPanelStore()
const { activeTabId } = storeToRefs(bottomPanelStore)

// Only active tab should handle keyboard events
const isActive = computed(() => props.tabId === activeTabId.value)
const mode = ref(props.initialMode ?? 'view')

function handleUnsavedChange(hasChanges: boolean) {
  bottomPanelStore.updateTabState(props.tabId, { hasUnsavedChanges: hasChanges })
}

function handleSaved() {
  // Close tab after successful save
  bottomPanelStore.removeTab(props.tabId)
}

// Update tab label and yamlMode in store when mode changes
watch(mode, (newMode) => {
  const prefix = newMode === 'edit' ? 'Edit' : 'YAML'
  bottomPanelStore.updateTabLabel(props.tabId, `${prefix}: ${props.resource.name}`)
  // Sync yamlMode to store (used by usePanelKeyboard to skip ESC in edit mode)
  bottomPanelStore.updateTabState(props.tabId, { yamlMode: newMode })
}, { immediate: true })
</script>

<style scoped>
.yaml-panel {
  height: 100%;
}
</style>
