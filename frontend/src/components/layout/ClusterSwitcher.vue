<script setup lang="ts">
/**
 * ClusterSwitcher - Searchable dropdown for switching between Kubernetes clusters
 *
 * Uses shadcn-vue Command + Popover pattern:
 * - Shows current cluster in sidebar header
 * - Searchable list of all available clusters (sorted alphabetically by label)
 * - Status indicator (healthy/unhealthy)
 * - Option to hide unavailable clusters
 * - Navigates to /c/:cluster/:currentResourceType on selection (fallback: cluster-dashboard)
 *
 * Remote clusters (served by an extension) are labelled by their display
 * name via lib/clusterDisplay, keyed and routed by context (the extension's
 * key), opened without a probe, and subtitled with the extension's
 * connectedLabel in the trigger. Their chip is the server's connection health
 * as lib/remoteClusterStatus projects it: neutral "Unknown" (not checked,
 * stale) or the phase of a registration that is not ACTIVE ("Pending",
 * "Revoked", "Error"), amber "Degraded · <reason>", red "Unhealthy · <reason>".
 * "Hide unavailable" hides only the UNHEALTHY ones. A HEALTHY remote cluster
 * that misses its connection on some serving replicas stays green with a
 * muted replicas note in place of the version. The words — reasons, hints, the
 * replicas note — are the extension's (RemoteClusters), neutral without one.
 *
 * On Desktop, kubeconfig files that do not load are said (useKubeconfigLoadProblem,
 * asked again when the switcher opens): in place of "No clusters found." when
 * no cluster is listed, above the list when its clusters are from before the
 * files broke.
 *
 * Uses clustersStore (Pinia) for global cluster state - persists across navigation.
 */
import { computed, ref, watch } from 'vue'
import { useRouter, useRoute } from 'vue-router'
import { buildClusterPath } from '@/stores/contextStore'
import { storeToRefs } from 'pinia'
import { ChevronsUpDown, Server, Check, AlertTriangle, RefreshCw, RotateCcw, Square, CheckSquare, Lock } from 'lucide-vue-next'
import { extension } from '@/extensions/registry'
import { useClustersStore } from '@/stores/clustersStore'
import { classifyClusterError, type ClassifiedError } from '@/services/clusterErrorClassifier'
import type { ClusterInfo } from '@/services/adapters/types'
import {
  clusterLabel, isHealthyStatus as isHealthy, isNeedsAuth, isRemoteCluster, isRemoteDegraded,
  isRemoteHealthProblem, isRemoteStatusUnknown,
} from '@/lib/clusterDisplay'
import { useOpenCluster } from '@/composables/useOpenCluster'
import { useKubeconfigLoadProblem } from '@/features/clusters/useKubeconfigLoadProblem'
import { remoteClusterState, remoteClusterWords } from '@/lib/remoteClusterStatus'
import { useSettingsStore } from '@/stores/settingsStore'
import { useSidebar } from '@/components/ui/sidebar'
import { Popover, PopoverContent, PopoverTrigger } from '@/components/ui/popover'
import { Tooltip, TooltipContent, TooltipTrigger } from '@/components/ui/tooltip'
import { Button } from '@/components/ui/button'
import {
  Command,
  CommandEmpty,
  CommandGroup,
  CommandInput,
  CommandItem,
  CommandList,
} from '@/components/ui/command'
import {
  SidebarMenu,
  SidebarMenuItem,
  SidebarMenuButton,
} from '@/components/ui/sidebar'

const router = useRouter()
const route = useRoute()
const clustersStore = useClustersStore()
const settingsStore = useSettingsStore()
const { clusters, status, error, retryAttempt, retryCountdown, probing, probeErrors } = storeToRefs(clustersStore)
// Use storeToRefs to get reactive ref directly from store
const { hideUnavailableClusters } = storeToRefs(settingsStore)
const { retryNow, isUnverified: isUnverifiedStatus, isUnhealthy: isUnhealthyStatus } = clustersStore
const { openCluster } = useOpenCluster()
/**
 * Desktop: why the kubeconfig files do not load — said in place of "No
 * clusters found.", or above clusters listed from before the files broke.
 * Asked again whenever the switcher opens.
 */
