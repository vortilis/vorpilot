<template>
  <!--
    ContainerCard — Full per-container detail card.
    Sections separated by light dividers. Conditional sections hidden when no data.
  -->
  <div class="container-card">

    <!-- Zone 1: Header — name + state badge -->
    <div class="container-header">
      <div class="container-name-row">
        <component :is="kindMeta.icon" :class="['size-3.5', kindMeta.colorClass]" />
        <span class="container-name">{{ container.name }}</span>
        <span :class="['kind-label', kindMeta.colorClass]">{{ kindMeta.label }}</span>
      </div>
      <div class="container-header-actions">
        <button
          v-if="canDebug"
          type="button"
          class="exec-btn"
          title="Debug: add a container with your tools next to this one"
          data-testid="container-debug"
          @click="handleDebug"
        >
          <Bug class="size-3.5" />
        </button>
        <button
          v-if="canExec"
          type="button"
          class="exec-btn"
          title="Exec into container"
          @click="handleExec"
        >
          <SquareTerminal class="size-3.5" />
        </button>
        <span :class="['state-badge', stateBadgeClass]">{{ stateBadgeText }}</span>
      </div>
    </div>

    <div class="card-divider" />

    <!-- Zone 2: Status — image + pullPolicy, state, ready/restarts -->
    <div :class="['container-image-row', { 'container-image-row--expanded': imageExpanded }]">
      <p
        class="container-image"
        role="button"
        tabindex="0"
        :aria-expanded="imageExpanded"
        :title="container.image"
        @click="toggleImage"
        @keydown.enter.prevent="toggleImage"
        @keydown.space.prevent="toggleImage"
      >{{ container.image }}</p>
      <span
        v-if="container.imagePullPolicy"
        :class="['pull-policy-badge', pullPolicyClass]"
      >{{ container.imagePullPolicy }}</span>
    </div>

    <p v-if="stateDetailLine" class="detail-line">{{ stateDetailLine }}</p>

    <p
      v-if="messageText"
      class="detail-line detail-line--message"
      :title="messageText"
    >{{ messageText }}</p>

    <div class="meta-row">
      <span class="meta-item">
        Ready:
        <span :class="container.ready ? 'text-status-success' : 'text-status-error'">
          {{ container.ready ? 'Yes' : 'No' }}
        </span>
      </span>
      <span class="meta-separator">&middot;</span>
      <span class="meta-item">
        Restarts:
        <span :class="container.restartCount === 0 ? 'text-status-success' : 'text-status-warning'">
          {{ container.restartCount }}
        </span>
      </span>
      <template v-if="lastRestartLine">
        <span class="meta-separator">&middot;</span>
        <span class="meta-last-restart" :title="lastRestartLine">{{ lastRestartLine }}</span>
      </template>
    </div>

    <!-- Zone 3: Resources (conditional) -->
    <template v-if="cpuBar || memBar || cpuTextOnly || memTextOnly">
      <div class="card-divider" />

      <div v-if="cpuBar || memBar" class="resource-bars">
        <div v-if="cpuBar" class="resource-cell">
          <div class="resource-row">
            <span class="resource-label">CPU</span>
            <span class="metric-label metric-label--left">{{ cpuBar.usageText }}</span>
            <div class="bar-track">
              <div
                :class="['bar-fill', cpuBar.isOvercommit && 'bar-fill--overcommit']"
                :style="{ width: cpuBar.fillPercent + '%', backgroundColor: cpuBar.isOvercommit ? 'transparent' : cpuBar.barColor }"
              />
            </div>
            <span v-if="cpuBar.requestText" class="metric-label metric-label--right">{{ cpuBar.requestText }}</span>
          </div>
          <span v-if="cpuBar.limitText" class="limit-label">limit: {{ cpuBar.limitText }}</span>
        </div>

        <div v-if="memBar" class="resource-cell">
          <div class="resource-row">
            <span class="resource-label">Mem</span>
            <span class="metric-label metric-label--left">{{ memBar.usageText }}</span>
            <div class="bar-track">
              <div
                :class="['bar-fill', memBar.isOvercommit && 'bar-fill--overcommit']"
                :style="{ width: memBar.fillPercent + '%', backgroundColor: memBar.isOvercommit ? 'transparent' : memBar.barColor }"
              />
            </div>
            <span v-if="memBar.requestText" class="metric-label metric-label--right">{{ memBar.requestText }}</span>
          </div>
          <span v-if="memBar.limitText" class="limit-label">limit: {{ memBar.limitText }}</span>
        </div>
      </div>

      <div v-if="cpuTextOnly || memTextOnly" class="resource-text">
        <p v-if="cpuTextOnly" class="detail-line">{{ cpuTextOnly }}</p>
        <p v-if="memTextOnly" class="detail-line">{{ memTextOnly }}</p>
      </div>
    </template>

    <!-- Zone 4: Ports (conditional) -->
    <template v-if="portList.length > 0">
      <div class="card-divider" />
      <div class="chips-row">
        <span class="chips-label">Ports</span>
        <span v-for="p in portList" :key="p" class="chip chip--port">{{ p }}</span>
      </div>
    </template>

    <!-- Zone 5: Mounts (conditional) -->
    <template v-if="container.volumeMounts?.length">
      <div class="card-divider" />
      <div class="chips-row">
        <span class="chips-label">Mounts</span>
        <Popover
          v-for="m in container.volumeMounts"
          :key="m.mountPath"
        >
          <PopoverTrigger as-child>
            <button
              type="button"
              :class="['chip', 'chip--clickable', mountChipClass(m.volumeType)]"
              :title="m.mountPath"
            >
              {{ m.name }}
            </button>
          </PopoverTrigger>
          <PopoverContent class="w-auto max-w-[480px]" align="start" :side-offset="4">
            <div class="mount-popover">
              <code class="mount-popover-path">{{ m.mountPath }}</code>
              <div class="mount-popover-meta">
                <span :class="['mount-popover-badge', m.readOnly ? 'mount-badge--ro' : 'mount-badge--rw']">
                  {{ m.readOnly ? 'read-only' : 'read-write' }}
                </span>
                <span v-if="m.subPath" class="mount-popover-subpath">
                  subPath: <code>{{ m.subPath }}</code>
                </span>
              </div>
            </div>
          </PopoverContent>
        </Popover>
      </div>
    </template>

    <!-- Zone 6: Env (conditional) -->
    <template v-if="container.envInfo">
      <div class="card-divider" />
      <div class="chips-row">
        <span class="chips-label">Env</span>
        <!-- Inline env vars chip with popover -->
        <Popover v-if="container.envInfo.envVars.length > 0">
          <PopoverTrigger as-child>
            <button type="button" class="chip chip--env chip--clickable">
              env: {{ container.envInfo.envVars.length }} vars
            </button>
          </PopoverTrigger>
          <PopoverContent class="w-auto max-w-[760px]" align="start" :side-offset="4">
            <div class="env-popover-list">
              <div
                v-for="ev in container.envInfo.envVars"
                :key="ev.name"
                class="env-popover-row"
                :title="envFullValue(ev)"
              >
                <span class="env-popover-name">{{ ev.name }}</span>
                <span :class="ev.source ? 'env-popover-source' : 'env-popover-value'">
                  {{ ev.value !== undefined ? (ev.value || '(empty)') : (ev.source ?? '') }}
                </span>
                <button
                  type="button"
                  class="env-copy-btn"
                  :title="`Copy ${ev.name}`"
                  @click.stop="copyValue(`env-${ev.name}`, envFullValue(ev))"
                >
                  <Check v-if="isCopied(`env-${ev.name}`)" class="size-3 text-status-success" />
                  <Copy v-else class="size-3" />
                </button>
              </div>
            </div>
          </PopoverContent>
        </Popover>

        <!-- EnvFrom chips with lazy-loaded popover -->
        <Popover
          v-for="src in container.envInfo.envFrom"
          :key="`${src.type}:${src.name}`"
          @update:open="(open: boolean) => handleEnvFromOpen(src, open)"
        >
          <PopoverTrigger as-child>
            <button
              type="button"
              :class="['chip chip--clickable', src.type === 'ConfigMap' ? 'chip--cm' : 'chip--secret']"
            >
              <code>{{ src.type === 'ConfigMap' ? 'cm' : 'secret' }}:{{ src.name }}{{ src.prefix ? ` (${src.prefix}*)` : '' }}</code>
              <span
                class="envfrom-nav-icon"
                title="Navigate to resource"
                @click.stop="navigateToEnvFrom(src)"
              >
                <ArrowRight class="size-3" />
              </span>
            </button>
          </PopoverTrigger>
          <PopoverContent class="w-auto max-w-[760px]" align="start" :side-offset="4">
            <!-- Loading -->
            <p v-if="envFromCache.get(envFromCacheKey(src.type, src.name))?.loading" class="env-popover-hint">
              Loading keys...
            </p>
            <!-- Error -->
            <p v-else-if="envFromCache.get(envFromCacheKey(src.type, src.name))?.error" class="env-popover-error">
              {{ envFromCache.get(envFromCacheKey(src.type, src.name))?.error }}
            </p>
            <!-- Keys table -->
            <div v-else class="env-popover-list">
              <div
                v-for="entry in envFromCache.get(envFromCacheKey(src.type, src.name))?.entries ?? []"
                :key="entry.key"
                class="env-popover-row"
                :title="entry.value !== undefined ? `${entry.key}=${entry.value}` : entry.key"
              >
                <span class="env-popover-name">{{ entry.key }}</span>
                <span v-if="entry.value !== undefined" class="env-popover-value">{{ entry.value }}</span>
                <span v-else class="env-popover-source">(secret)</span>
                <button
                  type="button"
                  class="env-copy-btn"
                  :title="`Copy ${entry.key}`"
                  @click.stop="copyValue(`envfrom-${entry.key}`, entry.value !== undefined ? `${entry.key}=${entry.value}` : entry.key)"
                >
                  <Check v-if="isCopied(`envfrom-${entry.key}`)" class="size-3 text-status-success" />
                  <Copy v-else class="size-3" />
                </button>
              </div>
            </div>
          </PopoverContent>
        </Popover>
      </div>
    </template>

    <!-- Zone 7: Probes (conditional) -->
    <template v-if="container.probes">
      <div class="card-divider" />
      <div class="chips-row">
        <span class="chips-label">Probes</span>
        <Popover v-if="container.probes.liveness">
          <PopoverTrigger as-child>
            <button
              type="button"
              :class="['chip', 'chip--clickable', probeChipClass(container.probes.liveness.type)]"
            >
              liveness: {{ container.probes.liveness.type }} {{ container.probes.liveness.target }}
            </button>
          </PopoverTrigger>
          <PopoverContent class="w-auto max-w-[320px]" align="start" :side-offset="4">
            <ProbePopoverContent label="Liveness Probe" :probe="container.probes.liveness" />
          </PopoverContent>
        </Popover>

        <Popover v-if="container.probes.readiness">
          <PopoverTrigger as-child>
            <button
              type="button"
              :class="['chip', 'chip--clickable', probeChipClass(container.probes.readiness.type)]"
            >
              readiness: {{ container.probes.readiness.type }} {{ container.probes.readiness.target }}
            </button>
          </PopoverTrigger>
          <PopoverContent class="w-auto max-w-[320px]" align="start" :side-offset="4">
            <ProbePopoverContent label="Readiness Probe" :probe="container.probes.readiness" />
          </PopoverContent>
        </Popover>

        <Popover v-if="container.probes.startup">
          <PopoverTrigger as-child>
            <button
              type="button"
              :class="['chip', 'chip--clickable', probeChipClass(container.probes.startup.type)]"
            >
              startup: {{ container.probes.startup.type }} {{ container.probes.startup.target }}
            </button>
          </PopoverTrigger>
          <PopoverContent class="w-auto max-w-[320px]" align="start" :side-offset="4">
            <ProbePopoverContent label="Startup Probe" :probe="container.probes.startup" />
          </PopoverContent>
        </Popover>
      </div>
    </template>
  </div>
