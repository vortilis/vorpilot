/**
 * PortForwardSessionsView - Port forward sessions report page
 *
 * Desktop shows embedded PF sessions. On a server the sessions belong to a
 * local helper, and the page content and its header action are the
 * extension's (extensions/types.ts portForward). Server CE has no
 * port-forward: every entry point is hidden there, and a direct URL
 * gets a notice.
 */
<script setup lang="ts">
import { computed } from 'vue'
import { useRoute } from 'vue-router'
import { Cable, Trash2 } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import { usePortForwardStore } from '@/stores/portForwardStore'
import SessionCard from './components/SessionCard.vue'
import ReportPageHeader from './components/ReportPageHeader.vue'
import { isDesktopMode } from '@/composables/usePlatform'
import { useAppEdition } from '@/composables/useAppEdition'
import { extension } from '@/extensions/registry'

const remote = extension().portForward
const route = useRoute()
const isDesktop = isDesktopMode()
const { known: deploymentKnown, portForwardAvailable } = useAppEdition()
// Before the deployment is known a server could still turn out to be CE: show neither
// the extension's content nor the CE notice until then (no flash on a CE reload).
// Only Server CE runs without port-forward.
const noPortForward = computed(() => deploymentKnown.value && !portForwardAvailable.value)
// Percent-encode per project convention — useGlobalKeyboard.ts and the
// redirects in router/index.ts both encode cluster names in URL paths. Cluster
// IDs may contain URI-reserved characters (e.g. arn:aws:eks:.../foo).
const clusterId = computed(() => encodeURIComponent(route.params.cluster as string))

const portForwardStore = usePortForwardStore()

const activeSessions = computed(() => portForwardStore.activeSessions)
const closedSessions = computed(() => portForwardStore.closedSessions)

const hasAny = computed(() =>
  activeSessions.value.length > 0 || closedSessions.value.length > 0
)

// Group sessions by cluster
function groupByCluster(sessions: typeof activeSessions.value) {
  const groups = new Map<string, typeof sessions>()
  for (const session of sessions) {
    const cluster = session.clusterId
    if (!groups.has(cluster)) {
      groups.set(cluster, [])
    }
    groups.get(cluster)!.push(session)
  }
  return groups
}

const activeByCluster = computed(() => groupByCluster(activeSessions.value))
const closedByCluster = computed(() => groupByCluster(closedSessions.value))

function handleClearClosed() {
  portForwardStore.clearClosedSessions()
}
</script>

<template>
  <div class="relative h-full w-full">
    <div class="h-full flex flex-col bg-background">
    <!-- Header -->
    <ReportPageHeader
      title="Port Forwards"
      :fallback-route="() => `/c/${clusterId}`"
    >
      <template #icon>
        <Cable class="size-5 text-muted-foreground" />
      </template>
      <template #actions>
        <Button
          v-if="isDesktop && closedSessions.length > 0"
          variant="ghost"
          size="sm"
          @click="handleClearClosed"
        >
          <Trash2 class="size-4" />
          <span class="ml-2">Clear Closed</span>
        </Button>
        <template v-if="!isDesktop && portForwardAvailable && remote?.headerAction">
          <component :is="remote.headerAction" />
        </template>
      </template>
    </ReportPageHeader>

    <!-- Content -->
    <div class="flex-1 overflow-auto p-4">
      <!-- Deployment not known yet (server cold start): render nothing -->
      <div v-if="!deploymentKnown" />

      <!-- Server CE has no port-forward; the page is only reachable by URL -->
      <div v-else-if="noPortForward" class="flex flex-col items-center justify-center h-full text-muted-foreground">
        <Cable class="size-12 mb-4 opacity-50" />
        <p class="text-lg">Port forwarding is not available in this edition</p>
        <p class="text-sm mt-1">Server CE does not include port forwarding.</p>
      </div>

      <!-- A server: the sessions belong to the extension's local helper -->
      <template v-else-if="!isDesktop">
        <component :is="remote.sessionsPanel" v-if="remote?.sessionsPanel" />
      </template>

      <!-- Empty state -->
      <div v-else-if="!hasAny" class="flex flex-col items-center justify-center h-full text-muted-foreground">
        <Cable class="size-12 mb-4 opacity-50" />
        <p class="text-lg">No port forward sessions</p>
        <p class="text-sm mt-1">
          Select a Pod or Service and press <kbd class="px-1.5 py-0.5 bg-muted rounded text-xs">F</kbd> to create one
        </p>
      </div>

      <!-- Sessions grouped by cluster -->
      <div v-else class="space-y-6">
        <!-- Active sessions by cluster -->
        <div v-if="activeSessions.length > 0" class="space-y-4">
          <h2 class="text-sm font-medium text-muted-foreground">
            Active ({{ activeSessions.length }})
          </h2>
          <div
            v-for="[cluster, sessions] in activeByCluster"
            :key="cluster"
            class="space-y-2"
          >
            <h3 class="text-xs font-medium text-muted-foreground/70 uppercase tracking-wide border-b border-border pb-1">
              {{ cluster }}
            </h3>
            <div class="grid gap-3 sm:grid-cols-2 lg:grid-cols-3">
              <SessionCard
                v-for="session in sessions"
                :key="session.sessionId"
                :session="session"
              />
            </div>
          </div>
        </div>

        <!-- Closed sessions by cluster -->
        <div v-if="closedSessions.length > 0" class="space-y-4">
          <h2 class="text-sm font-medium text-muted-foreground">
            Closed ({{ closedSessions.length }})
          </h2>
          <div
            v-for="[cluster, sessions] in closedByCluster"
            :key="cluster"
            class="space-y-2"
          >
            <h3 class="text-xs font-medium text-muted-foreground/70 uppercase tracking-wide border-b border-border pb-1">
              {{ cluster }}
            </h3>
            <div class="grid gap-3 sm:grid-cols-2 lg:grid-cols-3">
              <SessionCard
                v-for="session in sessions"
                :key="session.sessionId"
                :session="session"
              />
            </div>
          </div>
        </div>
      </div>
    </div>
    </div>
  </div>
</template>
