<template>
  <div class="deploy-view">
    <header class="detail-header">
      <BackButton @click="goBack" />

      <div class="breadcrumb">
        <span class="cluster-name">{{ clusterName(clusterId) }}</span>
        <span class="separator">/</span>
        <span class="action">Deploy Manifest</span>
      </div>
    </header>

    <YamlEditor
      :cluster-id="clusterId"
      :create-mode="true"
      mode="edit"
      @deployed="handleDeployed"
    />
  </div>
</template>

<script setup lang="ts">
/**
 * DeployView - Full-screen routed view for deploying new manifests.
 *
 * Route: /c/:cluster/deploy
 * Uses YamlEditor in createMode for deploying arbitrary YAML manifests.
 * The breadcrumb shows the catalog label of the route's context (display name
 * of a remote cluster); the editor still receives the context.
 */
import { computed } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { BackButton } from '@/components/ui/back-button'
import { useClusterDisplayName } from '@/lib/clusterDisplay'
import YamlEditor from '../components/YamlEditor.vue'
import type { ParsedDocument } from '../utils/yamlValidation'

const route = useRoute()
const router = useRouter()
const clusterName = useClusterDisplayName()

const clusterId = computed(() => route.params.cluster as string)

function goBack() {
  router.back()
}

function handleDeployed(_resources: ParsedDocument[]) {
  // Stay on page for additional deploys, or optionally navigate
}
</script>

<style scoped>
.deploy-view {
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

.cluster-name {
  color: var(--muted-foreground);
}

.separator {
  color: var(--muted-foreground);
}

.action {
  color: var(--foreground);
  font-weight: 500;
}
</style>