</template>

<script setup lang="ts">
/**
 * ContainerCard — Full per-container detail card for ContainerCardsSection.
 *
 * Layout zones separated by light dividers:
 * 1. Header (name + state badge)
 * 2. Status (image, state, ready/restarts)
 * 3. Resources (CPU/Mem bars — usage/request, limits below)
 * 4. Ports (port chips)
 * 5. Mounts (clickable chips colored by volume type; popover with mountPath/ro-rw/subPath)
 * 6. Env (inline env count + envFrom ConfigMap/Secret chips)
 * 7. Probes (liveness/readiness/startup chips with timing popover)
 *
 * Zones 3-7 are conditional — hidden when no data.
 */
import { computed, ref } from 'vue'
import { Bug, Copy, Check, SquareTerminal, ArrowRight } from 'lucide-vue-next'
import { useResourceActions } from '@/services/resourceActions'
import { Popover, PopoverTrigger, PopoverContent } from '@/components/ui/popover'
import { useSectionCopy } from '@/composables/useSectionCopy'
import { useEnvFromFetch } from '@/composables/useEnvFromFetch'
import ProbePopoverContent from './ProbePopoverContent.vue'
import type { ContainerStatusEntry, ContainerEnvFromSource } from '@/utils/parseContainerStatus'
import { volumeTypeChipClass } from '@/utils/parseVolumeUtils'
import { probeChipClass, pullPolicyChipClass } from '@/utils/containerChipClasses'
import { getContainerKindMeta } from '@/utils/containerKindMeta'
import { formatRelativeTime } from '@/utils/formatRelativeTime'
import { parseCpuValue, parseMemValue, formatCpuSmart, formatMemHuman } from '@/lib/k8sResourceParsers'
import { useResourceNavigation } from '@/composables/useResourceNavigation'

