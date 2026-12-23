<!--
  ClusterStateBanner.vue — the routed cluster's state over frozen data.

  Warning-amber in-flow non-blocking banner mounted in AppLayout's
  SidebarInset at the level of an extension's layout banners (ABOVE
  CommandPaletteHeader), so it is visible on EVERY cluster-scoped view (table /
  cluster-dashboard / topology / yaml / logs / …), not only the resource table. It
  never overlays the fixed Sidebar/header and does not touch the ResourceView
  KeepAlive cache.

  Two states, gated on route.params.cluster:
  - sign-in expired (typed reason === CLUSTER_STATUS_REASON_NEEDS_AUTH), every
    deployment: Reconnect probes in place, not probeAndSwitch — we are already
    on this cluster;
  - unreachable (UNHEALTHY without that reason), Desktop only: Retry. The
    Server keeps its StatusBar and footer signal for it.
  On Desktop both carry Details, the cluster page. UNVERIFIED never shows a
  banner (no cached data = nothing to mark "frozen"). Hidden while the view
  shows the cluster page's body instead of its content (it says all this).

  Colour: the gray banner blended into the background, so the banner uses the EXISTING --status-warning
  token (amber) + AlertTriangle, the same prominence class as the STAGING banner. The
  per-element surfaces (cluster badge, footer indicator) STAY calm gray — only this
  app-wide call-to-action banner is amber. No new status token is introduced.
-->
<template>
  <div
    v-if="state && clusterId"
    class="cluster-auth-overlay"
    role="status"
    :aria-label="state === 'needs-auth' ? 'Cluster needs sign-in' : 'Cluster unreachable'"
  >
    <AlertTriangle class="cluster-auth-overlay__icon" />
    <span class="cluster-auth-overlay__text">
      {{ state === 'needs-auth' ? 'Cluster needs sign-in — data may be stale' : 'Cluster unreachable — data is frozen' }}
    </span>
    <button v-if="desktop" class="cluster-auth-overlay__link" data-testid="cluster-banner-details" @click="details">
      Details
    </button>
    <button class="cluster-auth-overlay__action" @click="reconnect">
      {{ state === 'needs-auth' ? 'Reconnect' : 'Retry' }}
    </button>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { AlertTriangle } from 'lucide-vue-next'
import { useClustersStore } from '@/stores/clustersStore'
import { useClusterSubscriptionGate } from '@/composables/useClusterSubscriptionGate'
import { isDesktopMode } from '@/composables/usePlatform'
import { unavailableBodyShown } from '@/features/clusters/unavailableBodyPresence'

const route = useRoute()
const router = useRouter()
const clustersStore = useClustersStore()
const desktop = isDesktopMode()

const clusterId = computed(() => route.params.cluster as string | undefined)
const { needsAuth, unreachable } = useClusterSubscriptionGate(clusterId)

const state = computed<'needs-auth' | 'unreachable' | null>(() => {
  if (unavailableBodyShown.value) return null
  if (needsAuth.value) return 'needs-auth'
  return desktop && unreachable.value ? 'unreachable' : null
})

function reconnect(): void {
  const id = clusterId.value
  if (id) void clustersStore.probeCluster(id)  // probe in place
}

function details(): void {
  const id = clusterId.value
  if (id) void router.push({ name: 'cluster-page', params: { context: id } })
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
.cluster-auth-overlay__link {
  padding: 4px 8px;
  border: none;
  background: transparent;
  color: #000;
  text-decoration: underline;
  text-underline-offset: 3px;
  cursor: pointer;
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
