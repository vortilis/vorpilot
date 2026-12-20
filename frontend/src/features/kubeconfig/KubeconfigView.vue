<!--
  KubeconfigView — the Desktop's kubeconfig page (/kubeconfig): the files of
  the active selection in merge order, what is wrong with them, and their
  users, contexts and clusters in three linked columns, contexts grouped by
  user, cluster or file (the choice is remembered) with collapsible groups.
  A file's badge narrows the columns to that file's definitions (several can
  be chosen; All files clears it).
  The selected rows (Cmd/Ctrl-click adds one) and what they link to stay lit;
  the hovered row's links are lit more faintly on top. One selected row opens
  its card, from which a context's cluster opens the way the cluster switcher
  opens it; several open a card that deletes them together.

  Files are chosen in Settings → Kubeconfig; Add from cloud opens the wizard
  that writes clusters of a cloud into a file (/kubeconfig/cloud), and Sync
  cloud clusters, offered once there is something to sync (an entry the
  wizard wrote, a connection), checks them with the clouds. The model
  comes from Go without a single secret (GetKubeconfigView); useKubeconfigView
  reloads it when the files may have changed. The card's actions edit the
  files structurally (useKubeconfigEdit); the last edit can be undone from the
  page until the next one or until the page goes. Contexts are matched with
  the app's live catalog by name for their state.