const { problem: kubeconfigProblem, refresh: refreshKubeconfigProblem } = useKubeconfigLoadProblem()

// Wails-only gate for the Recheck-all button (same pattern as StatusBar.vue).
// forceRevalidateClusters is implemented only in wails.ts; in gRPC-Web
// transport (every server) the call would silently no-op.
// skippedTooltip reads the same gate so its copy never points at the button
// this hides.
const isWailsMode = typeof window !== 'undefined' && 'go' in window
const { isMobile } = useSidebar()

// Popover open state
const open = ref(false)
watch(open, (isOpen) => { if (isOpen) refreshKubeconfigProblem() })

// The cluster the URL selects (/c/:cluster). The cluster page (/clusters/:context)
// shows a cluster without selecting it, so it is not read here.
const currentClusterId = computed(() => (route.params.cluster as string) || undefined)

const currentCluster = computed(() => {
  if (!currentClusterId.value) return null
  return clusters.value.find(c => c.context === currentClusterId.value) ?? null
})

/**
 * Second line of the trigger. Scout reports no version for a remote cluster
 * (its health check does not read one), so the version fallback would put
 * "No cluster selected" under the name of the cluster that IS selected; say
 * how it is connected instead. A version, once reported, still wins. Direct
 * clusters keep their usual line.
 */
const triggerSubtitle = computed(() => {
  const c = currentCluster.value
  if (c && isRemoteCluster(c)) return c.version || remoteClusterWords().connectedLabel
  return c?.version ?? 'No cluster selected'
})

/** Cluster requires interactive sign-in before health is known */
const isUnverified = (c: { status: string }) => isUnverifiedStatus(c.status)

/** UNHEALTHY clusters also enter the probeAndSwitch path */
const isUnhealthy = (c: { status: string }) => isUnhealthyStatus(c.status)

/** Probe RPC currently in flight for this cluster */
const isProbing = (c: { context: string }) => probing.value.has(c.context)

/** Last error from a probe attempt for this cluster, if any */
const getProbeError = (c: { context: string }) => probeErrors.value.get(c.context)

/**
 * Clusters that are "available for filter purposes":
 * either healthy (direct switch) or unverified (pending user action).
 * Unverified clusters are deliberately NOT hidden by "Hide unavailable"
 * because they're not broken — they need a click to connect.
 * Nor is a remote cluster in UNKNOWN (not checked yet),
 * nor a DEGRADED one: its failure is recoverable and open sessions
 * survive it. Only an UNHEALTHY remote cluster is hidden.
 */
const isAvailableForFilter = (c: ClusterInfo) =>
  isHealthy(c.status) || isUnverified(c) || isRemoteStatusUnknown(c) || isRemoteDegraded(c)

/**
 * "Degraded · <reason>" for a remote cluster's health, with the replicas note
 * of a partial loss.
 */
const remoteHealthLine = (c: ClusterInfo) => remoteClusterState(c).summary

/**
 * The replicas note for a HEALTHY remote cluster that misses its connection
 * on some serving replica. It still serves (requests go to a replica with the
 * connection), so the row stays green; a failing one already carries the note
 * in remoteHealthLine.
 */
const remoteReplicasNote = (c: ClusterInfo) =>
  isRemoteCluster(c) && isHealthy(c.status) ? remoteClusterState(c).replicasLabel : undefined

/**
 * Neutral chip text: the phase when the registration is not ACTIVE
 * ("Pending", "Revoked", "Error"), otherwise "Unknown" (not checked or stale).
 */
const remoteNeutralLabel = (c: ClusterInfo) => {
  const state = remoteClusterState(c)
  return state.health === 'inactive' ? state.phaseLabel : 'Unknown'
}

