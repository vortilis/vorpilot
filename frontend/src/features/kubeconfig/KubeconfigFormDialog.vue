<!--
  KubeconfigFormDialog — the form of a kubeconfig edit that asks for a value:
  a name (rename, new context), a namespace (picked from the cluster's own
  when they could be read, typed when not), a cluster or user to use. The
  picks are SearchSelects (the app's list with search, never a native
  select): a file may hold hundreds of users, a cluster hundreds of
  namespaces. Shows the edit's warnings, Go's refusal when there is one, and —
  when a file changed since the dialog opened (stale) — says so and does not
  let it save: its warnings were worked out on the old files.

  Names follow Go's rule (validEntryName): not empty, no blanks around, no
  control characters. Keyboard: Enter saves, Escape closes (useDialogKeyboard,
  stacked like ConfirmDialog); while a list is open, Enter picks in it.
-->
<script setup lang="ts">
import { computed, onUnmounted, ref, useId, watch } from 'vue'
import { AlertTriangle } from 'lucide-vue-next'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import SearchSelect, { type SearchSelectOption } from '@/components/SearchSelect.vue'
import { useDialogKeyboard } from '@/composables/keyboard/useDialogKeyboard'
import { useActionDialogsStore } from '@/stores/actionDialogsStore'

export interface FormValues {
  name: string
  namespace: string
  pick: string
}

const props = defineProps<{
  open: boolean
  title: string
  description: string
  confirmLabel: string
  /** A required name field */
  nameField?: { label: string; initial: string }
  /**
   * An optional namespace field (empty clears it): a pick from the cluster's
   * namespaces when they could be read (options), a text field when not (null)
   */
  namespaceField?: { label: string; initial: string; options: string[] | null; loading: boolean }
  /** A pick from options; noneLabel offers no value */
  pickField?: { label: string; options: string[]; noneLabel?: string; initial: string }
  warnings: string[]
  stale: boolean
  saving: boolean
  error: string
}>()

const emit = defineEmits<{
  'update:open': [value: boolean]
  submit: [values: FormValues]
}>()

const name = ref('')
const namespace = ref('')
const pick = ref('')

watch(() => props.open, (open) => {
  if (!open) return
  name.value = props.nameField?.initial ?? ''
  namespace.value = props.namespaceField?.initial ?? ''
  pick.value = props.pickField?.initial ?? ''
}, { immediate: true })

/** Go's rule for a name (validEntryName). */
function validName(value: string): boolean {
  return value !== '' && value === value.trim() && value.length <= 253 && !/[\u0000-\u001f\u007f]/.test(value)
}

const invalid = computed(() => {
  if (props.nameField && !validName(name.value)) return 'Enter a name without spaces around it.'
  if (props.namespaceField && namespace.value !== '' && !validName(namespace.value)) return 'Enter a namespace without spaces around it.'
  if (props.pickField && !props.pickField.noneLabel && pick.value === '') return `Choose a ${props.pickField.label.toLowerCase()}.`
  return ''
})

const unchanged = computed(() =>
  (!props.nameField || name.value === props.nameField.initial) &&
  (!props.namespaceField || namespace.value === props.namespaceField.initial) &&
  (!props.pickField || pick.value === props.pickField.initial) &&
  !(props.nameField && props.pickField)) // a new context is never "unchanged"

const canSave = computed(() => !props.stale && !props.saving && !invalid.value && !unchanged.value)

/**
 * A list's "none" (the empty value) as a SearchSelect value: blanks around
 * are not allowed in a name or namespace (validName), so no option is it.
 */
const NONE = ' none'

/** A two-way value of a list, with "none" for the empty value when offered. */
function listModel(value: typeof pick, offersNone: () => boolean) {
  return computed({
    get: () => (value.value === '' && offersNone() ? NONE : value.value),
    set: (picked: string) => { value.value = picked === NONE ? '' : picked },
  })
}

const pickModel = listModel(pick, () => !!props.pickField?.noneLabel)
const namespaceModel = listModel(namespace, () => true)
/** An open list owns Enter (it picks an item); the form saves only when none is. */
const pickOpen = ref(false)
const namespaceOpen = ref(false)

const pickOptions = computed<SearchSelectOption[]>(() => [
  ...(props.pickField?.noneLabel ? [{ value: NONE, label: props.pickField.noneLabel }] : []),
  ...(props.pickField?.options ?? []).map(value => ({ value })),
])

