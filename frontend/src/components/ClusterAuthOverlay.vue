<!--
  ClusterAuthOverlay.vue — typed sign-in-expired banner.

  Warning-amber in-flow non-blocking banner mounted in AppLayout's
  SidebarInset at the level of an extension's layout banners (ABOVE
  CommandPaletteHeader), so it is visible on EVERY cluster-scoped view (table /
  cluster-health / topology / yaml / logs / …), not only the resource table. It
  never overlays the fixed Sidebar/header and does not touch the ResourceView
  KeepAlive cache.

  Gated on route.params.cluster present AND gate.needsAuth (typed reason ===
  CLUSTER_STATUS_REASON_NEEDS_AUTH). UNVERIFIED never shows this (no cached data =
  nothing to mark "frozen"). Reconnect probes in place, not probeAndSwitch — we
  are already on this cluster.

  Colour: the gray banner blended into the background, so the banner uses the EXISTING --status-warning
  token (amber) + AlertTriangle, the same prominence class as the STAGING banner. The
  per-element surfaces (cluster badge, footer indicator) STAY calm gray — only this
  app-wide call-to-action banner is amber. No new status token is introduced.
-->
<template>
  <div
    v-if="needsAuth && clusterId"
    class="cluster-auth-overlay"
    role="status"
    aria-label="Cluster needs sign-in"
  >
    <AlertTriangle class="cluster-auth-overlay__icon" />
    <span class="cluster-auth-overlay__text">
      Cluster needs sign-in — data may be stale
    </span>
    <button class="cluster-auth-overlay__action" @click="reconnect">
      Reconnect
    </button>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useRoute } from 'vue-router'
import { AlertTriangle } from 'lucide-vue-next'
import { useClustersStore } from '@/stores/clustersStore'
import { useClusterSubscriptionGate } from '@/composables/useClusterSubscriptionGate'

const route = useRoute()
const clustersStore = useClustersStore()

const clusterId = computed(() => route.params.cluster as string | undefined)
const { needsAuth } = useClusterSubscriptionGate(clusterId)

function reconnect(): void {
  const id = clusterId.value
  if (id) void clustersStore.probeCluster(id)  // probe in place
}
</script>

<style scoped>
/* Amber warning banner. Dark text on amber stays readable
   across all four themes (the --status-warning token is amber in each). */
.cluster-auth-overlay {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 8px 16px;
  background: var(--status-warning);
  color: #000;
  border-bottom: 2px solid rgba(0, 0, 0, 0.25);
  font-size: 0.875rem;
  font-weight: 500;
}
.cluster-auth-overlay__icon {
  width: 16px;
  height: 16px;
  flex-shrink: 0;
}
.cluster-auth-overlay__text {
  flex: 1;
}
.cluster-auth-overlay__action {
  padding: 4px 12px;
  border: 1px solid rgba(0, 0, 0, 0.45);
  border-radius: 4px;
  background: rgba(0, 0, 0, 0.06);
  color: #000;
  font-weight: 600;
  cursor: pointer;
}
.cluster-auth-overlay__action:hover {
  background: rgba(0, 0, 0, 0.12);
}
</style>