const props = defineProps<{
  container: ContainerStatusEntry
  clusterId: string
  namespace?: string
  podName: string  // Needed for exec ResourceRef
}>()

const kindMeta = computed(() => getContainerKindMeta(props.container.kind))

const { copyValue, isCopied } = useSectionCopy()
const { envFromCache, cacheKey: envFromCacheKey, handleEnvFromOpen: _handleEnvFromOpen } = useEnvFromFetch(
  () => props.clusterId,
  () => props.namespace,
)

function handleEnvFromOpen(src: ContainerEnvFromSource, open: boolean): void {
  _handleEnvFromOpen(src.type, src.name, src.prefix, open)
}

const { navigateTo } = useResourceNavigation()

function navigateToEnvFrom(src: { type: string; name: string }) {
  const kind = src.type === 'ConfigMap' ? 'ConfigMap' : 'Secret'
  navigateTo({
    kind,
    name: src.name,
    namespace: props.namespace,
  })
}

function envFullValue(ev: { name: string; value?: string; source?: string }): string {
  if (ev.value !== undefined) return `${ev.name}=${ev.value}`
  if (ev.source) return `${ev.name} → ${ev.source}`
  return ev.name
}

function mountChipClass(volumeType: string | undefined): string {
  return volumeTypeChipClass(volumeType ?? '')
}