/** An ERROR registration keeps the projection's danger tone. */
const remoteChipDanger = (c: ClusterInfo) => remoteClusterState(c).tone === 'danger'

/** Tooltip of a neutral remote chip; the phase, when inactive, says why. */
const remoteNeutralHint = (c: ClusterInfo) => {
  const phase = remoteClusterState(c).phase
  if (phase === 'pending' || phase === 'revoked' || phase === 'error') return remoteClusterWords().phaseHint(phase)
  return 'Not checked yet, or the last check is too old. Click to open.'
}

/**
 * Clusters sorted alphabetically by label (context for direct clusters,
 * display name for remote ones), optionally filtered to hide unavailable ones
 */
const displayedClusters = computed(() => {
  let result = [...clusters.value]

  // Filter unavailable if setting enabled
  if (hideUnavailableClusters.value) {
    result = result.filter(isAvailableForFilter)
  }

  // Sort alphabetically by label (case-insensitive)
  result.sort((a, b) => clusterLabel(a).toLowerCase().localeCompare(clusterLabel(b).toLowerCase()))

  return result
})

/** Total cluster count (before filtering) */
const totalCount = computed(() => clusters.value.length)

/** Unavailable cluster count (unverified not counted as unavailable) */
const unavailableCount = computed(() =>
  clusters.value.filter(c => !isAvailableForFilter(c)).length
)

/**
 * Tooltip for the skipped-clusters badge.
 *
 * Says what the number is and what to do about it, because the badge itself
 * cannot. What scout skips is decided by routeValidationCluster
 * (scout internal/kubernetes/cluster_health.go):
 * - only on a PERIODIC pass — INITIAL and FORCED take paused clusters in full;
 * - only a cluster that reaches the background-pause check. UNVERIFIED,
 *   NeedsAuth and interactive (non-Silent) exec-auth clusters are routed to
 *   reachability buckets before it, so what is left is a Silent exec-auth
 *   cluster in its background cooldown.
 * With the default config that cooldown is TTL-bound
 * (SCOUT_EXEC_AUTH_COOLDOWN_TTL_SECONDS, default 60s, scout execauth/config.go),
 * so the skip also lifts by itself; a TTL <= 0 makes it last until an explicit
 * clear. A click on a non-HEALTHY tile lifts it sooner: onClusterItemClick →
 * probeAndSwitch → ProbeCluster, whose success runs OnSuccess +
 * ClearAuthCooldown in scout. A HEALTHY tile's click only switches, and it does
 * not need to: scout arms the cooldown at every plugin launch
 * (execauth/engine_cooldown_state.go markLaunchCooldown), so a HEALTHY cluster
 * in the count is one whose silent token refresh was in flight when the pass
 * sorted its buckets. It lifts by itself, when that refresh succeeds or a
 * finite TTL runs out.
 *
 * Hence two texts. Desktop keeps "Recheck all": that is a FORCED pass, which
 * does not skip. Cloud has no such button (isWailsMode above), and a bare
 * "Sign in again" would read as the app's OIDC sign-in, which leaves the
 * per-cluster cooldown alone — so the cloud text names the action that works.
 *
 * Deliberately does NOT quote a total — `lastPassSkipped + progress.total` is
 * what was registered AT PASS TIME, which a kubeconfig hot-reload can put out of
 * step with the list on screen.
 */
const skippedTooltip = computed(() => {
  const n = clustersStore.lastPassSkipped
  const noun = n === 1 ? 'cluster was' : 'clusters were'
  const head = `${n} ${noun} not checked in the last validation pass.`
  return isWailsMode
    ? `${head} Sign in again, then hit "Recheck all".`
    : `${head} Click a cluster to sign in again; the next pass will include it.`
})

const selectCluster = (contextName: string) => {
  open.value = false
  const currentResourceType = route.params.resourceType as string | undefined
  router.push(buildClusterPath(contextName, currentResourceType))
}

