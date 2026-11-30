<template>
  <fieldset v-if="vcts.length > 0" class="section-card">
    <legend class="section-title">Volume Claim Templates</legend>

    <table class="detail-table">
      <thead>
        <tr>
          <th class="detail-th">Name</th>
          <th class="detail-th">Storage Class</th>
          <th class="detail-th">Access Modes</th>
          <th class="detail-th">Storage</th>
        </tr>
      </thead>
      <tbody>
        <tr v-for="vct in vcts" :key="vct.name" class="detail-row">
          <td class="detail-td vct-mono">{{ vct.name }}</td>
          <td class="detail-td text-muted-foreground">
            <ResourceRefLink :link="vct.storageClass ? { kind: 'StorageClass', name: vct.storageClass } : null">
              {{ vct.storageClass || '—' }}
            </ResourceRefLink>
          </td>
          <td class="detail-td">
            <div class="chips-row">
              <span
                v-for="mode in vct.accessModes"
                :key="mode"
                class="chip chip--port"
              >
                {{ mode }}
              </span>
            </div>
          </td>
          <td class="detail-td vct-mono">{{ vct.storage || '—' }}</td>
        </tr>
      </tbody>
    </table>
  </fieldset>
</template>

<script setup lang="ts">
/**
 * VolumeClaimTemplatesSection - VolumeClaimTemplate table for StatefulSet.
 *
 * Always reads from resource.spec.volumeClaimTemplates (no envSource needed).
 * Self-hides when array is absent or empty.
 * Parent guard: v-if="hasSection('volume-claim-templates')"
 */
import { computed } from 'vue'
import ResourceRefLink from '@/components/ResourceRefLink.vue'
import type { ParsedResource } from '@/composables/useResourceDetail'
import { parseVolumeClaimTemplates } from '@/utils/parseVolumeUtils'

const props = defineProps<{
  resource: ParsedResource
}>()

const vcts = computed(() => {
  const spec = props.resource.spec as Record<string, unknown> | undefined
  if (!spec) return []
  return parseVolumeClaimTemplates(spec)
})
</script>

<style scoped>
/* .section-card, .section-title, .detail-table, .detail-th, .detail-td, .detail-row — globals.css */
.vct-mono { font-family: ui-monospace, monospace; }
</style>