// --- Pull policy badge class ---
const pullPolicyClass = computed((): string => pullPolicyChipClass(props.container.imagePullPolicy))

// A long image name is cut to one line; a click shows it whole. A drag that
// selects the name to copy it is not such a click.
const imageExpanded = ref(false)
function toggleImage(): void {
  if (window.getSelection()?.toString()) return
  imageExpanded.value = !imageExpanded.value
}

// --- Exec and Debug buttons ---
const resourceActions = useResourceActions()

function runAction(actionId: 'action.exec' | 'action.debug') {
  resourceActions.executeActionById(actionId, [{
    clusterId: props.clusterId,
    kind: 'pods',
    name: props.podName,
    namespace: props.namespace ?? '',
    container: props.container.name,
  }])
}
const handleExec = () => runAction('action.exec')
const handleDebug = () => runAction('action.debug')

const canExec = computed(() => props.container.state === 'running')
// A failing container too: that is what is debugged. Not a debug container
// itself, nor an init container that has done its work.
const canDebug = computed(() => props.container.kind !== 'ephemeral'
  && !(props.container.kind === 'init' && props.container.state === 'terminated' && props.container.exitCode === 0))

// --- State badge text: show reason (e.g. CrashLoopBackOff) instead of "waiting" when available ---
const stateBadgeText = computed(() => {
  const c = props.container
  if (c.state === 'waiting' && c.stateDetail) return c.stateDetail
  return c.state
})