/**
 * Single click for both healthy clusters (direct switch) and the others
 * (probe → auto-switch on success): useOpenCluster, the rule every surface
 * that opens a cluster shares.
 */
function onClusterItemClick(c: ClusterInfo): Promise<void> {
  return openCluster(c, selectCluster)
}

/** Footer entries an extension adds (e.g. "Connect a cluster…"); `close` closes the switcher. */
const footerActions = extension().clusterSwitcherActions ?? []

function closeSwitcher() {
  open.value = false
}

/** Toggle hide unavailable clusters */
function toggleHideUnavailable() {
  hideUnavailableClusters.value = !hideUnavailableClusters.value
}

/** Get classified error for a cluster */
function getClusterError(errorMessage: string | undefined): ClassifiedError | null {
  if (!errorMessage) return null
  return classifyClusterError(errorMessage)
}
</script>

<template>
  <SidebarMenu>
    <SidebarMenuItem>
      <Popover v-model:open="open">
        <PopoverTrigger as-child>
          <SidebarMenuButton
            size="lg"
            :tooltip="status === 'error' ? 'Connection Error' : (currentCluster ? clusterLabel(currentCluster) : 'Select Cluster')"
            class="data-[state=open]:bg-sidebar-accent data-[state=open]:text-sidebar-accent-foreground"
          >
            <!-- Error state -->
            <template v-if="status === 'error'">
              <div class="flex aspect-square size-8 items-center justify-center rounded-lg bg-destructive/20 text-destructive">
                <AlertTriangle class="size-4" />
              </div>
              <div class="grid flex-1 text-left text-sm leading-tight">
                <span class="truncate font-semibold text-destructive">Connection Error</span>
                <span class="truncate text-xs text-muted-foreground">
                  Retry in {{ retryCountdown }}s...
                </span>
              </div>
            </template>

            <!-- Normal state -->
            <template v-else>
              <div
                class="flex aspect-square size-8 items-center justify-center rounded-lg"
                :class="[
                  currentCluster && isHealthy(currentCluster.status)
                    ? 'bg-emerald-500/20 text-emerald-500'
                    : 'bg-sidebar-primary text-sidebar-primary-foreground'
                ]"
              >
                <!-- Connecting spinner persists through the whole sign-in
                     (probing is held until the watch delivers a terminal verdict). Mirrors
                     the dropdown list-item icon-swap; inherits the chip foreground color. -->
                <RefreshCw
                  v-if="currentCluster && isProbing(currentCluster)"
                  class="size-4 animate-spin"
                />
                <Lock
                  v-else-if="currentCluster && (isNeedsAuth(currentCluster) || isUnverified(currentCluster))"
                  class="size-4"
                />
                <Server v-else class="size-4" />
              </div>
              <div class="grid flex-1 text-left text-sm leading-tight">
                <span class="truncate font-semibold">
                  {{ currentCluster ? clusterLabel(currentCluster) : 'Select Cluster' }}
                </span>
                <span
                  data-testid="cluster-switcher-subtitle"
                  class="truncate text-xs text-muted-foreground"
                >
                  {{ triggerSubtitle }}
                </span>
              </div>
            </template>

            <ChevronsUpDown class="ml-auto" />
          </SidebarMenuButton>
        </PopoverTrigger>
        <PopoverContent
          class="w-[--reka-popover-trigger-width] min-w-56 p-0"
          :side="isMobile ? 'bottom' : 'right'"
          align="start"
        >
          <!-- Error state content -->
          <template v-if="status === 'error'">
            <div class="p-4 space-y-3">
              <div class="flex items-center gap-2 text-destructive">
                <AlertTriangle class="size-5" />
                <span class="font-medium">Failed to connect</span>
              </div>

              <p class="text-sm text-muted-foreground">
                {{ error }}
              </p>

              <div class="text-xs text-muted-foreground">
                Attempt {{ retryAttempt }} • Next retry in {{ retryCountdown }}s
              </div>

              <Button
                class="w-full"
                size="sm"
                @click="retryNow"
              >
                <RefreshCw class="mr-2 size-4" />
                Retry Now
              </Button>
            </div>
          </template>

          <!-- Normal Command list -->
          <template v-else>
            <!-- The current cluster opens highlighted and scrolled into view
                 (ListboxRoot highlights the item matching its modelValue). -->
            <Command :model-value="currentClusterId ?? ''">
              <CommandInput placeholder="Search clusters..." />
              <CommandList>
                <!-- Not in CommandEmpty, which shows only while a search finds nothing:
                     the list may be empty with no search typed. Above a list, the
                     clusters are the last load's: the files broke since. -->
                <div
                  v-if="kubeconfigProblem"
                  class="space-y-1"
                  :class="clusters.length === 0 ? 'px-4 py-6 text-center text-sm' : 'border-b px-3 py-2 text-xs'"
                  data-testid="cluster-switcher-kubeconfig-problem"
                >
                  <p :class="clusters.length > 0 && 'font-medium text-status-warning'">The kubeconfig does not load.</p>
                  <p class="break-words text-xs text-muted-foreground">{{ kubeconfigProblem }}</p>
                  <p v-if="clusters.length > 0" class="text-muted-foreground">
                    The clusters listed are from before the change.
                  </p>
                </div>
                <CommandEmpty v-if="!(kubeconfigProblem && clusters.length === 0)">
                  <template v-if="status === 'loading'">
                    Loading clusters...
                  </template>
                  <template v-else>
                    No clusters found.
                  </template>
                </CommandEmpty>
                <CommandGroup heading="Clusters">
                  <Tooltip
                    v-for="cluster in displayedClusters"
                    :key="cluster.context"
                    :disabled="
                      isHealthy(cluster.status)
                      && !getProbeError(cluster)
                      && !cluster.errorMessage
                    "
                  >
                    <TooltipTrigger as-child>
                      <CommandItem
                        :value="cluster.context"
                        class="gap-2"
                        @select="onClusterItemClick(cluster)"
                      >
                        <!-- Icon chip — 3-way branch on cluster state;
                             an UNKNOWN remote cluster takes the neutral branch,
                             a DEGRADED one the amber one -->
                        <div
                          class="relative flex size-6 items-center justify-center rounded-sm border"
                          :class="[
                            (isNeedsAuth(cluster) || isUnverified(cluster) || isRemoteStatusUnknown(cluster))
                              ? 'border-muted-foreground/40 bg-muted/30'
                              : isHealthy(cluster.status)
                                ? 'border-emerald-500/50 bg-emerald-500/10'
                                : isRemoteDegraded(cluster)
                                  ? 'border-amber-500/50 bg-amber-500/10'
                                  : 'border-destructive/50 bg-destructive/10'
                          ]"
                        >
                          <RefreshCw
                            v-if="isProbing(cluster)"
                            class="size-4 shrink-0 animate-spin text-muted-foreground"
                          />
                          <Lock
                            v-else-if="isNeedsAuth(cluster) || isUnverified(cluster)"
                            class="size-4 shrink-0 text-muted-foreground"
                          />
                          <Server
                            v-else
                            class="size-4 shrink-0"
                            :class="[
                              isHealthy(cluster.status)
                                ? 'text-emerald-500'
                                : isRemoteStatusUnknown(cluster)
                                  ? 'text-muted-foreground'
                                  : isRemoteDegraded(cluster)
                                    ? 'text-amber-500'
                                    : 'text-destructive'
                            ]"
                          />

                          <!-- Red-dot overlay for probe error (only when not actively probing).
                               The v-if already restricts this span to
                               probeError dots, so the slow breathing is auto-scoped — a fresh
                               UNKNOWN never breathes. Bare animate-cluster-breathe pairs
                               with the @media reduced-motion gate; aria-hidden
                               + bg-destructive unchanged. -->
                          <span
                            v-if="!isProbing(cluster) && getProbeError(cluster)"
                            class="absolute -right-0.5 -top-0.5 size-2 rounded-full bg-destructive ring-2 ring-background animate-cluster-breathe"
                            aria-hidden="true"
                          />
                        </div>
                        <div class="flex-1 min-w-0">
                          <span class="block truncate">{{ clusterLabel(cluster) }}</span>
                          <!-- Needs-auth subtext: gray (same as UNVERIFIED) but
                               distinct copy (was-live-now-frozen). Ordered above UNVERIFIED. -->
                          <span
                            v-if="isNeedsAuth(cluster)"
                            class="block text-xs text-muted-foreground truncate"
                          >
                            needs sign-in — data may be stale
                          </span>
                          <span
                            v-else-if="isUnverified(cluster)"
                            class="block text-xs text-muted-foreground truncate"
                          >
                            Sign-in required
                          </span>
                          <!-- Neutral status chip for a remote cluster: its
                               UNKNOWN means not checked yet, not a failure -->
                          <span
                            v-else-if="isRemoteStatusUnknown(cluster)"
                            data-testid="cluster-status-unknown"
                            class="mt-0.5 inline-block rounded-sm border bg-muted px-1 text-[10px] leading-4"
                            :class="remoteChipDanger(cluster) ? 'border-destructive/50 text-destructive' : 'border-border text-muted-foreground'"
                          >
                            {{ remoteNeutralLabel(cluster) }}
                          </span>
                          <!-- Remote connection health: status and its reason -->
                          <span
                            v-else-if="isRemoteHealthProblem(cluster)"
                            data-testid="cluster-status-remote-health"
                            class="block text-xs truncate"
                            :class="isRemoteDegraded(cluster) ? 'text-amber-500' : 'text-destructive'"
                          >
                            {{ remoteHealthLine(cluster) }}
                          </span>
                          <!-- A healthy remote cluster missing some serving replica:
                               a muted note in place of the version -->
                          <span
                            v-else-if="remoteReplicasNote(cluster)"
                            data-testid="cluster-status-remote-replicas"
                            class="block text-xs text-muted-foreground truncate"
                          >
                            {{ remoteReplicasNote(cluster) }}
                          </span>
                          <span
                            v-else-if="cluster.version"
                            class="block text-xs text-muted-foreground truncate"
                          >
                            {{ cluster.version }}
                          </span>
                        </div>
                        <Check
                          v-if="currentClusterId === cluster.context"
                          class="size-4 text-primary shrink-0"
                        />
                      </CommandItem>
                    </TooltipTrigger>
                    <TooltipContent
                      side="right"
                      :side-offset="8"
                      class="max-w-xs"
                    >
                      <!-- Branch order:
                           probeError > unverified > UNHEALTHY-retry > generic.
                           probeError wins so a stale failure (incl.
                           timeouts via probeErrors) shadows generic UNHEALTHY.
                      -->
                      <template v-if="getProbeError(cluster)">
                        <p class="text-xs font-medium text-destructive">
                          Sign-in failed
                        </p>
                        <p class="text-xs text-muted-foreground mt-1 break-words">
                          {{ getProbeError(cluster) }}
                        </p>
                        <p class="text-xs text-muted-foreground mt-1">
                          Click to retry.
                        </p>
                      </template>
                      <!-- Needs-auth: typed sign-in-expired. Copy differs from
                           UNVERIFIED; visual stays gray+Lock. Ordered ABOVE the red
                           isUnhealthy branch — a NEEDS_AUTH cluster carries
                           status=CLUSTER_STATUS_UNHEALTHY, so without this order the tooltip
                           would render red "Cluster unhealthy" instead of gray "Needs sign-in"
                           (badge precedence: needs-auth > unhealthy). -->
                      <template v-else-if="isNeedsAuth(cluster)">
                        <p class="text-xs font-medium">
                          Needs sign-in
                        </p>
                        <p class="text-xs text-muted-foreground mt-1">
                          Session expired — click to re-authenticate.
                        </p>
                      </template>
                      <template v-else-if="isUnverified(cluster)">
                        <p class="text-xs font-medium">
                          Sign-in required
                        </p>
                        <p class="text-xs text-muted-foreground mt-1">
                          Click to connect. Your kubeconfig will invoke an external
                          auth plugin (browser sign-in, device code, or hardware token).
                        </p>
                      </template>
                      <!-- Remote connection health. Ordered above the generic
                           UNHEALTHY branch: a remote cluster opens without a probe, so
                           "click to retry" would lie; scout re-checks it by itself. -->
                      <template v-else-if="isRemoteHealthProblem(cluster)">
                        <p
                          class="text-xs font-medium"
                          :class="isRemoteDegraded(cluster) ? 'text-amber-500' : 'text-destructive'"
                        >
                          {{ remoteHealthLine(cluster) }}
                        </p>
                        <p
                          v-if="cluster.errorMessage"
                          class="text-xs text-muted-foreground mt-1 break-words"
                        >
                          {{ cluster.errorMessage }}
                        </p>
                        <p class="text-xs text-muted-foreground mt-1">
                          {{ isRemoteDegraded(cluster)
                            ? remoteClusterWords().degradedHint
                            : 'Live updates pause until Scout sees it recover. Click to open.' }}
                        </p>
                      </template>
                      <!-- UNHEALTHY-retry branch. -->
                      <template v-else-if="isUnhealthy(cluster)">
                        <p class="text-xs font-medium text-destructive">
                          Cluster unhealthy
                        </p>
                        <p class="text-xs text-muted-foreground mt-1 break-words">
                          Cluster unhealthy: {{ cluster.errorMessage }}. Click to retry.
                        </p>
                      </template>
                      <!-- Remote cluster: a click opens it, no sign-in or probe
                           happens, so the generic "click to connect" copy below would lie. -->
                      <template v-else-if="isRemoteStatusUnknown(cluster)">
                        <p class="text-xs font-medium">
                          {{ remoteNeutralLabel(cluster) === 'Unknown' ? 'Status unknown' : remoteNeutralLabel(cluster) }}
                        </p>
                        <p class="text-xs text-muted-foreground mt-1">
                          {{ remoteNeutralHint(cluster) }}
                        </p>
                      </template>
                      <!-- A healthy remote cluster that lost some serving replicas. -->
                      <template v-else-if="remoteReplicasNote(cluster)">
                        <p class="text-xs font-medium">
                          {{ remoteHealthLine(cluster) }}
                        </p>
                        <p class="text-xs text-muted-foreground mt-1">
                          {{ remoteClusterWords().replicasHint }}
                        </p>
                      </template>
                      <!-- UNKNOWN / generic non-HEALTHY: distinct at-rest copy so
                           every actionable chip has hover text, independent of errorMessage.
                           Guard excludes HEALTHY (no "click to connect" on a
                           healthy chip) and excludes the errorMessage case (so a cluster with a
                           real error still gets the detailed branch below). -->
                      <template v-else-if="!isHealthy(cluster.status) && !getClusterError(cluster.errorMessage)">
                        <p class="text-xs font-medium">
                          Not yet verified
                        </p>
                        <p class="text-xs text-muted-foreground mt-1">
                          Not yet verified — click to connect.
                        </p>
                      </template>
                      <template v-else-if="getClusterError(cluster.errorMessage)">
                        <p class="text-xs font-medium text-destructive">
                          {{ getClusterError(cluster.errorMessage)!.shortMessage }}
                        </p>
                        <p class="text-xs text-muted-foreground mt-1 break-words">
                          {{ getClusterError(cluster.errorMessage)!.solution }}
                        </p>
                      </template>
                    </TooltipContent>
                  </Tooltip>
                </CommandGroup>
              </CommandList>
            </Command>
            <div class="border-t px-2 py-1.5 space-y-1.5">
              <component
                :is="action"
                v-for="(action, index) in footerActions"
                :key="index"
                :close="closeSwitcher"
              />

              <!-- Hide unavailable checkbox -->
              <label
                v-if="unavailableCount > 0"
                class="flex items-center gap-2 cursor-pointer select-none"
                @click.stop="toggleHideUnavailable"
              >
                <CheckSquare v-if="hideUnavailableClusters" class="size-4 text-primary" />
                <Square v-else class="size-4 text-muted-foreground" />
                <span class="text-xs text-muted-foreground">
                  Hide unavailable ({{ unavailableCount }})
                </span>
              </label>

              <!-- Validation-pass progress, on its OWN row.
                   It first replaced the cluster count, in the same muted style —
                   which made it invisible: the footer already showed a number
                   there, so "58 cluster(s)" turning into "34/58" read as nothing
                   having changed. Own row, accent spinner, foreground text and
                   tabular digits so the fraction does not reflow as it counts.
                   Still text only, no bar. No numbers until the first work item
                   completes: the denominator is scout's bucket sum and does not
                   exist at kick time. -->
              <div
                v-if="clustersStore.validationPassActive"
                class="flex items-center gap-2 text-xs font-medium text-foreground"
              >
                <RefreshCw class="size-3.5 shrink-0 animate-spin text-primary" />
                <span>
                  Checking clusters<template v-if="clustersStore.validationProgress">
                    <span class="tabular-nums">
                      {{ clustersStore.validationProgress.done }}/{{ clustersStore.validationProgress.total }}</span></template>
                </span>
              </div>

              <!-- Footer with count, recheck-all, and reconnect -->
              <div class="flex items-center justify-between">
                <div class="flex items-center gap-2">
                  <span class="text-xs text-muted-foreground">
                    {{ displayedClusters.length }}<template v-if="hideUnavailableClusters && unavailableCount > 0">/{{ totalCount }}</template> cluster(s)
                  </span>
                  <!-- Clusters scout's last pass did not take at all.
                       Its own element rather than more text in the counter above:
                       with "hide unavailable" on, that counter already reads
                       "49/58", and a third number appended to the same phrase
                       invites the arithmetic 58 − 9 = 49, which is a coincidence
                       of independent quantities. The icon and the warning colour
                       break the reading; "not checked" (not "skipped") keeps it
                       clear of the hide-unavailable filter's vocabulary.
                       Sticky — unlike the progress row above, it outlives the
                       pass, because the skip does. -->
                  <span
                    v-if="clustersStore.lastPassSkipped > 0"
                    class="flex items-center gap-1 text-xs text-status-warning"
                    :title="skippedTooltip"
                  >
                    <AlertTriangle class="size-3 shrink-0" />
                    <span class="tabular-nums">{{ clustersStore.lastPassSkipped }}</span> not checked
                  </span>
                </div>
                <div class="flex items-center gap-1">
                  <!-- Shared force-revalidate trigger.
                       Wails-only: gRPC-Web adapter does not
                       implement forceRevalidateClusters; hidden in cloud deployments.
                       Disabled while a revalidate is in flight,
                       and for as long as the pass it started is
                       still running: scout holds the validation gate, so a second
                       click does nothing at all, and a live button that does
                       nothing reads as a broken one. -->
                  <Button
                    v-if="isWailsMode"
                    variant="ghost"
                    size="icon"
                    class="size-6"
                    title="Recheck all clusters"
                    :disabled="clustersStore.isForceRevalidating || clustersStore.validationPassActive"
                    @click.stop="clustersStore.forceRevalidate()"
                  >
                    <RotateCcw class="size-3" />
                  </Button>
                  <Button
                    variant="ghost"
                    size="icon"
                    class="size-6"
                    title="Reconnect"
                    @click.stop="retryNow"
                  >
                    <RefreshCw class="size-3" />
                  </Button>
                </div>
              </div>
            </div>
          </template>
        </PopoverContent>
      </Popover>
    </SidebarMenuItem>
  </SidebarMenu>
</template>
