<template>
  <fieldset v-if="hasEnv" class="section-card">
    <legend class="section-title">{{ sectionTitle }}</legend>

    <div
      v-for="container in parsedContainers"
      :key="`${container.containerType}-${container.containerName}`"
      class="container-group"
    >
      <!-- Container header -->
      <div class="container-header">
        <span class="container-name">{{ container.containerName }}</span>
        <span v-if="container.containerType === 'init'" class="container-badge badge-init">init</span>
        <span v-if="container.containerType === 'ephemeral'" class="container-badge badge-ephemeral">ephemeral</span>
      </div>

      <!-- Env vars table -->
      <div class="env-rows">
        <div
          v-for="(envVar, idx) in container.envVars"
          :key="`${envVar.name}-${idx}`"
          class="env-row"
        >
          <span class="env-name">{{ envVar.name || '' }}</span>
          <ResourceRefLink :link="resolveEnvRef(envVar.source, envVar.displayValue, namespace)">
            <span :class="['env-value', envValueClass(envVar.source)]">
              {{ envVar.displayValue }}
            </span>
          </ResourceRefLink>
        </div>
      </div>
    </div>
  </fieldset>
</template>

<script setup lang="ts">
/**
 * EnvSection - Environment variables per container
 *
 * Parses env from manifest using parseContainerEnvs() utility.
 * Groups env vars by container (init → regular → ephemeral order).
 * Hides itself when no env vars found (v-if on root fieldset).
 *
 * Does NOT resolve Secret values — shows ref name/key only.
 * envFrom entries shown as "from ConfigMap/Secret X" without individual keys.
 */
import { computed } from 'vue'
import ResourceRefLink from '@/components/ResourceRefLink.vue'
import { resolveEnvRef } from '@/utils/resourceLinkRegistry'
import type { ParsedResource } from '@/composables/useResourceDetail'
import type { EnvSource } from '@/config/detailDescriptorConfig'
import type { EnvVarSource } from '@/utils/parseContainerEnvs'
import { parseContainerEnvs } from '@/utils/parseContainerEnvs'

const props = defineProps<{
  resource: ParsedResource
  envSource: EnvSource
}>()

const namespace = computed(() => props.resource.metadata.namespace)

const parsedContainers = computed(() =>
  parseContainerEnvs(props.resource, props.envSource)
)

const hasEnv = computed(() => parsedContainers.value.length > 0)

const sectionTitle = computed(() => {
  if (props.envSource === 'podTemplate' || props.envSource === 'cronJobTemplate') {
    return 'Environment Variables (Pod Template)'
  }
  return 'Environment Variables'
})

function envValueClass(source: EnvVarSource): string {
  switch (source) {
    case 'configMap':
    case 'envFrom-configMap':
      return 'env-source-configmap'
    case 'secret':
    case 'envFrom-secret':
      return 'env-source-secret'
    case 'fieldRef':
    case 'resourceFieldRef':
      return 'env-source-ref'
    default:
      return ''
  }
}
</script>

<style scoped>
/* .section-card, .section-title provided by globals.css @layer components */

.container-group {
  margin-bottom: 0.75rem;
}

.container-group:last-child {
  margin-bottom: 0;
}

.container-header {
  display: flex;
  align-items: center;
  gap: 0.375rem;
  margin-bottom: 0.25rem;
  padding-bottom: 0.25rem;
  border-bottom: 1px solid var(--border);
}

.container-name {
  font-size: 0.8rem;
  font-weight: 500;
  font-family: ui-monospace, monospace;
  color: var(--foreground);
}

.container-badge {
  font-size: 0.65rem;
  padding: 0.1rem 0.375rem;
  border-radius: 0.25rem;
  font-weight: 500;
}

.badge-init {
  background: color-mix(in oklch, var(--status-info) 15%, transparent);
  color: var(--status-info);
}

.badge-ephemeral {
  background: color-mix(in oklch, var(--status-warning) 15%, transparent);
  color: var(--status-warning);
}

.env-rows {
  display: flex;
  flex-direction: column;
  gap: 0.125rem;
}

.env-row {
  display: flex;
  gap: 0.5rem;
  align-items: baseline;
  font-family: ui-monospace, monospace;
  font-size: 0.8rem;
  line-height: 1.5;
  padding: 0.1rem 0;
}

.env-name {
  color: var(--muted-foreground);
  min-width: 160px;
  flex-shrink: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.env-value {
  color: var(--foreground);
  word-break: break-all;
  flex: 1;
}

/* Source-type color variants */
.env-source-configmap {
  color: var(--status-info);
}

.env-source-secret {
  color: var(--status-warning);
}

.env-source-ref {
  color: var(--muted-foreground);
}
</style>