// --- State badge class ---
const stateBadgeClass = computed(() => {
  switch (props.container.state) {
    case 'running':    return 'badge-running'
    case 'waiting':    return 'badge-waiting'
    case 'terminated': return 'badge-terminated'
    default:           return 'badge-unknown'
  }
})

// --- State detail line ---
const stateDetailLine = computed((): string | null => {
  const c = props.container
  switch (c.state) {
    case 'running':
      return c.startedAt ? `Running since ${formatRelativeTime(c.startedAt)}` : 'Running'
    case 'waiting': {
      const parts = ['Waiting']
      if (c.stateDetail) parts.push(`\u2014 ${c.stateDetail}`)
      return parts.join(' ')
    }
    case 'terminated': {
      const parts = ['Terminated']
      if (c.stateDetail) parts.push(`\u2014 ${c.stateDetail}`)
      if (c.exitCode !== undefined) parts.push(`(exit ${c.exitCode})`)
      if (c.signal !== undefined) parts.push(`signal ${c.signal}`)
      if (c.finishedAt) parts.push(formatRelativeTime(c.finishedAt))
      return parts.join(' ')
    }
    default:
      return null
  }
})

// --- Message text ---
const messageText = computed((): string | null => {
  return props.container.message || null
})

// --- Last restart line ---
const lastRestartLine = computed((): string | null => {
  const c = props.container
  if (c.restartCount === 0 || !c.lastState) return null
  if (c.lastState.state !== 'terminated') return null

  const parts = ['Last:']
  if (c.lastState.reason) parts.push(c.lastState.reason)
  if (c.lastState.exitCode !== undefined) parts.push(`(exit ${c.lastState.exitCode})`)
  if (c.lastState.signal !== undefined) parts.push(`signal ${c.lastState.signal}`)
  if (c.lastState.finishedAt) parts.push(formatRelativeTime(c.lastState.finishedAt))
  return parts.join(' ')
})

// --- Port list ---
const portList = computed((): string[] => {
  const ports = props.container.ports
  if (!ports?.length) return []
  return ports.map(p => `${p.containerPort}/${p.protocol}`)
})

// --- Resource bar helper (usage/request ratio, like MetricBarCell) ---
interface BarData {
  fillPercent: number
  barColor: string
  isOvercommit: boolean
  usageText: string
  requestText?: string
  limitText?: string
}

function buildBar(
  usageRaw: string | undefined,
  requestRaw: string | undefined,
  limitRaw: string | undefined,
  parser: (v: string) => number | null,
  formatter: (v: string) => string,
): BarData | null {
  if (!usageRaw) return null
  const usageNum = parser(usageRaw)
  if (usageNum === null) return null

  const reqNum = requestRaw ? parser(requestRaw) : null
  const hasRequest = reqNum !== null && reqNum > 0

  const ratio = hasRequest ? usageNum / reqNum : 0
  const fillPercent = hasRequest ? Math.min(ratio * 100, 100) : 0
  const isOvercommit = hasRequest && ratio > 1

  // Color thresholds match metricBarUtils.ts (getNsBarColor / getMetricBarColor).
  // If thresholds change there, update here too.
  let barColor: string
  if (!hasRequest) barColor = 'var(--muted-foreground)'
  else if (ratio >= 0.95) barColor = 'var(--status-error)'
  else if (ratio >= 0.8) barColor = 'var(--status-warning)'
  else barColor = 'var(--status-success)'

  return {
    fillPercent,
    barColor,
    isOvercommit,
    usageText: formatter(usageRaw),
    requestText: hasRequest ? formatter(requestRaw!) : undefined,
    limitText: limitRaw ? formatter(limitRaw) : undefined,
  }
}

