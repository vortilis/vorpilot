/**
 * QuickInfoBar - Shows quick info about focused resource in table
 *
 * Structure (multi-line with domain grouping):
 * ┌──────────────────────────────────────────────────────────────────────────┐
 * │ kubernetes.io/     [arch=arm64] [os=linux] [hostname=node-1]            │
 * │ app.kubernetes.io/ [name=nginx] [component=frontend]                    │
 * │ (user)             [env=prod] [team=platform] [version=v2]              │
 * │─────────────────────────────────────────────────────────────────────────│
 * │ Phase: Running │ IP: 10.0.0.1 │ Ready: 2/2                              │
 * └──────────────────────────────────────────────────────────────────────────┘
 *
 * Behavior:
 * - Appears when resource is focused in table (via focusedResourceStore)
 * - Hidden when: no focus, multi-selection, detail view
 * - Slide-up animation (150ms)
 * - Labels grouped by domain prefix, chips show short key=value (without domain)
 * - Full key available in tooltip
 * - Auto-height based on number of label groups
 *
 * Color scheme:
 * - System labels (kubernetes.io/*, k8s.io/*) → blue chips
 * - User labels (no domain) → gray chips
 * - Taints: NoSchedule → warning, NoExecute → error, PreferNoSchedule → info
 *
 * Data source: FocusedResource from structured_data (table-only mode)
 * - Labels available for ALL resources
 * - Resource-specific data for: Pod, Node, Service
 *
 * Rule 3: This component receives resource via props, does NOT create subscriptions.
 */
<script setup lang="ts">
import { computed, ref, watch, onUnmounted } from 'vue'
import { Server, Network, AlertTriangle, Activity, Globe, X } from 'lucide-vue-next'
import type { FocusedResource } from '@/types/focusedResource'
import { Button } from '@/components/ui/button'
import LabelContextMenu from '@/components/filters/LabelContextMenu.vue'
import FieldContextMenu from '@/components/filters/FieldContextMenu.vue'
import { useLayoutMetricsStore } from '@/stores/layoutMetricsStore'
import { useFocusedResourceStore } from '@/stores/focusedResourceStore'
import { extractSimpleName } from '@/lib/resourceUtils'
import { formatContainerImage } from '@/utils/formatContainerImage'

const props = defineProps<{
  /** Focused resource (null = no focus) */
  resource: FocusedResource | null
  /** Resource type (e.g., 'pods', 'nodes', 'services') */
  resourceType?: string | null
}>()

const focusedResourceStore = useFocusedResourceStore()

// =============================================================================
// Height Tracking (for scroll padding in VirtualTable)
// =============================================================================

const layoutMetrics = useLayoutMetricsStore()
const rootRef = ref<HTMLElement | null>(null)

const resizeObserver = new ResizeObserver((entries) => {
  const entry = entries[0]
  if (entry) {
    layoutMetrics.setQuickInfoBarHeight(
      entry.borderBoxSize[0]?.blockSize ?? entry.target.getBoundingClientRect().height
    )
  }
})

// Track element changes (handles v-if toggling inside Transition)
watch(rootRef, (newEl, oldEl) => {
  if (oldEl) resizeObserver.unobserve(oldEl)
  if (newEl) resizeObserver.observe(newEl)
  else layoutMetrics.setQuickInfoBarHeight(0)
})

onUnmounted(() => {
  resizeObserver.disconnect()
  layoutMetrics.setQuickInfoBarHeight(0)
})

// =============================================================================
// Labels Display - Grouped by Domain
// =============================================================================

interface LabelChip {
  key: string      // short key (without domain)
  value: string
  fullKey: string  // full key for tooltip
}

interface LabelGroup {
  domain: string   // "kubernetes.io/", "app.kubernetes.io/", "(user)"
  isSystem: boolean
  labels: LabelChip[]
}

/** Extract domain from label key, returns null for user labels */
function extractDomain(key: string): string | null {
  const match = key.match(/^([a-z0-9-]+\.[a-z0-9.-]+\/)/)
  return match ? match[1] : null
}

