<!-- FileList.vue - File list with selection, sorting, and interactions -->
<script setup lang="ts">
import { computed } from 'vue'
import type { FileEntry } from '@/services/adapters/types'
import { Checkbox } from '@/components/ui/checkbox'
import { Folder, File, FileSymlink, Loader2, AlertCircle } from 'lucide-vue-next'
import { formatBytes } from '@/lib/format-utils'

const props = defineProps<{
  files: FileEntry[]
  selected: Set<string>
  loading: boolean
  error: string | null
  currentPath: string // For determining if we're at root
}>()

const emit = defineEmits<{
  (e: 'navigate', path: string): void
  (e: 'navigateUp'): void // Separate event for '..' navigation
  (e: 'select', fileName: string): void
  (e: 'selectAll'): void // Toggle all selection
  (e: 'download', fileName: string): void // Download single file by name
}>()

function handleSelect(fileName: string) {
  emit('select', fileName)
}

const allFilesSelected = computed(() => {
  const fileNames = props.files.filter(f => f.type === 'file').map(f => f.name)
  return fileNames.length > 0 && fileNames.every(n => props.selected.has(n))
})

// Show '..' navigation row unless at root
const isRoot = computed(() => props.currentPath === '/')

function getIcon(type: FileEntry['type']) {
  switch (type) {
    case 'directory': return Folder
    case 'symlink': return FileSymlink
    default: return File
  }
}

// Helper to construct full path from current path + name
function toFullPath(name: string): string {
  return props.currentPath === '/' ? `/${name}` : `${props.currentPath}/${name}`
}

function handleRowClick(file: FileEntry) {
  // Navigate into directories on single click
  // NOTE: Symlinks are treated as directories (navigate on click).
  // - If symlink → directory: ls shows directory contents (expected behavior)
  // - If symlink → file: ls shows single file info, FileList displays one entry
  // - If symlink → broken: ls fails with error, displayed in FileList error state
  // This is acceptable UX - no additional stat call needed to determine target type.
  if (file.type === 'directory' || file.type === 'symlink') {
    emit('navigate', toFullPath(file.name))
  }
}

function handleRowDoubleClick(file: FileEntry) {
  // Download files on double click, navigate directories/symlinks
  if (file.type === 'file') {
    emit('download', file.name)
  } else {
    // directory or symlink - navigate
    emit('navigate', toFullPath(file.name))
  }
}
</script>

<template>
  <div class="file-list overflow-auto">
    <!-- Loading -->
    <div v-if="loading" class="flex items-center justify-center h-32">
      <Loader2 class="h-6 w-6 animate-spin text-muted-foreground" />
    </div>

    <!-- Error -->
    <div v-else-if="error" class="flex flex-col items-center justify-center h-32 text-destructive">
      <AlertCircle class="h-6 w-6 mb-2" />
      <span>{{ error }}</span>
    </div>

    <!-- File table -->
    <table v-else class="w-full text-sm">
      <thead class="sticky top-0 bg-background border-b border-border">
        <tr class="text-left text-muted-foreground">
          <th class="p-2 w-8">
            <Checkbox
              :model-value="allFilesSelected"
              @update:model-value="emit('selectAll')"
            />
          </th>
          <th class="p-2">Name</th>
          <th class="p-2 w-24 text-right">Size</th>
          <th class="p-2 w-32">Modified</th>
          <th class="p-2 w-24">Permissions</th>
        </tr>
      </thead>
      <tbody>
        <!-- Parent directory navigation (not shown at root) -->
        <tr
          v-if="!isRoot"
          class="hover:bg-muted/50 cursor-pointer"
          @click="emit('navigateUp')"
          @dblclick="emit('navigateUp')"
        >
          <td class="p-2 w-8"></td>
          <td class="p-2 flex items-center gap-2">
            <Folder class="h-4 w-4 text-muted-foreground" />
            <span class="text-primary">..</span>
          </td>
          <td class="p-2 text-right text-muted-foreground">-</td>
          <td class="p-2 text-muted-foreground">-</td>
          <td class="p-2 font-mono text-xs text-muted-foreground">-</td>
        </tr>
        <!-- File entries -->
        <tr
          v-for="file in files"
          :key="file.name"
          class="hover:bg-muted/50 cursor-pointer"
          :class="{ 'bg-muted/30': selected.has(file.name) }"
          @click="handleRowClick(file)"
          @dblclick="handleRowDoubleClick(file)"
        >
          <td class="p-2 w-8">
            <Checkbox
              v-if="file.type === 'file'"
              :model-value="selected.has(file.name)"
              @click.stop
              @update:model-value="handleSelect(file.name)"
            />
          </td>
          <td class="p-2 flex items-center gap-2">
            <component :is="getIcon(file.type)" class="h-4 w-4 text-muted-foreground" />
            <span :class="{ 'text-primary': file.type === 'directory' }">
              {{ file.name }}
            </span>
          </td>
          <td class="p-2 text-right text-muted-foreground">
            {{ formatBytes(file.size, '-') }}
          </td>
          <td class="p-2 text-muted-foreground">
            {{ file.modified }}
          </td>
          <td class="p-2 font-mono text-xs text-muted-foreground">
            {{ file.permissions }}
          </td>
        </tr>
      </tbody>
    </table>

    <!-- Empty state -->
    <div
      v-if="!loading && !error && files.length === 0"
      class="flex items-center justify-center h-32 text-muted-foreground"
    >
      Empty directory
    </div>
  </div>
</template>