const cpuBar = computed((): BarData | null => {
  const r = props.container.resources
  return buildBar(props.container.cpuUsage, r?.cpuRequest, r?.cpuLimit, parseCpuValue, formatCpuSmart)
})

const memBar = computed((): BarData | null => {
  const r = props.container.resources
  return buildBar(props.container.memoryUsage, r?.memRequest, r?.memLimit, parseMemValue, formatMemHuman)
})

// --- Text-only fallback ---
const cpuTextOnly = computed((): string | null => {
  if (cpuBar.value) return null
  const r = props.container.resources
  if (!r) return null
  const parts: string[] = []
  if (r.cpuRequest) parts.push(`req: ${formatCpuSmart(r.cpuRequest)}`)
  if (r.cpuLimit) parts.push(`limit: ${formatCpuSmart(r.cpuLimit)}`)
  return parts.length > 0 ? `CPU ${parts.join(' / ')}` : null
})

const memTextOnly = computed((): string | null => {
  if (memBar.value) return null
  const r = props.container.resources
  if (!r) return null
  const parts: string[] = []
  if (r.memRequest) parts.push(`req: ${formatMemHuman(r.memRequest)}`)
  if (r.memLimit) parts.push(`limit: ${formatMemHuman(r.memLimit)}`)
  return parts.length > 0 ? `Mem ${parts.join(' / ')}` : null
})
</script>

<style scoped>
@import '@/styles/bar-base.css';

.container-card {
  border: 1px solid var(--border);
  border-radius: 0.375rem;
  padding: 0.5rem 0.75rem;
  display: flex;
  flex-direction: column;
  gap: 0.25rem;
}

/* .card-divider, .chips-row, .chips-label, .chip variants — globals.css @layer components */

.container-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 0.5rem;
}

.container-name-row {
  display: flex;
  align-items: center;
  gap: 0.375rem;
  min-width: 0;
}

.container-header-actions {
  display: flex;
  align-items: center;
  gap: 0.375rem;
}

.exec-btn {
  display: flex;
  align-items: center;
  justify-content: center;
  padding: 0.125rem;
  border-radius: 0.25rem;
  color: var(--muted-foreground);
  background: transparent;
  border: none;
  cursor: pointer;
  transition: color 0.15s, background-color 0.15s;
}

.exec-btn:hover {
  color: var(--foreground);
  background: var(--muted);
}

.container-name {
  font-weight: 500;
  font-size: 0.875rem;
}

/* .kind-label — globals.css @layer components */

.container-image-row {
  display: flex;
  align-items: center;
  gap: 0.375rem;
  min-width: 0;
}

.container-image {
  font-size: 0.75rem;
  color: var(--muted-foreground);
  margin: 0;
  font-family: ui-monospace, monospace;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  cursor: pointer;
}

/* An image name has no spaces to break at: break it anywhere. */
.container-image-row--expanded {
  align-items: flex-start;
}

.container-image-row--expanded .container-image {
  white-space: normal;
  overflow-wrap: anywhere;
}

/* State badge */
.state-badge {
  flex-shrink: 0;
  display: inline-flex;
  align-items: center;
  padding: 0.1rem 0.5rem;
  border-radius: 0.25rem;
  font-size: 0.7rem;
  font-weight: 500;
  text-transform: capitalize;
}