/** Labels grouped by domain */
const labelGroups = computed((): LabelGroup[] => {
  const labels = props.resource?.labels
  if (!labels) return []

  // Group by domain
  const groups = new Map<string, LabelChip[]>()

  for (const [fullKey, value] of Object.entries(labels)) {
    const domain = extractDomain(fullKey)
    const groupKey = domain || '(user)'
    // Remove domain prefix from key for display in chip
    const shortKey = domain ? fullKey.slice(domain.length) : fullKey

    if (!groups.has(groupKey)) {
      groups.set(groupKey, [])
    }
    groups.get(groupKey)!.push({ key: shortKey, value, fullKey })
  }

  // Convert to array, sort: system domains first, then user
  const result: LabelGroup[] = []

  // System domains first (sorted)
  const systemDomains = [...groups.keys()].filter(d => d !== '(user)').sort()
  for (const domain of systemDomains) {
    result.push({
      domain,
      isSystem: true,
      labels: groups.get(domain)!.sort((a, b) => a.key.localeCompare(b.key)),
    })
  }

  // User labels last
  if (groups.has('(user)')) {
    result.push({
      domain: '(user)',
      isSystem: false,
      labels: groups.get('(user)')!.sort((a, b) => a.key.localeCompare(b.key)),
    })
  }

  return result
})

const hasLabels = computed(() => labelGroups.value.length > 0)

// =============================================================================
// Pod-Specific Display
// =============================================================================

const isPod = computed(() => props.resourceType === 'pods')

/** Computed UI status (from computePodUIStatus) - shows real status like CrashLoopBackOff */
const podUIStatus = computed(() => props.resource?.uiStatus)

/** Computed UI color for status display */
const podUIColor = computed(() => props.resource?.uiColor)

/** Map uiColor to CSS class */
function getStatusColorClass(color: string | undefined): string {
  switch (color) {
    case 'error': return 'text-status-error'
    case 'warning': return 'text-status-warning'
    case 'info': return 'text-status-info'
    case 'success': return 'text-status-success'
    case 'muted': return 'text-muted-foreground'
    default: return 'text-foreground'
  }
}

const podIP = computed(() => props.resource?.podStatus?.podIP)

/** Real K8s phase value (e.g., "Running") - used for field selector filtering */
const podPhase = computed(() => props.resource?.podStatus?.phase)

/** Node name where the pod is scheduled - used for field selector filtering */
const podNodeName = computed(() => props.resource?.nodeName)

const podRestarts = computed(() => {
  const statuses = props.resource?.podStatus?.containerStatuses
  if (!statuses?.length) return null
  const total = statuses.reduce((sum, s) => sum + (s.restartCount || 0), 0)
  return total > 0 ? total : null
})

const podContainersReady = computed(() => {
  const statuses = props.resource?.podStatus?.containerStatuses
  if (!statuses?.length) return null
  const ready = statuses.filter(s => s.ready).length
  return `${ready}/${statuses.length}`
})

/** Container badges with status colors */
type ContainerBadge = {
  name: string
  color: 'success' | 'warning' | 'error' | 'info' | 'muted'
  tooltip: string
  isInit?: boolean
}

const podContainerBadges = computed((): ContainerBadge[] | null => {
  const status = props.resource?.podStatus
  if (!status) return null

  const badges: ContainerBadge[] = []

  // Init containers first
  for (const c of status.initContainerStatuses ?? []) {
    badges.push({
      name: c.name,
      isInit: true,
      ...getContainerBadgeInfo(c),
    })
  }

  // Main containers
  for (const c of status.containerStatuses ?? []) {
    badges.push({
      name: c.name,
      ...getContainerBadgeInfo(c),
    })
  }

  return badges.length > 0 ? badges : null
})

/** Clean up K8s message from verbose parts like pod=xxx, namespace=xxx */
function cleanMessage(msg: string | undefined): string | undefined {
  if (!msg) return undefined
  // Remove key=value patterns (pod=xxx, namespace=xxx, etc.)
  return msg
    .replace(/\b(pod|namespace|container|node)=[^\s,]+/gi, '')
    .replace(/\s{2,}/g, ' ')
    .trim() || undefined
}

