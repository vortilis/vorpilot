<template>
  <div class="deploy-panel">
    <YamlEditor
      :cluster-id="clusterId"
      :create-mode="true"
      mode="edit"
      :is-active="isActive"
      compact
      @unsaved-change="handleUnsavedChange"
      @deployed="handleDeployed"
    />
  </div>
</template>

<script setup lang="ts">
/**
 * DeployPanel - Bottom panel tab for deploying new manifests.
 *
 * Wraps YamlEditor in createMode with bottom panel integration.
 */
import { computed, defineAsyncComponent } from 'vue'
import { storeToRefs } from 'pinia'
import { useBottomPanelStore } from '@/stores/bottomPanelStore'
// Async for the same reason as in YamlPanel — see the comment there.
const YamlEditor = defineAsyncComponent(() => import('./YamlEditor.vue'))
import type { ParsedDocument } from '../utils/yamlValidation'

const props = defineProps<{
  clusterId: string
  tabId: string
}>()

const bottomPanelStore = useBottomPanelStore()
const { activeTabId } = storeToRefs(bottomPanelStore)

const isActive = computed(() => props.tabId === activeTabId.value)

function handleUnsavedChange(hasChanges: boolean) {
  bottomPanelStore.updateTabState(props.tabId, { hasUnsavedChanges: hasChanges })
}

function handleDeployed(_resources: ParsedDocument[]) {
  // Clear unsaved changes indicator after successful deploy
  bottomPanelStore.updateTabState(props.tabId, { hasUnsavedChanges: false })
}
</script>

<style scoped>
.deploy-panel {
  height: 100%;
}
</style>