.badge-running    { background: color-mix(in oklch, var(--status-success) 15%, transparent); color: var(--status-success); }
.badge-waiting    { background: color-mix(in oklch, var(--status-warning) 15%, transparent); color: var(--status-warning); }
.badge-terminated { background: color-mix(in oklch, var(--status-error) 15%, transparent); color: var(--status-error); }
.badge-unknown    { background: color-mix(in oklch, var(--muted-foreground) 15%, transparent); color: var(--muted-foreground); }

/* Informational text lines */
.detail-line {
  font-size: 0.75rem;
  color: var(--muted-foreground);
  margin: 0;
}

.detail-line--warn {
  color: var(--status-warning);
}

.detail-line--message {
  display: -webkit-box;
  -webkit-line-clamp: 2;
  -webkit-box-orient: vertical;
  overflow: hidden;
  word-break: break-word;
}

/* Ready + Restarts row */
.meta-row {
  display: flex;
  align-items: center;
  gap: 0.375rem;
  font-size: 0.75rem;
}

.meta-item {
  color: var(--muted-foreground);
}

.meta-separator {
  color: var(--border);
}

.meta-last-restart {
  color: var(--foreground);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  min-width: 0;
}

/* Resource bars — CPU and Mem side by side */
.resource-bars {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: 0.375rem;
}

.resource-cell {
  display: flex;
  flex-direction: column;
  gap: 0.125rem;
}

.resource-row {
  display: flex;
  align-items: center;
  gap: 0.25rem;
}

.resource-label {
  font-size: 0.7rem;
  font-weight: 500;
  color: var(--foreground);
  flex-shrink: 0;
}

.limit-label {
  font-family: ui-monospace, monospace;
  font-size: 0.6rem;
  color: var(--muted-foreground);
  opacity: 0.6;
  padding-left: 0.25rem;
}

.resource-text {
  display: flex;
  flex-direction: column;
  gap: 0.125rem;
}

/* .mount-popover, .mount-popover-*, .mount-badge-* — globals.css @layer components */

/* Env popover */
.env-popover-list {
  display: grid;
  grid-template-columns: auto 1fr auto;
  gap: 0.125rem 0.5rem;
  max-height: 300px;
  overflow-y: auto;
  font-size: 0.7rem;
  font-family: ui-monospace, monospace;
  line-height: 1.4;
}

.env-popover-row {
  display: grid;
  grid-template-columns: subgrid;
  grid-column: 1 / -1;
  align-items: baseline;
  padding: 0.1rem 0.125rem;
  border-radius: 0.125rem;
}

.env-popover-row:hover {
  background: var(--muted);
}

.env-popover-name {
  color: var(--muted-foreground);
  white-space: nowrap;
}

.env-popover-value {
  color: var(--status-success);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  cursor: default;
}

.env-popover-value:hover {
  white-space: normal;
  word-break: break-all;
}

.env-popover-source {
  color: var(--status-info);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  cursor: default;
}

.env-popover-source:hover {
  white-space: normal;
  word-break: break-all;
}

.env-copy-btn {
  background: none;
  border: none;
  padding: 0;
  cursor: pointer;
  color: var(--muted-foreground);
  opacity: 0;
  transition: opacity 0.15s;
}

.env-popover-row:hover .env-copy-btn {
  opacity: 1;
}

.env-popover-info {
  font-size: 0.75rem;
  margin: 0;
  color: var(--foreground);
}

.env-popover-hint {
  font-size: 0.7rem;
  margin: 0;
  color: var(--muted-foreground);
  font-style: italic;
}

.env-popover-error {
  font-size: 0.7rem;
  margin: 0;
  color: var(--status-error);
}

.envfrom-nav-icon {
  display: inline-flex;
  align-items: center;
  margin-left: 0.25rem;
  opacity: 0;
  cursor: pointer;
  color: var(--primary);
  transition: opacity 0.15s;
}
.chip--clickable:hover .envfrom-nav-icon {
  opacity: 1;
}
</style>