function getContainerBadgeInfo(c: {
  ready: boolean
  imageID?: string
  state?: {
    waiting?: { reason?: string; message?: string }
    running?: { startedAt?: string }
    terminated?: { reason?: string; exitCode?: number; message?: string }
  }
}): { color: ContainerBadge['color']; tooltip: string } {
  const state = c.state
  // Pass image=undefined to force Case-2 path in the shared util — we only
  // have imageID here (badge tooltip context, no spec image to fall back on).
  const imgFormatted = formatContainerImage(undefined, c.imageID)
  const imgSuffix = imgFormatted ? `\nImage: ${imgFormatted}` : ''

  if (state?.waiting) {
    const reason = state.waiting.reason || 'Waiting'
    const message = cleanMessage(state.waiting.message)
    const tooltip = (message ? `${reason}: ${message}` : reason) + imgSuffix
    // Error states
    if (['CrashLoopBackOff', 'ErrImagePull', 'ImagePullBackOff', 'CreateContainerError', 'RunContainerError'].includes(reason)) {
      return { color: 'error', tooltip }
    }
    // Normal waiting states (ContainerCreating, PodInitializing, etc.)
    return { color: 'info', tooltip }
  }

  if (state?.terminated) {
    const reason = state.terminated.reason || 'Terminated'
    const exitCode = state.terminated.exitCode
    const message = cleanMessage(state.terminated.message)
    // Successful completion
    if (reason === 'Completed' || exitCode === 0) {
      return { color: 'muted', tooltip: `${reason} (exit 0)${imgSuffix}` }
    }
    // Error termination
    const tooltip = (message ? `${reason} (exit ${exitCode}): ${message}` : `${reason} (exit ${exitCode})`) + imgSuffix
    return { color: 'error', tooltip }
  }

  if (state?.running) {
    return c.ready
      ? { color: 'success', tooltip: `Running${imgSuffix}` }
      : { color: 'warning', tooltip: `Running (not ready)${imgSuffix}` }
  }

  return { color: 'muted', tooltip: `Unknown${imgSuffix}` }
}

// =============================================================================
// Node-Specific Display
// =============================================================================

const isNode = computed(() => props.resourceType === 'nodes')

/** Taints as array for chips display with color based on effect */
const taintsChips = computed(() => {
  const taints = props.resource?.taints
  if (!taints?.length) return []

  return taints.map(taint => ({
    key: taint.key,
    value: taint.value,
    effect: taint.effect,
    // Color variant based on effect
    variant: taint.effect === 'NoExecute' ? 'error' as const
      : taint.effect === 'NoSchedule' ? 'warning' as const
      : 'info' as const, // PreferNoSchedule
    // Display format: key=value:effect or key:effect
    display: taint.value ? `${taint.key}=${taint.value}` : taint.key
  }))
})

const hasTaints = computed(() => taintsChips.value.length > 0)

// =============================================================================
// Service-Specific Display
// =============================================================================

const isService = computed(() => props.resourceType === 'services')

/** External IPs from spec.externalIPs or loadBalancer ingress */
const serviceExternalIPs = computed(() => {
  const ips = props.resource?.externalIPs
  if (!ips?.length) return null
  return ips.slice(0, 2).join(', ') + (ips.length > 2 ? ` +${ips.length - 2}` : '')
})

/** Pod endpoints (have podName) - show ready/total count */
const servicePodEndpoints = computed(() => {
  const endpoints = props.resource?.endpoints
  if (!endpoints?.length) return null

  const podEndpoints = endpoints.filter(e => e.podName)
  if (!podEndpoints.length) return null

  const ready = podEndpoints.filter(e => e.ready).length
  return `${ready}/${podEndpoints.length}`
})

/** External endpoints (no podName) - show IPs */
const serviceExternalEndpoints = computed(() => {
  const endpoints = props.resource?.endpoints
  if (!endpoints?.length) return null

  const externalEndpoints = endpoints.filter(e => !e.podName)
  if (!externalEndpoints.length) return null

  // Get unique IPs
  const ips = [...new Set(externalEndpoints.map(e => e.ip))]
  return ips.slice(0, 2).join(', ') + (ips.length > 2 ? ` +${ips.length - 2}` : '')
})

// =============================================================================
// Workload-Specific Display (containers/images from hidden columns)
// =============================================================================

const WORKLOAD_TYPES = new Set(['deployments', 'statefulsets', 'daemonsets', 'replicasets', 'jobs', 'cronjobs'])
const isWorkload = computed(() => WORKLOAD_TYPES.has(extractSimpleName(props.resourceType ?? '')))
const workloadContainers = computed(() => props.resource?.workloadContainers)

// =============================================================================
// Has any resource-specific info to show divider
// =============================================================================

