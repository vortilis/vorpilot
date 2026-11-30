<template>
  <!--
    TemplateContainerCard — Informational container card for pod template spec.
    No live data (no state, ready, restarts, metrics). Static spec only.
  -->
  <div class="tpl-card">

    <!-- Name -->
    <div class="tpl-card-name-row">
      <component :is="kindMeta.icon" :class="['size-3.5', kindMeta.colorClass]" />
      <span class="tpl-card-name">{{ container.name }}</span>
      <span :class="['kind-label', kindMeta.colorClass]">{{ kindMeta.label }}</span>
    </div>

    <div class="card-divider" />

    <!-- Image + pullPolicy -->
    <div class="tpl-card-image-row">
      <p class="tpl-card-image" :title="container.image">{{ container.image }}</p>
      <span
        v-if="container.imagePullPolicy"
        :class="['pull-policy-badge', pullPolicyClass]"
      >{{ container.imagePullPolicy }}</span>
    </div>

    <!-- Resources (text only — no live usage) -->
    <template v-if="container.resources">
      <div class="card-divider" />
      <div class="tpl-resources">
        <span v-if="container.resources.cpuRequest || container.resources.cpuLimit" class="tpl-resource-line">
          <span class="tpl-resource-label">CPU</span>
          <span v-if="container.resources.cpuRequest" class="tpl-resource-value">req: {{ formatCpuSmart(container.resources.cpuRequest) }}</span>
          <span v-if="container.resources.cpuRequest && container.resources.cpuLimit" class="tpl-resource-sep">/</span>
          <span v-if="container.resources.cpuLimit" class="tpl-resource-value">limit: {{ formatCpuSmart(container.resources.cpuLimit) }}</span>
        </span>
        <span v-if="container.resources.memRequest || container.resources.memLimit" class="tpl-resource-line">
          <span class="tpl-resource-label">Mem</span>
          <span v-if="container.resources.memRequest" class="tpl-resource-value">req: {{ formatMemHuman(container.resources.memRequest) }}</span>
          <span v-if="container.resources.memRequest && container.resources.memLimit" class="tpl-resource-sep">/</span>
          <span v-if="container.resources.memLimit" class="tpl-resource-value">limit: {{ formatMemHuman(container.resources.memLimit) }}</span>
        </span>
      </div>
    </template>

    <!-- Ports -->
    <template v-if="portList.length > 0">
      <div class="card-divider" />
      <div class="chips-row">
        <span class="chips-label">Ports</span>
        <span v-for="p in portList" :key="p" class="chip chip--port">{{ p }}</span>
      </div>
    </template>

    <!-- Mounts -->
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

    <!-- Env -->
    <template v-if="container.envVars.length > 0 || container.envFrom.length > 0">
      <div class="card-divider" />
      <div class="chips-row">
        <span class="chips-label">Env</span>
        <!-- Inline env vars chip with popover showing actual vars -->
        <Popover v-if="container.envVars.length > 0">
          <PopoverTrigger as-child>
            <button type="button" class="chip chip--env chip--clickable">
              env: {{ container.envVars.length }} vars
            </button>
          </PopoverTrigger>
          <PopoverContent class="w-auto max-w-[760px]" align="start" :side-offset="4">
            <div class="tpl-popover-list">
              <div
                v-for="ev in container.envVars"
                :key="ev.name"
                class="tpl-popover-row"
                :title="ev.value !== undefined ? `${ev.name}=${ev.value}` : `${ev.name} → ${ev.source ?? ''}`"
              >
                <span class="tpl-popover-name">{{ ev.name }}</span>
                <span v-if="ev.value !== undefined" class="tpl-popover-value">{{ ev.value || '(empty)' }}</span>
                <span v-else-if="ev.source" class="tpl-popover-source">{{ ev.source }}</span>
              </div>
            </div>
          </PopoverContent>
        </Popover>

        <!-- EnvFrom chips with lazy-loaded popover -->
        <Popover
          v-for="src in container.envFrom"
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
            <p v-if="envFromCache.get(cacheKey(src.type, src.name))?.loading" class="tpl-popover-hint">Loading keys...</p>
            <p v-else-if="envFromCache.get(cacheKey(src.type, src.name))?.error" class="tpl-popover-error">
              {{ envFromCache.get(cacheKey(src.type, src.name))?.error }}
            </p>
            <div v-else class="tpl-popover-list">
              <div
                v-for="entry in envFromCache.get(cacheKey(src.type, src.name))?.entries ?? []"
                :key="entry.key"
                class="tpl-popover-row"
                :title="entry.value !== undefined ? `${entry.key}=${entry.value}` : entry.key"
              >
                <span class="tpl-popover-name">{{ entry.key }}</span>
                <span v-if="entry.value !== undefined" class="tpl-popover-value">{{ entry.value }}</span>
                <span v-else class="tpl-popover-source">(secret)</span>
              </div>
            </div>
          </PopoverContent>
        </Popover>
      </div>
    </template>

    <!-- Probes (conditional) -->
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
 * TemplateContainerCard — Informational container card for workload pod templates.
 *
 * Shows: name, image, spec resources (text), ports, volume mount chips with popover, env chips with lazy envFrom popover.
 * No live data — no state badge, ready/restarts, metrics bars.
 * Used by TemplateContainersSection for Deployment, StatefulSet, DaemonSet, etc.
 *
 * EnvFrom popover fetches ConfigMap/Secret keys lazily on click (same as ContainerCard).
 */
