<!--
  KubeconfigDeleteDialog — deleting a selection of the kubeconfig page (one
  row or many). What goes is worked out by Go (PreviewKubeconfigDelete, the
  same computation the edit makes): the selected entries, the contexts using a
  selected cluster or user and, when checked, the clusters and users those
  contexts leave unused in their own files; listed per file, with what stays
  and why, and the overridden definitions that take effect. The warnings sum
  what the deleted contexts' clusters have open in the app (a context whose
  overridden definition takes effect stays there).

  The files' hashes are taken when the dialog opens and sent with the delete;
  a file changing meanwhile is said and blocks it. The checkbox redoes the
  preview, and Delete waits for it. Keyboard: Enter deletes, Escape closes.
-->
<script setup lang="ts">
import { computed, onUnmounted, ref, shallowRef, useId, watch } from 'vue'
import { AlertTriangle } from 'lucide-vue-next'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { useDialogKeyboard } from '@/composables/keyboard/useDialogKeyboard'
import { useActionDialogsStore } from '@/stores/actionDialogsStore'
import { PreviewKubeconfigDelete } from '../../../wailsjs/go/backend/ScoutBackend'
import { backend } from '../../../wailsjs/go/models'
import { deleteWarnings, fileHashes, hashesChanged, parseEditError, type EntryRef } from './kubeconfigEdit'
import type { KubeconfigEdit } from './useKubeconfigEdit'

const props = defineProps<{
  open: boolean
  view: backend.KubeconfigView
  entries: EntryRef[]
  edit: KubeconfigEdit
}>()

const emit = defineEmits<{ 'update:open': [value: boolean] }>()

const deleteUnused = ref(true)
const preview = shallowRef<backend.KubeconfigDeletePreview | null>(null)
const previewError = ref('')
const error = ref('')
const snapshot = shallowRef<Record<string, string>>({})
let previewRequest = 0

function request(): backend.KubeconfigEditRequest {
  return backend.KubeconfigEditRequest.createFrom({
    op: 'delete-entries', file: '', name: '', newName: '', value: '', cluster: '', user: '', namespace: '',
    entries: props.entries, deleteUnused: deleteUnused.value, hashes: snapshot.value,
  })
}

async function loadPreview(): Promise<void> {
  const id = ++previewRequest
  previewError.value = ''
  try {
    const result = await PreviewKubeconfigDelete(request())
    if (id === previewRequest) preview.value = result
  } catch (e) {
    if (id === previewRequest) {
      preview.value = null
      previewError.value = parseEditError(e).message
    }
  }
}

watch(() => props.open, (open) => {
  if (!open) return
  snapshot.value = fileHashes(props.view)
  deleteUnused.value = true
  error.value = ''
  preview.value = null
  void loadPreview()
}, { immediate: true })

// The old preview goes at once: Delete stays off until the new one names
// what goes, so Enter right after the toggle cannot delete the old set.
watch(deleteUnused, () => {
  if (!props.open) return
  preview.value = null
  void loadPreview()
})

const labelOf = (path: string) => props.view.files.find(f => f.path === path)?.label ?? path
const stale = computed(() => props.open && hashesChanged(props.view, snapshot.value))

/** The deleted entries per file label, then per kind. */
const groups = computed(() => {
  const byFile = new Map<string, Map<string, string[]>>()
  for (const ref of preview.value?.deleted ?? []) {
    const kinds = byFile.get(labelOf(ref.file)) ?? new Map<string, string[]>()
    kinds.set(ref.kind, [...(kinds.get(ref.kind) ?? []), ref.name])
    byFile.set(labelOf(ref.file), kinds)
  }
  return [...byFile].map(([file, kinds]) => ({ file, kinds: [...kinds].map(([kind, names]) => ({ kind, names })) }))
})

/** The deleted contexts the app uses (in effect). */
const contextsInEffect = computed(() => (preview.value?.deleted ?? [])
  .filter(ref => ref.kind === 'context')
  .filter(ref => props.view.contexts.some(c => c.name === ref.name && c.file === ref.file && !c.shadowedBy))
  .map(ref => ref.name))

/** The deleted contexts whose overridden definition takes effect, to the label of its file. */
const replacedBy = computed(() => new Map((preview.value?.revealed ?? [])
  .filter(ref => ref.kind === 'context')
  .map(ref => [ref.name, labelOf(ref.file)])))

const warnings = computed(() => deleteWarnings(contextsInEffect.value, props.edit.clusterImpact, props.view.currentContext, replacedBy.value))

