<!--
  KubeconfigSection — Desktop's choice of kubeconfig files: the files of
  ~/.kube/ and the ones added with Browse, any number of them selected. With
  none selected the system default (~/.kube/config) is used. Selected files
  are one KUBECONFIG list in the order they were picked (the numbers): client-go
  merges them as kubectl does, the first file to define a context, cluster or
  user name wins. Names more than one selected file defines are named before
  Apply, with the file that wins; Apply is not refused for them. Apply saves
  the selection and restarts the app. View contexts opens the kubeconfig page
  (the active selection's contexts, clusters and users). The page's edits
  keep backups of the files they change; they hold credentials, so the
  section says how many there are and where, and can delete them after a
  confirmation (Go drops the in-memory copy Undo would use with them).
-->
<script setup lang="ts">
import { computed, onMounted, ref, shallowRef, watch } from 'vue'
import { useRouter } from 'vue-router'
import { AlertTriangle, FileCog, FolderOpen, RefreshCw, X } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import ConfirmDialog from '@/components/ConfirmDialog.vue'
import { reloadApp } from '@/composables/usePlatform'
import { parseEditError } from '@/features/kubeconfig/kubeconfigEdit'
import {
  AddCustomKubeconfigPath,
  BrowseKubeconfigFile,
  DeleteKubeconfigBackups,
  GetKubeconfigBackups,
  GetKubeconfigSettings,
  KubeconfigConflicts,
  RemoveCustomKubeconfigPath,
  SetKubeconfigPaths,
} from '../../../wailsjs/go/backend/ScoutBackend'
import type { backend } from '../../../wailsjs/go/models'

const router = useRouter()
const settings = shallowRef<backend.KubeconfigSettings | null>(null)
/** The selection being edited, in precedence order. */
const selected = ref<string[]>([])
const conflicts = shallowRef<backend.KubeconfigConflict[]>([])
const error = ref('')
const applying = ref(false)

async function load(): Promise<void> {
  try {
    settings.value = await GetKubeconfigSettings()
  } catch (e) {
    error.value = String(e)
  }
}

onMounted(async () => {
  await load()
  selected.value = [...(settings.value?.currentPaths ?? [])]
  await loadBackups()
})

/** Backups the kubeconfig page's edits keep. */
const backups = shallowRef<backend.KubeconfigBackups | null>(null)

async function loadBackups(): Promise<void> {
  try {
    backups.value = await GetKubeconfigBackups()
  } catch (e) {
    console.error('[KubeconfigSection] Failed to read the kubeconfig backups:', e)
  }
}

const confirmingBackups = ref(false)

async function deleteBackups(): Promise<void> {
  error.value = ''
  try {
    await DeleteKubeconfigBackups()
  } catch (e) {
    error.value = parseEditError(e).message
  }
  await loadBackups()
}

const files = computed(() => settings.value?.files ?? [])

const isDirty = computed(() => {
  const saved = settings.value?.currentPaths ?? []
  return saved.length !== selected.value.length || saved.some((p, i) => p !== selected.value[i])
})

/** 1-based place of a file in the selection, 0 when not selected. */
function position(path: string): number {
  return selected.value.indexOf(path) + 1
}

function setSelected(path: string, checked: boolean | 'indeterminate'): void {
  const without = selected.value.filter(p => p !== path)
  selected.value = checked === true ? [...without, path] : without
}

function fileName(path: string): string {
  return files.value.find(f => f.path === path)?.name ?? path
}

// The shared names of the selection as it stands; an answer to an older
// selection is dropped.
let conflictsRequest = 0
watch(selected, async (paths) => {
  const request = ++conflictsRequest
  if (paths.length < 2) {
    conflicts.value = []
    return
  }
  try {
    const found = await KubeconfigConflicts([...paths])
    if (request === conflictsRequest) conflicts.value = found ?? []
  } catch (e) {
    console.error('[KubeconfigSection] Failed to check kubeconfig conflicts:', e)
    if (request === conflictsRequest) conflicts.value = []
  }
}, { deep: true })

async function browse(): Promise<void> {
  error.value = ''
  try {
    const path = await BrowseKubeconfigFile()
    if (!path) return
    // Validate + persist in config.json CustomPaths (rejects invalid kubeconfig)
    await AddCustomKubeconfigPath(path)
    await load()
    if (!selected.value.includes(path)) selected.value = [...selected.value, path]
  } catch (e) {
    error.value = String(e)
  }
}

async function remove(path: string): Promise<void> {
  error.value = ''
  try {
    // Go drops the path from the saved selection too.
    await RemoveCustomKubeconfigPath(path)
    await load()
    selected.value = selected.value.filter(p => p !== path)
  } catch (e) {
    error.value = String(e)
  }
}

async function apply(): Promise<void> {
  error.value = ''
  applying.value = true
  try {
    await SetKubeconfigPaths([...selected.value])
    await reloadApp()
  } catch (e) {
    error.value = String(e)
  } finally {
    applying.value = false
  }
}
</script>

<template>
  <div class="space-y-4">
    <p v-if="!settings && !error" class="text-sm text-muted-foreground">
      Loading...
    </p>

    <template v-if="settings">
      <p class="text-sm text-muted-foreground" data-testid="kubeconfig-selection-hint">
        <template v-if="selected.length === 0">
          No file selected: the system default <span class="font-mono text-xs">{{ settings.defaultPath }}</span> is used.
        </template>
        <template v-else-if="selected.length > 1">
          The selected files are merged in the order shown: where they share a name, the first one wins, as with kubectl.
        </template>
        <template v-else>
          One file selected.
        </template>
      </p>

      <ul class="space-y-3" data-testid="kubeconfig-files">
        <li
          v-for="file in files"
          :key="file.path"
          class="flex items-center gap-2"
          data-testid="kubeconfig-file"
        >
          <Checkbox
            :id="`kc-${file.path}`"
            :model-value="position(file.path) > 0"
            :data-testid="`kubeconfig-check-${file.name}`"
            @update:model-value="(v: boolean | 'indeterminate') => setSelected(file.path, v)"
          />
          <span
            v-if="selected.length > 1 && position(file.path) > 0"
            class="flex size-5 shrink-0 items-center justify-center rounded-full bg-primary text-xs font-medium text-primary-foreground"
            :title="`Position ${position(file.path)} of ${selected.length}`"
            :data-testid="`kubeconfig-position-${file.name}`"
          >
            {{ position(file.path) }}
          </span>
          <label :for="`kc-${file.path}`" class="flex min-w-0 cursor-pointer flex-col gap-0.5 text-sm">
            <span class="flex items-center gap-1.5">
              <span class="font-medium">{{ file.name }}</span>
              <AlertTriangle
                v-if="!file.exists"
                class="size-3.5 text-status-warning"
                title="File not found"
              />
            </span>
            <span class="truncate text-xs text-muted-foreground">{{ file.path }}</span>
          </label>
          <button
            v-if="file.custom"
            type="button"
            class="ml-auto text-muted-foreground hover:text-destructive"
            title="Remove from list"
            :data-testid="`kubeconfig-remove-${file.name}`"
            @click.stop="remove(file.path)"
          >
            <X class="size-3.5" />
          </button>
        </li>
      </ul>

      <div
        v-if="conflicts.length > 0"
        class="space-y-1.5 rounded-md border border-status-warning/40 bg-status-warning/10 p-3 text-sm"
        data-testid="kubeconfig-conflicts"
      >
        <p class="flex items-center gap-1.5 font-medium">
          <AlertTriangle class="size-4 shrink-0 text-status-warning" />
          Names defined in more than one selected file
        </p>
        <p class="text-xs text-muted-foreground">
          Only the first file's definition is used. A context of a later file that refers to such a cluster or user gets the first file's one.
        </p>
        <ul class="space-y-0.5 text-xs">
          <li
            v-for="c in conflicts"
            :key="`${c.kind}/${c.name}`"
            data-testid="kubeconfig-conflict"
          >
            {{ c.kind }} <span class="font-mono">{{ c.name }}</span>:
            <span class="font-medium" :title="c.files[0]">{{ fileName(c.files[0]) }}</span> wins over
            <template v-for="(f, i) in c.files.slice(1)" :key="f">
              <span :title="f">{{ fileName(f) }}</span><template v-if="i < c.files.length - 2">, </template>
            </template>
          </li>
        </ul>
      </div>
    </template>

    <p v-if="error" class="flex items-center gap-1.5 text-sm text-destructive" data-testid="kubeconfig-error">
      <AlertTriangle class="size-4 shrink-0" />
      {{ error }}
    </p>

    <div class="flex items-center gap-2">
      <Button variant="outline" data-testid="kubeconfig-browse" @click="browse">
        <FolderOpen class="mr-2 size-4" />
        Browse...
      </Button>
      <Button
        :disabled="!isDirty || applying"
        data-testid="kubeconfig-apply"
        @click="apply"
      >
        <RefreshCw class="mr-2 size-4" :class="{ 'animate-spin': applying }" />
        Apply
      </Button>
      <Button
        variant="ghost"
        class="ml-auto"
        data-testid="kubeconfig-view-contexts"
        @click="router.push('/kubeconfig')"
      >
        <FileCog class="mr-2 size-4" />
        View contexts
      </Button>
    </div>

    <p class="text-xs text-muted-foreground">
      Requires app restart to take effect. Current session will end.
    </p>

    <div
      v-if="backups && backups.count > 0"
      class="flex items-center gap-2 border-t pt-3 text-xs text-muted-foreground"
      data-testid="kubeconfig-backups"
    >
      <span class="min-w-0 flex-1">
        {{ backups.count }} {{ backups.count === 1 ? 'backup' : 'backups' }} of edited kubeconfig files, with their credentials, in
        <span class="font-mono" :title="backups.dir">{{ backups.dir }}</span>
      </span>
      <Button variant="outline" size="sm" data-testid="kubeconfig-delete-backups" @click="confirmingBackups = true">Delete backups</Button>
    </div>
    <ConfirmDialog
      v-if="confirmingBackups && backups"
      :open="confirmingBackups"
      title="Delete the kubeconfig backups?"
      message="The copies of the files from before each edit are deleted, and the last edit can no longer be undone."
      :resource-names="[`${backups.count} ${backups.count === 1 ? 'backup' : 'backups'} in ${backups.dir}`]"
      confirm-label="Delete"
      danger
      @update:open="confirmingBackups = $event"
      @confirm="deleteBackups"
    />
  </div>
</template>
