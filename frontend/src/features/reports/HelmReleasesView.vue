/**
 * HelmReleasesView - Helm releases report of the current cluster
 *
 * A table of the releases the user may see in one namespace or in all: the
 * latest revision of each, with status, chart and app versions. The namespace
 * is the app's ?ns=, set by the sidebar's selector or by the picker here (the
 * namespaces holding releases, with how many): Scout lists and reads only its
 * releases. The rows show at once from the Secrets' labels; the chart columns
 * fill in as each record is read (a pulsing cell until then). Read with the
 * user's own permissions: without access to Secrets the page says so, keeping
 * the picker (another namespace, or all). A user with access in only some
 * namespaces sees those, with a note. Click a row for the release page; its
 * menu also uninstalls. With chart sources configured, an Update column shows
 * the newest chart version above the installed one, and "Updates only"
 * narrows to those; Install chart finds a chart in the sources (and Artifact
 * Hub when on) and installs it. Loaded on open, on a namespace change, by
 * Refresh and after an uninstall or an install; not live.
 */
<script setup lang="ts">
import { computed, onUnmounted, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { MoreHorizontal, Package, PackagePlus, RefreshCw, ShieldOff, Trash2 } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu'
import ReportPageHeader from './components/ReportPageHeader.vue'
import HelmStatusBadge from './helm/HelmStatusBadge.vue'
import HelmPicker from './helm/HelmPicker.vue'
import HelmUninstallDialog from './helm/HelmUninstallDialog.vue'
import HelmInstallDialog from './helm/HelmInstallDialog.vue'
import { useHelmReleases } from './helm/useHelmReleases'
import { useHelmUpdates } from './helm/useHelmUpdates'
import { useHelmNamespaces } from './helm/useHelmNamespaces'
import { Checkbox } from '@/components/ui/checkbox'
import { shortAge } from './helm/helmView'
import type { HelmReleaseRef } from './helm/useHelmRelease'
import type { HelmReleaseSummary } from '@/services/adapters/types-helm'
import { useClusterDisplayName } from '@/lib/clusterDisplay'
import { useScoutClient } from '@/services/scoutClient'

const route = useRoute()
const router = useRouter()
const clusterName = useClusterDisplayName()
const clusterId = computed(() => route.params.cluster as string)
// Percent-encoded per project convention (cluster ids may hold reserved characters).
const clusterPath = computed(() => `/c/${encodeURIComponent(clusterId.value)}`)
// The report's namespace is the app's ?ns= ('' — every namespace), set by the
// sidebar's namespace selector and by the picker here: choosing one lists and
// reads only its releases.
const namespace = computed({
  get: () => (typeof route.query.ns === 'string' ? route.query.ns : ''),
  set: (value: string) => {
    void router.replace({ query: { ...route.query, ns: value || undefined } })
  },
})

const { data, loading, filling, listedAt, error, filter, releases, rows, statuses, load, isPending } = useHelmReleases(clusterId, namespace)
const updates = useHelmUpdates(releases, filling)
const { options: namespaceOptions } = useHelmNamespaces(clusterId, namespace, data, listedAt)
const updatesOnly = ref(false)
// "Updates only" narrows the filtered rows to releases with a newer chart.
const shownRows = computed(() => (updatesOnly.value ? rows.value.filter(row => !!updates.updateOf(row)?.latest) : rows.value))

const statusOptions = computed(() => [
  { value: '', label: 'All statuses' },
  ...statuses.value.map(status => ({ value: status, label: status })),
])

const denied = computed(() => error.value?.kind === 'denied')

function openRelease(row: HelmReleaseSummary) {
  router.push({
    name: 'helm-release',
    params: { cluster: clusterId.value, namespace: row.namespace, release: row.name },
  })
}

const client = useScoutClient()
const operationsSupported = !!client.planHelmOperation && !!client.runHelmOperation
const uninstallTarget = ref<HelmReleaseRef | null>(null)
const uninstallOpen = ref(false)

// Uninstalls started here keep their streams while the page lives.
const pageLife = new AbortController()
onUnmounted(() => pageLife.abort())

const installSupported = operationsSupported && !!client.searchHelmCharts && !!client.previewHelmInstall
const installOpen = ref(false)

function openUninstall(row: HelmReleaseSummary) {
  uninstallTarget.value = { cluster: clusterId.value, namespace: row.namespace, name: row.name }
  uninstallOpen.value = true
}
</script>

<template>
  <div class="h-full flex flex-col bg-background">
    <ReportPageHeader title="Helm Releases" :subtitle="clusterName(clusterId)" :fallback-route="() => clusterPath">
      <template #icon>
        <Package class="size-5 text-muted-foreground" />
      </template>
      <template #actions>
        <Button v-if="installSupported" variant="ghost" size="sm" data-testid="helm-install-open-dialog" @click="installOpen = true">
          <PackagePlus class="size-4" />
          <span class="ml-2">Install chart</span>
        </Button>
        <Button variant="ghost" size="sm" :disabled="loading" @click="load">
          <RefreshCw class="size-4" :class="{ 'animate-spin': loading || filling }" />
          <span class="ml-2">Refresh</span>
        </Button>
      </template>
    </ReportPageHeader>

    <div class="flex-1 overflow-auto p-4 flex flex-col">
      <!-- Filters: the namespace picker stays in every state, so a refused
           namespace is never a dead end. -->
      <div class="flex flex-wrap items-center gap-2 mb-3">
        <Input v-if="!error" v-model="filter.search" placeholder="Search name, chart, namespace" class="h-8 w-64" />
        <HelmPicker v-model="namespace" label="Namespace" :options="namespaceOptions" />
        <HelmPicker v-if="!error" v-model="filter.status" label="Status" :options="statusOptions" />
        <label v-if="!error && updates.enabled.value" class="flex items-center gap-1.5 text-xs text-muted-foreground">
          <Checkbox v-model="updatesOnly" data-testid="helm-updates-only" />
          Updates only<template v-if="updates.outdatedCount.value"> ({{ updates.outdatedCount.value }})</template>
        </label>
        <span v-if="!error" class="text-xs text-muted-foreground ml-auto">
          {{ shownRows.length }} of {{ releases.length }} releases
        </span>
      </div>

      <!-- No access to Secrets here: nothing else but the way to another namespace -->
      <div v-if="denied" class="flex flex-1 flex-col items-center justify-center text-muted-foreground" data-testid="helm-denied">
        <ShieldOff class="size-12 mb-4 opacity-50" />
        <p class="text-lg">Access denied</p>
        <p class="text-sm mt-1">
          Helm keeps releases in Secrets, and you may not read Secrets
          <template v-if="namespace">in {{ namespace }}</template><template v-else>in this cluster</template>.
        </p>
        <Button v-if="namespace" variant="outline" size="sm" class="mt-3" data-testid="helm-all-namespaces" @click="namespace = ''">
          All namespaces
        </Button>
      </div>

      <div v-else-if="error" class="text-sm text-status-error" data-testid="helm-error">
        Could not load Helm releases: {{ error.message }}
      </div>

      <template v-else>
        <p v-if="updates.errors.value.length" class="mb-2 text-xs text-status-warning" :title="updates.errors.value.join('\n')">
          Chart sources not read: {{ updates.errors.value.join('; ') }}
        </p>

        <p v-if="data?.partial" class="mb-2 text-xs text-status-warning" data-testid="helm-partial">
          You may read Secrets only in some namespaces: releases elsewhere are not shown.
        </p>
        <p v-if="data && data.unreadable > 0" class="mb-2 text-xs text-status-warning">
          {{ data.unreadable }} release(s) could not be read in full; they show what their labels hold.
        </p>

        <div v-if="loading && !data" class="text-sm text-muted-foreground">Loading…</div>

        <div v-else-if="data && releases.length === 0" class="flex flex-col items-center justify-center h-64 text-muted-foreground">
          <Package class="size-12 mb-4 opacity-50" />
          <p class="text-lg">No Helm releases</p>
        </div>

        <table v-else-if="data" class="w-full text-sm" data-testid="helm-table">
          <thead class="text-xs text-muted-foreground border-b border-border">
            <tr class="text-left">
              <th class="py-2 pr-3 font-medium">Name</th>
              <th class="py-2 pr-3 font-medium">Namespace</th>
              <th class="py-2 pr-3 font-medium">Status</th>
              <th class="py-2 pr-3 font-medium">Revision</th>
              <th class="py-2 pr-3 font-medium">Chart</th>
              <th class="py-2 pr-3 font-medium">App version</th>
              <th v-if="updates.enabled.value" class="py-2 pr-3 font-medium">Update</th>
              <th class="py-2 pr-3 font-medium">Updated</th>
              <th v-if="operationsSupported" class="py-2 w-8"><span class="sr-only">Actions</span></th>
            </tr>
          </thead>
          <tbody>
            <tr
              v-for="row in shownRows"
              :key="`${row.namespace}/${row.name}`"
              class="border-b border-border/50 hover:bg-muted/50 cursor-pointer"
              @click="openRelease(row)"
            >
              <td class="py-1.5 pr-3 font-medium">{{ row.name }}</td>
              <td class="py-1.5 pr-3 text-muted-foreground">{{ row.namespace }}</td>
              <td class="py-1.5 pr-3"><HelmStatusBadge :status="row.status" /></td>
              <td class="py-1.5 pr-3 tabular-nums">{{ row.revision }}</td>
              <template v-if="isPending(row)">
                <td class="py-1.5 pr-3" role="status" :data-testid="`helm-pending-${row.name}`">
                  <span class="inline-block h-3 w-28 rounded bg-muted animate-pulse align-middle" aria-hidden="true" />
                  <span class="sr-only">Loading</span>
                </td>
                <td class="py-1.5 pr-3">
                  <span class="inline-block h-3 w-12 rounded bg-muted animate-pulse align-middle" aria-hidden="true" />
                </td>
              </template>
              <template v-else>
                <td class="py-1.5 pr-3">
                  <span v-if="row.chart">{{ row.chart }}-{{ row.chartVersion }}</span>
                  <span v-else class="text-muted-foreground">—</span>
                </td>
                <td class="py-1.5 pr-3">{{ row.appVersion || '—' }}</td>
              </template>
              <td v-if="updates.enabled.value" class="py-1.5 pr-3" :data-testid="`helm-update-${row.name}`">
                <span
                  v-if="updates.updateOf(row)?.latest"
                  class="text-status-info"
                  :title="`${updates.updateOf(row)!.newerCount} newer in ${updates.updateOf(row)!.source}`"
                >
                  {{ updates.updateOf(row)!.latest }}
                </span>
                <span v-else-if="updates.updateOf(row)?.source" class="text-muted-foreground">up to date</span>
                <span v-else class="text-muted-foreground">—</span>
              </td>
              <td class="py-1.5 pr-3 text-muted-foreground" :title="row.updated">{{ shortAge(row.updated) }}</td>
              <td v-if="operationsSupported" class="py-1" @click.stop>
                <DropdownMenu>
                  <DropdownMenuTrigger as-child>
                    <Button variant="ghost" size="sm" class="size-7 p-0" :aria-label="`Actions for ${row.name}`">
                      <MoreHorizontal class="size-4" />
                    </Button>
                  </DropdownMenuTrigger>
                  <DropdownMenuContent align="end">
                    <DropdownMenuItem @select="openRelease(row)">Open</DropdownMenuItem>
                    <DropdownMenuItem class="text-destructive" :data-testid="`helm-row-uninstall-${row.name}`" @select="openUninstall(row)">
                      <Trash2 /> Uninstall…
                    </DropdownMenuItem>
                  </DropdownMenuContent>
                </DropdownMenu>
              </td>
            </tr>
          </tbody>
        </table>
      </template>
    </div>

    <!-- Keyed on the release: another release's dialog starts clean, even
         while an earlier uninstall still runs. -->
    <HelmUninstallDialog
      v-if="uninstallTarget"
      :key="`${uninstallTarget.namespace}/${uninstallTarget.name}`"
      v-model:open="uninstallOpen" :target="uninstallTarget" :on-done="load" :signal="pageLife.signal"
    />
    <HelmInstallDialog
      v-if="installSupported"
      v-model:open="installOpen" :cluster="clusterId" :namespace="namespace" :on-done="load" :signal="pageLife.signal"
    />
  </div>
</template>
