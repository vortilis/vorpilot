<template>
  <fieldset v-if="volumes.length > 0" class="section-card">
    <legend class="section-title">Volumes</legend>

    <table class="detail-table">
      <thead>
        <tr>
          <th class="detail-th">Name</th>
          <th class="detail-th">Type</th>
          <th class="detail-th">Source</th>
        </tr>
      </thead>
      <tbody>
        <tr v-for="vol in volumes" :key="vol.name" class="detail-row">
          <td class="detail-td vol-name">{{ vol.name }}</td>
          <td class="detail-td">
            <span :class="['chip', volumeTypeChipClass(vol.type)]">{{ vol.type }}</span>
          </td>
          <td class="detail-td">
            <!-- Complex types: clickable detail with popover -->
            <Popover v-if="vol.expandedDetails?.length">
              <PopoverTrigger as-child>
                <button type="button" class="vol-detail-btn">
                  {{ vol.detail }}
                  <ChevronDown class="vol-detail-icon" />
                </button>
              </PopoverTrigger>
              <PopoverContent class="w-auto max-w-[480px]" align="start" :side-offset="4">
                <div class="vol-popover">
                  <div
                    v-for="(item, i) in vol.expandedDetails"
                    :key="i"
                    class="vol-popover-row"
                  >
                    <span :class="['chip', 'chip--xs', sourceChipClass(item.type)]">{{ item.type }}</span>
                    <ResourceRefLink :link="resolveVolumeRef(item.type, item.label, namespace)">
                      <code class="vol-popover-label">{{ item.label }}</code>
                    </ResourceRefLink>
                    <span v-if="item.extra" class="vol-popover-extra">{{ item.extra }}</span>
                  </div>
                </div>
              </PopoverContent>
            </Popover>
            <!-- Simple types: plain text with optional navigation link -->
            <ResourceRefLink v-else :link="resolveVolumeRef(vol.type, vol.detail, namespace)">
              <span class="vol-detail text-muted-foreground">{{ vol.detail || '—' }}</span>
            </ResourceRefLink>
          </td>
        </tr>
      </tbody>
    </table>
  </fieldset>
</template>

<script setup lang="ts">
/**
 * VolumesSection - Parsed volumes list for Pod and workload pod templates.
 *
 * Resolves the pod-spec path via envSource (same mechanism as TemplateContainersSection).
 * Complex volume types (projected, configMap with items, secret with items, csi)
 * show a clickable Source with popover for expanded details.
 * Self-hides when no volumes are present.
 * Parent (GenericDetail) guards with: v-if="hasSection('volumes') && descriptor.envSource"
 */
import { computed } from 'vue'
import { ChevronDown } from 'lucide-vue-next'
import { Popover, PopoverTrigger, PopoverContent } from '@/components/ui/popover'
import ResourceRefLink from '@/components/ResourceRefLink.vue'
import { resolveVolumeRef } from '@/utils/resourceLinkRegistry'
import type { ParsedResource } from '@/composables/useResourceDetail'
import type { EnvSource } from '@/config/detailDescriptorConfig'
import { resolveTemplateSpec, parseVolumes, volumeTypeChipClass } from '@/utils/parseVolumeUtils'

const props = defineProps<{
  resource: ParsedResource
  envSource: EnvSource
}>()

const podSpec = computed(() => resolveTemplateSpec(props.resource, props.envSource))

const namespace = computed(() => props.resource.metadata.namespace)

const volumes = computed(() => {
  if (!podSpec.value) return []
  return parseVolumes(podSpec.value)
})

/** Chip class for source items inside popover */
function sourceChipClass(type: string): string {
  switch (type) {
    case 'configMap': return 'chip--env'
    case 'secret': return 'chip--secret'
    case 'serviceAccountToken': return 'chip--port'
    case 'downwardAPI': return 'chip--port'
    case 'key': return 'chip--port'
    case 'attr': return 'chip--port'
    default: return 'chip--port'
  }
}
</script>

<style scoped>
/* .section-card, .section-title, .detail-table, .detail-th, .detail-td, .detail-row, .chip — globals.css */

.vol-name {
  font-family: ui-monospace, monospace;
  color: var(--foreground);
}

.vol-detail {
  font-family: ui-monospace, monospace;
  font-size: 0.75rem;
}

.vol-detail-btn {
  background: none;
  border: none;
  padding: 0;
  cursor: pointer;
  display: inline-flex;
  align-items: center;
  gap: 0.25rem;
  font-family: ui-monospace, monospace;
  font-size: 0.75rem;
  color: var(--muted-foreground);
  text-decoration: underline;
  text-decoration-style: dotted;
  text-underline-offset: 2px;
}

.vol-detail-btn:hover {
  color: var(--foreground);
}

.vol-detail-icon {
  width: 0.75rem;
  height: 0.75rem;
  opacity: 0.5;
}

/* Popover content */
.vol-popover {
  display: flex;
  flex-direction: column;
  gap: 0.25rem;
  font-size: 0.75rem;
}

.vol-popover-row {
  display: flex;
  align-items: baseline;
  gap: 0.375rem;
}

.vol-popover-label {
  font-family: ui-monospace, monospace;
  color: var(--foreground);
}

.vol-popover-extra {
  color: var(--muted-foreground);
  font-size: 0.7rem;
}

/* Small chip variant for popover source types */
.chip--xs {
  font-size: 0.6rem;
  padding: 0 0.25rem;
}
</style>
