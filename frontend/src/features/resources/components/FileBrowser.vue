<!-- FileBrowser.vue - Main file browser component that orchestrates sub-components -->
<script setup lang="ts">
import { ref, watch, onMounted, onUnmounted } from 'vue'
import { useFileBrowserStore } from '@/stores/fileBrowserStore'
import PathBreadcrumb from './PathBreadcrumb.vue'
import FileList from './FileList.vue'
import FileProgressModal from './FileProgressModal.vue'
import { Button } from '@/components/ui/button'
import { DropdownMenu, DropdownMenuTrigger, DropdownMenuContent, DropdownMenuItem } from '@/components/ui/dropdown-menu'
import ConfirmDialog from '@/components/ConfirmDialog.vue'
import { ChevronDown, Upload, Download, Trash2, RefreshCw } from 'lucide-vue-next'

const props = defineProps<{
  clusterId: string
  namespace: string
  podName: string
  container: string
  containers?: string[] // for container switcher
}>()

const emit = defineEmits<{
  (e: 'containerChange', container: string): void
}>()

const store = useFileBrowserStore()

// Delete confirmation state
const showDeleteConfirm = ref(false)

// Open the target on mount (store starts at /tmp).
// NOTE: open() is async but intentionally fire-and-forget here.
// Loading state is managed by store.isLoading, errors by store.error.
function openTarget() {
  store.open({
    clusterId: props.clusterId,
    namespace: props.namespace,
    podName: props.podName,
    container: props.container,
  }).catch(console.error) // Fire-and-forget with error logging
}

onMounted(openTarget)

// Cleanup on unmount to prevent stale state on re-open
onUnmounted(() => {
  store.reset()
})

// Any part of the target changed: switch the store to the new one
// (listing, selection and path start over; operations of the previous target
// stay bound to it). The routed view already remounts on a new target
// (AppLayout key); this keeps the component correct when mounted without it.
watch(
  [() => props.clusterId, () => props.namespace, () => props.podName, () => props.container],
  openTarget,
)

// File input ref for upload
const fileInputRef = ref<HTMLInputElement | null>(null)

function handleUploadClick() {
  if (store.hasNativeUpload) {
    // Wails mode: native OS dialog → local path upload (no JS file reading)
    store.uploadFilesFromDisk()
    return
  }
  // Web mode: HTML file input → chunk-based upload
  fileInputRef.value?.click()
}

async function handleFileSelect(event: Event) {
  const input = event.target as HTMLInputElement
  if (input.files?.length) {
    await store.uploadFiles(input.files)
    input.value = '' // reset
  }
}

// Delete with confirmation (per codebase pattern for destructive actions)
function handleDeleteClick() {
  if (store.selectedCount > 0) {
    showDeleteConfirm.value = true
  }
}

async function handleDeleteConfirm() {
  showDeleteConfirm.value = false
  await store.deleteSelected()
}
</script>

<template>
  <div class="file-browser flex flex-col h-full">
    <!-- Toolbar -->
    <div class="toolbar flex items-center gap-2 p-2 border-b border-border">
      <!-- Container selector (explicit check pattern from LogsPanel) -->
      <DropdownMenu v-if="containers && containers.length > 1">
        <DropdownMenuTrigger asChild>
          <Button variant="outline" size="sm">
            {{ container }}
            <ChevronDown class="ml-1 h-4 w-4" />
          </Button>
        </DropdownMenuTrigger>
        <DropdownMenuContent>
          <DropdownMenuItem
            v-for="c in containers"
            :key="c"
            @click="emit('containerChange', c)"
          >
            {{ c }}
          </DropdownMenuItem>
        </DropdownMenuContent>
      </DropdownMenu>

      <!-- Path breadcrumb -->
      <PathBreadcrumb
        :path="store.currentPath"
        @navigate="store.navigateTo"
      />

      <!-- Spacer -->
      <div class="flex-1" />

      <!-- Actions -->
      <Button
        variant="outline"
        size="sm"
        @click="handleUploadClick"
      >
        <Upload class="h-4 w-4 mr-1" /> Upload
      </Button>
      <Button
        variant="outline"
        size="sm"
        :disabled="!store.canDownload"
        @click="store.downloadSelected"
      >
        <Download class="h-4 w-4 mr-1" /> Download
      </Button>
      <Button
        variant="destructive"
        size="sm"
        :disabled="!store.canDelete"
        @click="handleDeleteClick"
      >
        <Trash2 class="h-4 w-4 mr-1" /> Delete ({{ store.selectedCount }})
      </Button>
      <Button variant="ghost" size="icon" @click="store.refresh">
        <RefreshCw class="h-4 w-4" />
      </Button>
    </div>

    <!-- File list region -->
    <div class="flex-1 flex flex-col">
      <FileList
        class="h-full"
        :files="store.files"
        :selected="store.selectedFiles"
        :loading="store.isLoading"
        :error="store.error"
        :current-path="store.currentPath"
        @navigate="store.navigateTo"
        @navigate-up="store.navigateUp"
        @select="store.toggleSelection"
        @selectAll="store.toggleSelectAll"
        @download="store.downloadFile"
      />
    </div>

    <!-- Hidden file input -->
    <input
      ref="fileInputRef"
      type="file"
      multiple
      class="hidden"
      @change="handleFileSelect"
    />

    <!-- Delete confirmation dialog -->
    <!-- NOTE: ConfirmDialog.vue hardcodes "X nodes" in resource-count div.
         For file browser, this will show "5 nodes" instead of "5 files".
         Using message prop to provide context. -->
    <ConfirmDialog
      v-model:open="showDeleteConfirm"
      title="Delete files?"
      :message="`Delete ${store.selectedCount} file(s) from container?`"
      :resource-names="Array.from(store.selectedFiles)"
      confirm-label="Delete"
      :danger="true"
      @confirm="handleDeleteConfirm"
    />

    <!-- Progress modal -->
    <FileProgressModal
      v-if="store.activeOperation"
      :operation="store.activeOperation"
      :download-progress="store.downloadProgress"
      :upload-progress="store.uploadProgress"
      :cancelling="store.cancelling"
      @cancel="store.cancelOperation"
    />
  </div>
</template>