import { computed } from 'vue'
import { ArrowRight } from 'lucide-vue-next'
import { useResourceNavigation } from '@/composables/useResourceNavigation'
import { Popover, PopoverTrigger, PopoverContent } from '@/components/ui/popover'
import { useEnvFromFetch } from '@/composables/useEnvFromFetch'
import { formatCpuSmart, formatMemHuman } from '@/lib/k8sResourceParsers'
import { volumeTypeChipClass } from '@/utils/parseVolumeUtils'
import { probeChipClass, pullPolicyChipClass } from '@/utils/containerChipClasses'
import { getContainerKindMeta } from '@/utils/containerKindMeta'
import ProbePopoverContent from './ProbePopoverContent.vue'
import type { TemplateContainer, TemplateContainerEnvFrom } from './TemplateContainersSection.vue'

const props = defineProps<{
  container: TemplateContainer
  clusterId: string
  namespace?: string
}>()

const kindMeta = computed(() => getContainerKindMeta(props.container.kind))

const { envFromCache, cacheKey, handleEnvFromOpen: _handleEnvFromOpen } = useEnvFromFetch(
  () => props.clusterId,
  () => props.namespace,
)

const { navigateTo } = useResourceNavigation()

function navigateToEnvFrom(src: { type: string; name: string }) {
  const kind = src.type === 'ConfigMap' ? 'ConfigMap' : 'Secret'
  navigateTo({
    kind,
    name: src.name,
    namespace: props.namespace,
  })
}

// --- Ports ---
const portList = computed((): string[] => {
  if (!props.container.ports?.length) return []
  return props.container.ports.map(p => `${p.containerPort}/${p.protocol}`)
})

function handleEnvFromOpen(src: TemplateContainerEnvFrom, open: boolean): void {
  _handleEnvFromOpen(src.type, src.name, src.prefix, open)
}

function mountChipClass(volumeType: string | undefined): string {
  return volumeTypeChipClass(volumeType ?? '')
}

const pullPolicyClass = computed((): string => pullPolicyChipClass(props.container.imagePullPolicy))
</script>

<style scoped>
/* .card-divider, .chips-row, .chip variants — globals.css @layer components */

.tpl-card {
  border: 1px solid var(--border);
  border-radius: 0.375rem;
  padding: 0.5rem 0.75rem;
  display: flex;
  flex-direction: column;
  gap: 0.25rem;
}

.tpl-card-name-row {
  display: flex;
  align-items: center;
  gap: 0.375rem;
  min-width: 0;
}

.tpl-card-name {
  font-weight: 500;
  font-size: 0.875rem;
}

/* .kind-label — globals.css @layer components */

.tpl-card-image-row {
  display: flex;
  align-items: center;
  gap: 0.375rem;
  min-width: 0;
}

.tpl-card-image {
  font-size: 0.75rem;
  color: var(--muted-foreground);
  margin: 0;
  font-family: ui-monospace, monospace;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.tpl-resources {
  display: flex;
  gap: 1rem;
  flex-wrap: wrap;
}

.tpl-resource-line {
  font-size: 0.75rem;
  display: inline-flex;
  gap: 0.25rem;
}

.tpl-resource-label {
  color: var(--foreground);
  font-weight: 500;
}

.tpl-resource-value {
  color: var(--muted-foreground);
}

.tpl-resource-sep {
  color: var(--muted-foreground);
  opacity: 0.5;
}

/* .mount-popover, .mount-popover-*, .mount-badge-* — globals.css @layer components */

/* EnvFrom popover */
.tpl-popover-hint {
  font-size: 0.7rem;
  margin: 0;
  color: var(--muted-foreground);
  font-style: italic;
}

.tpl-popover-error {
  font-size: 0.7rem;
  margin: 0;
  color: var(--status-error);
}

.tpl-popover-list {
  display: grid;
  grid-template-columns: auto 1fr;
  gap: 0.125rem 0.5rem;
  max-height: 300px;
  overflow-y: auto;
  font-size: 0.7rem;
  font-family: ui-monospace, monospace;
  line-height: 1.4;
}

.tpl-popover-row {
  display: grid;
  grid-template-columns: subgrid;
  grid-column: 1 / -1;
  align-items: baseline;
  padding: 0.1rem 0.125rem;
  border-radius: 0.125rem;
}

.tpl-popover-row:hover {
  background: var(--muted);
}

.tpl-popover-name {
  color: var(--muted-foreground);
  white-space: nowrap;
}

.tpl-popover-value {
  color: var(--status-success);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  cursor: default;
}

.tpl-popover-value:hover {
  white-space: normal;
  word-break: break-all;
}

.tpl-popover-source {
  color: var(--status-info);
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
