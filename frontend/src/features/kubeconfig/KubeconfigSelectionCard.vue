<!--
  KubeconfigSelectionCard — the kubeconfig page's card when several rows are
  selected (Cmd/Ctrl-click): what is selected, and Delete, which takes what
  hangs on the selection and keeps what others use (KubeconfigDeleteDialog).
  Rows that name no definition (placeholders, group headers) are not counted.
-->
<script setup lang="ts">
import { computed, ref } from 'vue'
import { X } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import type { backend } from '../../../wailsjs/go/models'
import KubeconfigDeleteDialog from './KubeconfigDeleteDialog.vue'
import { entryRefsOf } from './kubeconfigEdit'
import type { KubeconfigEdit } from './useKubeconfigEdit'

const props = defineProps<{
  view: backend.KubeconfigView
  ids: string[]
  edit: KubeconfigEdit
}>()

const emit = defineEmits<{ clear: [] }>()

const entries = computed(() => entryRefsOf(props.view, props.ids))
const labelOf = (path: string) => props.view.files.find(f => f.path === path)?.label ?? path
const deleting = ref(false)

/** The selected entries per kind. */
const byKind = computed(() => {
  const kinds = new Map<string, string[]>()
  for (const entry of entries.value) {
    kinds.set(entry.kind, [...(kinds.get(entry.kind) ?? []), `${entry.name} (${labelOf(entry.file)})`])
  }
  return [...kinds].map(([kind, names]) => ({ kind, names }))
})
</script>

<template>
  <aside class="flex w-80 shrink-0 flex-col border-l bg-background" data-testid="kubeconfig-selection">
    <div class="flex items-center gap-2 border-b px-4 py-3">
      <h2 class="min-w-0 flex-1 font-medium">{{ entries.length }} selected</h2>
      <button type="button" class="text-muted-foreground hover:text-foreground" title="Clear the selection" @click="emit('clear')">
        <X class="size-4" />
      </button>
    </div>
    <div class="flex-1 space-y-3 overflow-auto px-4 py-3 text-sm">
      <p class="text-xs text-muted-foreground">Cmd/Ctrl-click a row to add it or take it out.</p>
      <div v-for="group in byKind" :key="group.kind">
        <p class="text-xs text-muted-foreground">{{ group.kind }}s</p>
        <p v-for="name in group.names" :key="name" class="truncate" :title="name">{{ name }}</p>
      </div>
      <Button
        size="sm"
        variant="outline"
        class="text-status-error"
        :disabled="entries.length === 0"
        data-testid="kubeconfig-selection-delete"
        @click="deleting = true"
      >
        Delete…
      </Button>
    </div>
    <KubeconfigDeleteDialog
      v-if="deleting"
      :open="deleting"
      :view="view"
      :entries="entries"
      :edit="edit"
      @update:open="deleting = $event"
    />
  </aside>
</template>