const hasResourceSpecificInfo = computed(() => {
  if (isPod.value) {
    return podUIStatus.value || podIP.value || podRestarts.value || podContainersReady.value || podContainerBadges.value || podNodeName.value
  }
  if (isNode.value) {
    return hasTaints.value
  }
  if (isService.value) {
    return serviceExternalIPs.value || servicePodEndpoints.value || serviceExternalEndpoints.value
  }
  if (isWorkload.value) {
    return !!workloadContainers.value?.length
  }
  return false
})
</script>

<template>
  <Transition name="slide-up">
    <div
      v-if="resource"
      ref="rootRef"
      class="relative shrink-0 border-t border-border bg-muted/30 text-xs text-muted-foreground"
    >
      <!-- Close button -->
      <Button
        variant="ghost"
        class="absolute top-1 right-1 size-5 p-0 text-muted-foreground hover:text-foreground z-10"
        @click="focusedResourceStore.toggleEnabled()"
      >
        <X class="size-3" />
      </Button>

      <!-- Labels section - grouped by domain -->
      <div v-if="hasLabels" class="px-4 py-2 space-y-1">
        <div
          v-for="group in labelGroups"
          :key="group.domain"
          class="flex items-center gap-2"
        >
          <!-- Domain prefix -->
          <span
            :class="[
              'w-32 shrink-0 text-[11px] font-mono truncate',
              group.isSystem ? 'text-blue-400' : 'text-muted-foreground'
            ]"
            :title="group.domain"
          >
            {{ group.domain }}
          </span>

          <!-- Label chips - wrapped in LabelContextMenu for filtering -->
          <div class="flex items-center gap-1 flex-wrap">
            <LabelContextMenu
              v-for="label in group.labels"
              :key="label.fullKey"
              :label-key="label.fullKey"
              :label-value="label.value"
              :resource-type="resourceType ?? undefined"
            >
              <span
                :class="[
                  'inline-flex items-center px-1.5 py-0.5 rounded-sm text-[11px] font-medium whitespace-nowrap cursor-pointer',
                  group.isSystem
                    ? 'bg-blue-500/15 text-blue-400 border border-blue-500/30 hover:bg-blue-500/25'
                    : 'bg-muted text-foreground border border-border hover:bg-accent'
                ]"
                :title="`${label.fullKey}=${label.value}`"
              >
                <span class="opacity-70">{{ label.key }}=</span>{{ label.value }}
              </span>
            </LabelContextMenu>
          </div>
        </div>
      </div>

      <!-- Taints section for Nodes - grouped display -->
      <div v-if="isNode && hasTaints" class="px-4 py-2 space-y-1">
        <div class="flex items-center gap-2">
          <span class="w-24 shrink-0 text-[11px] font-mono text-muted-foreground flex items-center gap-1">
            <AlertTriangle class="size-3" />
            taints
          </span>
          <div class="flex items-center gap-1 flex-wrap">
            <span
              v-for="taint in taintsChips"
              :key="`${taint.key}-${taint.effect}`"
              :class="[
                'inline-flex items-center px-1.5 py-0.5 rounded text-[11px] font-medium whitespace-nowrap',
                taint.variant === 'error'
                  ? 'bg-red-500/15 text-red-400 border border-red-500/30'
                  : taint.variant === 'warning'
                    ? 'bg-yellow-500/15 text-yellow-400 border border-yellow-500/30'
                    : 'bg-blue-500/15 text-blue-400 border border-blue-500/30'
              ]"
              :title="`${taint.key}${taint.value ? '=' + taint.value : ''}:${taint.effect}`"
            >
              {{ taint.display }}<span class="opacity-60 ml-0.5">:{{ taint.effect }}</span>
            </span>
          </div>
        </div>
      </div>

      <!-- Resource-specific info row -->
      <div
        v-if="hasResourceSpecificInfo || (!hasLabels && !hasTaints)"
        :class="[
          'px-4 h-8 flex items-center gap-6',
          (hasLabels || hasTaints) ? 'border-t border-border/50' : ''
        ]"
      >
        <!-- Pod-specific info -->
        <template v-if="isPod">
          <div v-if="podUIStatus" class="flex items-center gap-1.5 shrink-0">
            <Activity class="size-3.5" :class="getStatusColorClass(podUIColor)" />
            <span class="font-medium">Status:</span>
            <FieldContextMenu
              field-path="status.phase"
              :field-value="podPhase"
              display-label="Phase"
            >
              <span
                :class="[getStatusColorClass(podUIColor), 'cursor-pointer hover:underline']"
              >{{ podUIStatus }}</span>
            </FieldContextMenu>
          </div>

          <div v-if="podNodeName" class="flex items-center gap-1.5 shrink-0">
            <Server class="size-3.5" />
            <span class="font-medium">Node:</span>
            <FieldContextMenu
              field-path="spec.nodeName"
              :field-value="podNodeName"
              display-label="Node"
            >
              <span class="text-foreground font-mono cursor-pointer hover:underline">{{ podNodeName }}</span>
            </FieldContextMenu>
          </div>

          <div v-if="podIP" class="flex items-center gap-1.5 shrink-0">
            <Network class="size-3.5" />
            <span class="font-medium">IP:</span>
            <span class="text-foreground font-mono">{{ podIP }}</span>
          </div>

          <div v-if="podContainersReady" class="flex items-center gap-1.5 shrink-0">
            <Server class="size-3.5" />
            <span class="font-medium">Ready:</span>
            <span class="text-foreground">{{ podContainersReady }}</span>
          </div>

          <div v-if="podRestarts" class="flex items-center gap-1.5 shrink-0">
            <AlertTriangle class="size-3.5 text-status-warning" />
            <span class="font-medium">Restarts:</span>
            <span class="text-status-warning">{{ podRestarts }}</span>
          </div>

        </template>

        <!-- Service-specific info -->
        <template v-if="isService">
          <!-- External IPs from spec.externalIPs or loadBalancer -->
          <div v-if="serviceExternalIPs" class="flex items-center gap-1.5 shrink-0">
            <Globe class="size-3.5" />
            <span class="font-medium">External IP:</span>
            <span class="text-foreground font-mono">{{ serviceExternalIPs }}</span>
          </div>

          <!-- Pod endpoints (have podName) - show ready/total -->
          <div v-if="servicePodEndpoints" class="flex items-center gap-1.5 shrink-0">
            <Server class="size-3.5" />
            <span class="font-medium">Endpoints:</span>
            <span class="text-foreground">{{ servicePodEndpoints }}</span>
          </div>

          <!-- External endpoints (no podName) - show IPs -->
          <div v-if="serviceExternalEndpoints" class="flex items-center gap-1.5 shrink-0">
            <Network class="size-3.5" />
            <span class="font-medium">External EP:</span>
            <span class="text-foreground font-mono">{{ serviceExternalEndpoints }}</span>
          </div>
        </template>

        <!-- Workload-specific: container chips with image tooltips -->
        <template v-if="isWorkload && workloadContainers?.length">
          <div class="flex items-center gap-1.5 shrink-0">
            <Server class="size-3.5" />
            <span class="font-medium">Containers:</span>
            <span
              v-for="c in workloadContainers"
              :key="c.name"
              :title="c.image"
              class="px-1.5 py-0.5 rounded-sm text-xs font-medium bg-muted text-foreground border border-border"
            >{{ c.name }}</span>
          </div>
        </template>

        <!-- Fallback: show resource name if nothing else -->
        <div v-if="!hasResourceSpecificInfo && !hasLabels && !hasTaints" class="text-muted-foreground">
          {{ resource.name }}
        </div>
      </div>

      <!-- Pod container badges — separate row -->
      <div v-if="isPod && podContainerBadges" class="px-4 h-8 flex items-center gap-1.5 border-t border-border/50">
        <Server class="size-3.5" />
        <span class="font-medium">Containers:</span>
        <span
          v-for="badge in podContainerBadges"
          :key="badge.name"
          :title="badge.tooltip"
          :class="[
            'px-1.5 py-0.5 rounded text-xs font-medium cursor-default',
            badge.isInit && 'italic',
            badge.color === 'success' && 'bg-status-success/20 text-status-success',
            badge.color === 'warning' && 'bg-status-warning/20 text-status-warning',
            badge.color === 'error' && 'bg-status-error/20 text-status-error',
            badge.color === 'info' && 'bg-status-info/20 text-status-info',
            badge.color === 'muted' && 'bg-muted text-muted-foreground',
          ]"
        >{{ badge.name }}</span>
      </div>
    </div>
  </Transition>
</template>

<style scoped>
.slide-up-enter-active,
.slide-up-leave-active {
  transition: all 150ms ease-out;
}

.slide-up-enter-from,
.slide-up-leave-to {
  opacity: 0;
  transform: translateY(100%);
}
</style>