const count = computed(() => preview.value?.deleted.length ?? 0)
const title = computed(() => {
  const only = props.entries.length === 1 ? props.entries[0] : null
  return only ? `Delete ${only.kind} ${only.name}?` : `Delete ${props.entries.length} selected entries?`
})
const canDelete = computed(() => !!preview.value && count.value > 0 && !stale.value && !props.edit.saving.value)

async function confirm(): Promise<void> {
  if (!canDelete.value) return
  error.value = await props.edit.run(request(), snapshot.value)
  if (!error.value) emit('update:open', false)
}

const store = useActionDialogsStore()
const dialogId = `kubeconfig-delete-${useId()}`
watch(() => props.open, (open) => (open ? store.pushDialog(dialogId) : store.popDialog(dialogId)), { immediate: true })
onUnmounted(() => store.popDialog(dialogId))
const { dialogRef } = useDialogKeyboard({
  open: computed(() => props.open),
  onCancel: () => emit('update:open', false),
  onConfirm: () => void confirm(),
  depth: computed(() => store.getDialogDepth(dialogId)),
})
</script>

<template>
  <Dialog :open="open" @update:open="$emit('update:open', $event)">
    <DialogContent ref="dialogRef" class="max-w-lg">
      <DialogHeader class="border-b border-border pb-3" data-testid="kubeconfig-delete-dialog">
        <DialogTitle class="font-medium text-status-error">{{ title }}</DialogTitle>
      </DialogHeader>
      <DialogDescription>
        What uses the selection goes with it; what other contexts still use stays.
      </DialogDescription>

      <label class="flex items-start gap-2 text-sm">
        <Checkbox
          id="kubeconfig-delete-unused"
          :model-value="deleteUnused"
          class="mt-0.5"
          data-testid="kubeconfig-delete-unused"
          @update:model-value="(value: boolean | 'indeterminate') => (deleteUnused = value === true)"
        />
        <span>Also delete the clusters and users the deleted contexts leave unused in their own files</span>
      </label>

      <p v-if="previewError" class="text-sm text-status-error" data-testid="kubeconfig-delete-preview-error">{{ previewError }}</p>
      <p v-else-if="!preview" class="text-sm text-muted-foreground">Working out what goes…</p>
      <div v-else class="max-h-64 space-y-3 overflow-auto text-sm" data-testid="kubeconfig-delete-preview">
        <div v-for="group in groups" :key="group.file">
          <p class="font-medium">{{ group.file }}</p>
          <p v-for="kind in group.kinds" :key="kind.kind" class="break-words pl-3">
            <span class="text-muted-foreground">{{ kind.kind }}</span> {{ kind.names.join(', ') }}
          </p>
        </div>
        <div v-if="preview.kept.length" data-testid="kubeconfig-delete-kept">
          <p class="font-medium">Stays</p>
          <p v-for="kept in preview.kept" :key="`${kept.kind}/${kept.file}/${kept.name}`" class="pl-3">
            <span class="text-muted-foreground">{{ kept.kind }}</span> {{ kept.name }} ({{ labelOf(kept.file) }}) — {{ kept.reason }}
          </p>
        </div>
        <div v-if="preview.revealed.length" data-testid="kubeconfig-delete-revealed">
          <p class="font-medium">Takes effect instead</p>
          <p v-for="ref in preview.revealed" :key="`${ref.kind}/${ref.file}/${ref.name}`" class="pl-3">
            <span class="text-muted-foreground">{{ ref.kind }}</span> {{ ref.name }} ({{ labelOf(ref.file) }})
          </p>
        </div>
      </div>

      <ul v-if="warnings.length" class="space-y-1 text-sm" data-testid="kubeconfig-delete-warnings">
        <li v-for="warning in warnings" :key="warning" class="flex gap-1.5 text-status-warning">
          <AlertTriangle class="mt-0.5 size-4 shrink-0" />
          <span>{{ warning }}</span>
        </li>
      </ul>
      <p v-if="stale" class="text-sm text-status-error" data-testid="kubeconfig-delete-stale">
        The file changed since this dialog opened. Close it and try again.
      </p>
      <p v-else-if="error" class="text-sm text-status-error" data-testid="kubeconfig-delete-error">{{ error }}</p>

      <DialogFooter>
        <Button variant="outline" @click="$emit('update:open', false)">Cancel</Button>
        <Button variant="destructive" :disabled="!canDelete" data-testid="kubeconfig-delete-confirm" @click="confirm">
          {{ edit.saving.value ? 'Deleting…' : `Delete ${count}` }}
        </Button>
      </DialogFooter>
    </DialogContent>
  </Dialog>
</template>