/** The cluster's namespaces, the current one kept even when the list lacks it. */
const namespaceOptions = computed<SearchSelectOption[] | null>(() => {
  const options = props.namespaceField?.options
  if (!options) return null
  const initial = props.namespaceField?.initial ?? ''
  const names = initial && !options.includes(initial) ? [initial, ...options] : options
  return [{ value: NONE, label: 'default (none set)' }, ...names.map(value => ({ value }))]
})

function submit(): void {
  if (!canSave.value) return
  emit('submit', { name: name.value, namespace: namespace.value, pick: pick.value })
}

const store = useActionDialogsStore()
const dialogId = `kubeconfig-form-${useId()}`
watch(() => props.open, (open) => (open ? store.pushDialog(dialogId) : store.popDialog(dialogId)), { immediate: true })
onUnmounted(() => store.popDialog(dialogId))
const { dialogRef } = useDialogKeyboard({
  open: computed(() => props.open),
  onCancel: () => emit('update:open', false),
  onConfirm: () => { if (!pickOpen.value && !namespaceOpen.value) submit() },
  depth: computed(() => store.getDialogDepth(dialogId)),
})
</script>

<template>
  <Dialog :open="open" @update:open="$emit('update:open', $event)">
    <DialogContent ref="dialogRef" class="max-w-md">
      <DialogHeader class="border-b border-border pb-3" data-testid="kubeconfig-form-dialog">
        <DialogTitle class="font-medium">{{ title }}</DialogTitle>
      </DialogHeader>
      <DialogDescription>{{ description }}</DialogDescription>

      <div class="space-y-3">
        <label v-if="nameField" class="block space-y-1 text-sm">
          <span class="text-muted-foreground">{{ nameField.label }}</span>
          <Input v-model="name" data-testid="kubeconfig-form-name" />
        </label>
        <div v-if="pickField" class="space-y-1 text-sm">
          <span class="text-muted-foreground">{{ pickField.label }}</span>
          <SearchSelect
            v-model="pickModel"
            v-model:open="pickOpen"
            :options="pickOptions"
            placeholder="Choose…"
            :search-placeholder="`Search ${pickField.label.toLowerCase()}s…`"
            :empty-text="`No ${pickField.label.toLowerCase()} found.`"
            data-testid="kubeconfig-form-pick"
          />
        </div>
        <div v-if="namespaceField" class="space-y-1 text-sm">
          <span class="text-muted-foreground">{{ namespaceField.label }}</span>
          <Button v-if="namespaceField.loading" variant="outline" class="w-full justify-start font-normal" disabled>
            Loading namespaces…
          </Button>
          <SearchSelect
            v-else-if="namespaceOptions"
            v-model="namespaceModel"
            v-model:open="namespaceOpen"
            :options="namespaceOptions"
            search-placeholder="Search namespaces…"
            empty-text="No namespace found."
            data-testid="kubeconfig-form-namespace-pick"
          />
          <template v-else>
            <Input v-model="namespace" placeholder="default" data-testid="kubeconfig-form-namespace" />
            <p class="text-xs text-muted-foreground" data-testid="kubeconfig-form-namespace-hint">
              The cluster's namespaces could not be read (it is not connected, or listing them is not allowed): type one.
            </p>
          </template>
        </div>
      </div>

      <ul v-if="warnings.length" class="space-y-1 text-sm" data-testid="kubeconfig-form-warnings">
        <li v-for="warning in warnings" :key="warning" class="flex gap-1.5 text-status-warning">
          <AlertTriangle class="mt-0.5 size-4 shrink-0" />
          <span>{{ warning }}</span>
        </li>
      </ul>
      <p v-if="stale" class="text-sm text-status-error" data-testid="kubeconfig-form-stale">
        The file changed since this dialog opened. Close it and try again.
      </p>
      <p v-else-if="error" class="text-sm text-status-error" data-testid="kubeconfig-form-error">{{ error }}</p>
      <p v-else-if="invalid && !unchanged" class="text-sm text-muted-foreground">{{ invalid }}</p>

      <DialogFooter>
        <Button variant="outline" @click="$emit('update:open', false)">Cancel</Button>
        <Button :disabled="!canSave" data-testid="kubeconfig-form-save" @click="submit">
          {{ saving ? 'Saving…' : confirmLabel }}
        </Button>
      </DialogFooter>
    </DialogContent>
  </Dialog>
</template>