-->
<script setup lang="ts">
import { computed, nextTick, onMounted, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import { AlertCircle, AlertTriangle, ChevronDown, CloudCog, CloudDownload, RefreshCw, Search, Settings } from 'lucide-vue-next'
import { GetCloudSyncAvailable } from '../../../wailsjs/go/backend/ScoutBackend'
import { BackButton } from '@/components/ui/back-button'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu'
import { useClustersStore } from '@/stores/clustersStore'
import { buildClusterPath } from '@/stores/contextStore'
import { useOpenCluster } from '@/composables/useOpenCluster'
import { formatBytes } from '@/lib/format-utils'
import { formatRelativeTime } from '@/utils/formatRelativeTime'
import type { ClusterInfo } from '@/services/adapters/types'
import KubeconfigColumns from './KubeconfigColumns.vue'
import KubeconfigDetails from './KubeconfigDetails.vue'
import KubeconfigSelectionCard from './KubeconfigSelectionCard.vue'
import KubeconfigProblems from './KubeconfigProblems.vue'
import {
  GROUP_BY_OPTIONS, buildLayout, fileFilterIds, intersectVisible, relatedIds, visibleIds, type GroupBy,
} from './kubeconfigLayout'
import { LEFT_OUT_CODES, contextState, worstSeverities, type ContextState } from './kubeconfigLabels'
import { useKubeconfigView } from './useKubeconfigView'
import { useKubeconfigEdit } from './useKubeconfigEdit'

const GROUP_BY_KEY = 'vorp:kubeconfig-group-by'
const GROUP_BY_LABELS: Record<GroupBy, string> = { user: 'User', cluster: 'Cluster', file: 'File', none: 'None' }

const router = useRouter()
const clustersStore = useClustersStore()
const { openCluster } = useOpenCluster()
const { view, loading, error, reload } = useKubeconfigView()
const edit = useKubeconfigEdit(view, reload)
const { lastEdit, undoError } = edit

/** There is something a cloud sync can check. */
const syncAvailable = ref(false)
onMounted(async () => {
  syncAvailable.value = await GetCloudSyncAvailable().catch(() => false)
})

const query = ref('')
const hoveredId = ref<string | null>(null)
/** The selected rows: one by a click, several with Cmd/Ctrl-click. */
const selection = ref<string[]>([])
const selectionSet = computed(() => new Set(selection.value))
/** The one selected row ('' with none or several): its card shows. */
const selectedId = computed(() => (selection.value.length === 1 ? selection.value[0] : ''))

function savedGroupBy(): GroupBy {
  const saved = localStorage.getItem(GROUP_BY_KEY)
  return GROUP_BY_OPTIONS.includes(saved as GroupBy) ? saved as GroupBy : 'user'
}
const groupBy = ref<GroupBy>(savedGroupBy())
const collapsed = ref(new Set<string>())
watch(groupBy, (value) => {
  localStorage.setItem(GROUP_BY_KEY, value)
  collapsed.value = new Set() // another grouping's headers
})

/** Files whose definitions the columns are narrowed to; empty: all files. */
const fileFilter = ref(new Set<string>())
const searchVisible = computed(() => (view.value ? visibleIds(view.value, query.value) : null))
const fileVisible = computed(() => (view.value ? fileFilterIds(view.value, fileFilter.value) : null))
const visible = computed(() => intersectVisible(searchVisible.value, fileVisible.value))

function toggleFile(path: string): void {
  const next = new Set(fileFilter.value)
  if (!next.delete(path)) next.add(path)
  fileFilter.value = next
}

// A file that left the list leaves the filter.
watch(view, (current) => {
  if (!current || fileFilter.value.size === 0) return
  const paths = new Set(current.files.map(f => f.path))
  const kept = [...fileFilter.value].filter(path => paths.has(path))
  if (kept.length !== fileFilter.value.size) fileFilter.value = new Set(kept)
})
const layout = computed(() => (view.value
  ? buildLayout(view.value, visible.value, { groupBy: groupBy.value, collapsed: collapsed.value })
  : null))
const groupIds = computed(() => layout.value?.contexts.filter(r => r.kind === 'group').map(r => r.id) ?? [])
const allCollapsed = computed(() => groupIds.value.length > 0 && groupIds.value.every(id => collapsed.value.has(id)))

/** What the selected rows link to, all together. */
const selectedIds = computed(() => {
  if (!layout.value || selection.value.length === 0) return null
  const lit = new Set<string>()
  for (const id of selection.value) relatedIds(layout.value, id).forEach(related => lit.add(related))
  return lit
})
const hoveredIds = computed(() => (layout.value && hoveredId.value ? relatedIds(layout.value, hoveredId.value) : null))
const severities = computed(() => worstSeverities(view.value?.problems ?? []))

/** The catalog by context, built once per change of it. */
const catalog = computed(() => new Map<string, ClusterInfo>(clustersStore.clusters.map(c => [c.context, c])))

/** The app's state of each context in effect, from the live catalog. */
const states = computed(() => {
  const states = new Map<string, ContextState>()
  if (!view.value) return states
  const leftOut = new Set(view.value.problems.filter(p => LEFT_OUT_CODES.has(p.code)).map(p => p.entityId))
  for (const context of view.value.contexts) {
    if (!context.shadowedBy) states.set(context.id, contextState(catalog.value.get(context.name), leftOut.has(context.id)))
  }
  return states
})

const selectedContext = computed(() => view.value?.contexts.find(c => c.id === selectedId.value))
const canOpen = computed(() => !!selectedContext.value && catalog.value.has(selectedContext.value.name))
const signingIn = computed(() => !!selectedContext.value && !!clustersStore.probing?.has(selectedContext.value.name))

const existingFiles = computed(() => view.value?.files.filter(f => f.exists) ?? [])
const noFile = computed(() => !!view.value && existingFiles.value.length === 0)
const noContexts = computed(() => !!view.value && !noFile.value && !view.value.loadFails && view.value.contexts.length === 0)

// A reload keeps the selected rows that still name something.
watch(layout, (current) => {
  if (!current || !view.value || selection.value.length === 0) return
  const ids = new Set([
    ...[...view.value.contexts, ...view.value.clusters, ...view.value.users].map(e => e.id),
    ...[...current.users, ...current.contexts, ...current.clusters].map(r => r.id),
  ])
  const kept = selection.value.filter(id => ids.has(id))
  if (kept.length !== selection.value.length) selection.value = kept
})

function toggleGroup(id: string): void {
  const next = new Set(collapsed.value)
  if (!next.delete(id)) next.add(id)
  collapsed.value = next
}

function toggleAll(): void {
  collapsed.value = allCollapsed.value ? new Set() : new Set(groupIds.value)
}

/**
 * Selects a row — with additive (Cmd/Ctrl-click) it joins the selection or
 * leaves it; a row the search or the file filter hides is brought back by
 * clearing it, one a collapsed group hides by expanding the group.
 */
async function select(id: string, additive = false): Promise<void> {
  if (additive) {
    selection.value = selection.value.includes(id) ? selection.value.filter(s => s !== id) : [...selection.value, id]
    return
  }
  if (searchVisible.value && !searchVisible.value.has(id)) query.value = ''
  if (fileVisible.value && !fileVisible.value.has(id)) fileFilter.value = new Set()
  for (const [groupId, members] of layout.value?.members ?? []) {
    if (members.includes(id) && collapsed.value.has(groupId)) toggleGroup(groupId)
  }
  selection.value = [id]
  await nextTick()
  // Compared by value, not built into a selector: an id holds any name.
  const rows = document.querySelectorAll<HTMLElement>('[data-row-id]')
  Array.from(rows).find(row => row.dataset.rowId === id)?.scrollIntoView?.({ block: 'nearest' })
}

function open(contextName: string): void {
  const cluster = catalog.value.get(contextName)
  if (!cluster) return
  void openCluster(cluster, context => router.push(buildClusterPath(context)))
}
</script>

<template>
  <div class="flex h-full flex-col">
    <div class="flex items-center gap-4 border-b bg-background px-6 py-4">
      <BackButton @click="router.back()" />
      <h1 class="text-xl font-semibold">Kubeconfig</h1>
      <div class="ml-auto flex items-center gap-2">
        <Button variant="outline" size="sm" data-testid="kubeconfig-add-from-cloud" @click="router.push('/kubeconfig/cloud')">
          <CloudDownload class="mr-2 size-4" />
          Add from cloud
        </Button>
        <Button
          v-if="syncAvailable"
          variant="outline"
          size="sm"
          data-testid="kubeconfig-sync-cloud"
          @click="router.push({ path: '/kubeconfig/cloud', query: { mode: 'sync' } })"
        >
          <CloudCog class="mr-2 size-4" />
          Sync cloud clusters
        </Button>
        <Button variant="ghost" size="sm" data-testid="kubeconfig-choose-files" @click="router.push('/settings')">
          <Settings class="mr-2 size-4" />
          Choose files
        </Button>
        <Button variant="outline" size="sm" :disabled="loading" data-testid="kubeconfig-refresh" @click="reload">
          <RefreshCw class="mr-2 size-4" :class="{ 'animate-spin': loading }" />
          Refresh
        </Button>
      </div>
    </div>

    <p v-if="error" class="flex items-center gap-1.5 border-b px-6 py-2 text-sm text-status-error" data-testid="kubeconfig-error">
      <AlertCircle class="size-4 shrink-0" />
      {{ view ? `Refresh failed: ${error}` : error }}
    </p>
    <p v-if="!view && !error" class="px-6 py-4 text-sm text-muted-foreground">Loading...</p>

    <template v-if="view">
      <ul class="flex flex-wrap items-center gap-2 border-b px-6 py-2 text-xs" data-testid="kubeconfig-files">
        <li v-for="file in view.files" :key="file.path">
          <button
            type="button"
            class="flex items-center gap-1.5 rounded-md border px-2 py-1 hover:bg-muted/50 disabled:cursor-default disabled:hover:bg-transparent"
            :class="{
              'border-dashed text-muted-foreground': !file.exists,
              'border-status-error/60': file.error,
              'border-primary bg-accent': fileFilter.has(file.path),
            }"
            :title="file.exists ? `${file.path} — show only this file's definitions` : file.path"
            :aria-pressed="fileFilter.has(file.path)"
            :disabled="!file.exists"
            data-testid="kubeconfig-file"
            @click="toggleFile(file.path)"
          >
            <span class="font-medium">#{{ file.order }} {{ file.label }}</span>
            <span v-if="!file.exists">· not found</span>
            <span v-else-if="file.modified" class="text-muted-foreground">
              · {{ formatBytes(file.size) }} · {{ formatRelativeTime(file.modified) }}
            </span>
          </button>
        </li>
        <li v-if="fileFilter.size">
          <button
            type="button"
            class="px-1 text-muted-foreground hover:text-foreground"
            data-testid="kubeconfig-all-files"
            @click="fileFilter = new Set()"
          >
            All files
          </button>
        </li>
      </ul>

      <p
        v-if="view.partial"
        class="flex items-start gap-1.5 border-b px-6 py-2 text-sm"
        :class="view.loadFails ? 'text-status-error' : 'text-status-warning'"
        data-testid="kubeconfig-partial"
      >
        <AlertTriangle class="mt-0.5 size-4 shrink-0" />
        <template v-if="view.loadFails">
          A file does not load, so kubectl and VorPilot load none of these files until it is fixed.
          The columns show the files that do load and may differ from what the app shows.
        </template>
        <template v-else>A file is left out of this page: the columns may differ from what the app uses.</template>
      </p>

      <div
        v-if="lastEdit || undoError"
        class="flex items-center gap-2 border-b bg-accent/40 px-6 py-2 text-sm"
        data-testid="kubeconfig-saved"
      >
        <span v-if="lastEdit" class="flex-1">Saved to {{ lastEdit.files.join(' and ') }}.</span>
        <span v-else class="flex-1 text-status-error">{{ undoError }}</span>
        <Button v-if="lastEdit" variant="outline" size="sm" :disabled="edit.saving.value" data-testid="kubeconfig-undo" @click="edit.undo">
          Undo
        </Button>
        <Button variant="ghost" size="sm" @click="edit.dismiss">Dismiss</Button>
      </div>

      <KubeconfigProblems :problems="view.problems" @select="select" />

      <div v-if="noFile" class="space-y-3 px-6 py-6 text-sm" data-testid="kubeconfig-no-file">
        <p>No kubeconfig file found at {{ view.files.map(f => f.path).join(', ') }}.</p>
        <Button variant="outline" size="sm" @click="router.push('/settings')">Choose files in Settings</Button>
      </div>
      <p v-else-if="noContexts" class="px-6 py-6 text-sm text-muted-foreground" data-testid="kubeconfig-no-contexts">
        The files define no contexts.
      </p>

      <div v-else-if="view.contexts.length" class="flex min-h-0 flex-1">
        <div class="flex min-w-0 flex-1 flex-col">
          <div class="flex items-center gap-2 px-4 pt-3">
            <div class="relative flex-1">
              <Search class="absolute left-2 top-1/2 size-4 -translate-y-1/2 text-muted-foreground" />
              <Input v-model="query" class="pl-8" placeholder="Search names and servers" data-testid="kubeconfig-search" />
            </div>
            <DropdownMenu>
              <DropdownMenuTrigger as-child>
                <Button variant="outline" size="sm" data-testid="kubeconfig-group-by">
                  Group by: {{ GROUP_BY_LABELS[groupBy] }}
                  <ChevronDown class="ml-1 size-3.5" />
                </Button>
              </DropdownMenuTrigger>
              <DropdownMenuContent align="end">
                <DropdownMenuRadioGroup v-model="groupBy">
                  <DropdownMenuRadioItem v-for="option in GROUP_BY_OPTIONS" :key="option" :value="option">
                    {{ GROUP_BY_LABELS[option] }}
                  </DropdownMenuRadioItem>
                </DropdownMenuRadioGroup>
              </DropdownMenuContent>
            </DropdownMenu>
            <Button
              v-if="groupIds.length"
              variant="ghost"
              size="sm"
              data-testid="kubeconfig-collapse-all"
              @click="toggleAll"
            >
              {{ allCollapsed ? 'Expand all' : 'Collapse all' }}
            </Button>
          </div>
          <KubeconfigColumns
            v-if="layout"
            :view="view"
            :layout="layout"
            :selection="selectionSet"
            :selected-ids="selectedIds"
            :hovered-ids="hoveredIds"
            :states="states"
            :severities="severities"
            @select="select"
            @hover="hoveredId = $event"
            @toggle="toggleGroup"
          />
        </div>
        <KubeconfigDetails
          v-if="selectedId && !selectedId.startsWith('group:')"
          :view="view"
          :id="selectedId"
          :state="states.get(selectedId)"
          :can-open="canOpen"
          :signing-in="signingIn"
          :edit="edit"
          @close="selection = []"
          @open="open"
          @select="select"
        />
        <KubeconfigSelectionCard
          v-else-if="selection.length > 1"
          :view="view"
          :ids="selection"
          :edit="edit"
          @clear="selection = []"
        />
      </div>
    </template>
  </div>
</template>
