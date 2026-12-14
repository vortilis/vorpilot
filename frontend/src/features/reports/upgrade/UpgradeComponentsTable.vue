<!--
  UpgradeComponentsTable — the components the upgrade check recognised (EKS
  add-ons, third-party components) and how each fares on the way to the picked
  target: its version, how it was installed, the version EKS installs by
  default now (only when some component has one), and what to do (with no
  target, only what is there). Each title links to the page its compatibility
  data comes from. A note on the version says why it could not be read, or
  where it was read from when not the image.
-->
<script setup lang="ts">
import { computed } from 'vue'
import { ExternalLink } from 'lucide-vue-next'
import type { UpgradeComponent, UpgradeComponentStatus } from '@/services/adapters/types-upgrade'
import { openExternal } from '@/utils/openExternal'
import { COMPONENT_STATUS_LABELS, INSTALL_LABELS, componentView } from './upgradeView'

const props = defineProps<{ components: UpgradeComponent[]; target: string | null }>()

const rows = computed(() => props.components.map((c) => componentView(c, props.target)))
const hasDefaults = computed(() => props.components.some((c) => c.defaultVersion))

/** Only an https page is linked: a middle click opens the href itself. */
function isPage(source: string): boolean {
  return /^https:\/\/\S+$/.test(source)
}

const TONES: Record<UpgradeComponentStatus, string> = {
  'ok': 'text-status-success',
  'update': 'text-status-warning',
  'incompatible': 'text-status-error',
  'not-declared': 'text-status-warning',
  'unknown': 'text-muted-foreground',
}
</script>

<template>
  <table class="detail-table" data-testid="upgrade-components">
    <thead>
      <tr>
        <th class="detail-th">Component</th>
        <th class="detail-th">Version</th>
        <th class="detail-th">Installed as</th>
        <th v-if="hasDefaults" class="detail-th">Default now</th>
        <th v-if="target" class="detail-th">For {{ target }}</th>
        <th v-if="target" class="detail-th">Action</th>
      </tr>
    </thead>
    <tbody>
      <tr v-for="row in rows" :key="row.component.id" class="detail-row" :data-component="row.component.id">
        <td class="detail-td font-medium">
          {{ row.component.title }}
          <a
            v-if="isPage(row.component.source)"
            :href="row.component.source"
            target="_blank"
            rel="noopener noreferrer"
            class="ml-1 inline-flex align-middle text-muted-foreground hover:text-foreground"
            :title="`Compatibility data: ${row.component.source}`"
            :aria-label="`${row.component.title} compatibility data`"
            data-testid="upgrade-component-source"
            @click.prevent="openExternal(row.component.source)"
          ><ExternalLink class="size-3" /></a>
        </td>
        <td class="detail-td font-mono text-xs" :title="row.component.image">
          <span v-if="row.component.version">{{ row.component.version }}</span>
          <span v-else class="font-sans text-muted-foreground">unknown</span>
          <span v-if="row.component.versionNote" class="block font-sans text-muted-foreground">{{ row.component.versionNote }}</span>
        </td>
        <td class="detail-td text-muted-foreground">
          {{ INSTALL_LABELS[row.component.install] }}<template v-if="row.component.helmRelease"> {{ row.component.helmRelease }}</template>
        </td>
        <td v-if="hasDefaults" class="detail-td font-mono text-xs text-muted-foreground">{{ row.component.defaultVersion || '—' }}</td>
        <td v-if="target" class="detail-td text-xs font-medium" :class="row.status ? TONES[row.status] : ''">
          {{ row.status ? COMPONENT_STATUS_LABELS[row.status] : '—' }}
        </td>
        <td v-if="target" class="detail-td text-xs text-muted-foreground">{{ row.action }}</td>
      </tr>
    </tbody>
  </table>
</template>
