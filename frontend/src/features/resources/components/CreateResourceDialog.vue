<script lang="ts" setup>
/**
 * CreateResourceDialog — create one object of a table's kind from a form
 * Hosted by ActionDialogs (custom dialog 'action.createResource'),
 * so it closes on a route change and when its cluster leaves the catalog
 * (dismissActionDialogs), and is mounted only while open — the values,
 * Secret data included, go with it.
 *
 * Curated kinds get a full form, every other kind a short one (name, namespace,
 * labels) at once and, when the cluster's schema arrives, the fields built
 * from it (required ones shown, the rest through "Add field" and
 * "Add <item>"). Required fields the form cannot edit are listed as "Set in
 * YAML", and Open in YAML becomes the main button. The preview is plain text
 * (no Monaco) with Secret and password values masked. Logic:
 * useCreateResourceForm and useSchemaForm.
 */
import { computed, onUnmounted, useId } from 'vue'
import {
  Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle,
} from '@/components/ui/dialog'
import { Button } from '@/components/ui/button'
import { KeyboardHint } from '@/components/ui/kbd'
import { useDialogKeyboard } from '@/composables/keyboard/useDialogKeyboard'
import { useActionDialogsStore } from '@/stores/actionDialogsStore'
import FormFieldInput from './createForm/FormFieldInput.vue'
import SchemaObjectEditor from './createForm/SchemaObjectEditor.vue'
import { useCreateResourceForm } from '../composables/useCreateResourceForm'
import { apiVersionOf } from '../createForm/fieldModel'
import type { CreateResourceContext } from '../createForm/dialogContext'

const props = defineProps<{
  open: boolean
  context: CreateResourceContext
}>()

const emit = defineEmits<{ 'update:open': [value: boolean] }>()

function close(): void {
  emit('update:open', false)
}

const {
  form, values, fieldErrors, generalErrors, showPreview, preview, busy,
  deniedHint, canCreate, setValue, togglePreview, create, openInYaml,
  schemaState, schemaLoading, yamlOnly,
} = useCreateResourceForm(props.context, close)

const kind = computed(() => props.context.target.kind)
const apiVersion = computed(() => apiVersionOf(props.context.target))
/** Required fields only YAML can set: Open in YAML leads, Create stays beside it. */
const yamlFirst = computed(() => yamlOnly.value.length > 0)

// Keyboard: Esc cancels, Enter creates (a textarea keeps Enter for newlines).
const store = useActionDialogsStore()
const dialogId = `create-resource-${useId()}`
store.pushDialog(dialogId)
onUnmounted(() => store.popDialog(dialogId))

const { dialogRef } = useDialogKeyboard({
  open: computed(() => props.open),
  onCancel: close,
  onConfirm: () => void create(),
  depth: computed(() => store.getDialogDepth(dialogId)),
  // The schema form has Add / Remove buttons: Enter on one presses it.
  enterOnFocusedButton: 'click',
})
</script>

<template>
  <Dialog :open="open" @update:open="emit('update:open', $event)">
    <DialogContent ref="dialogRef" class="max-w-2xl">
      <DialogHeader class="pb-3 border-b border-border">
        <DialogTitle class="font-medium">Create {{ kind }}</DialogTitle>
      </DialogHeader>

      <DialogDescription class="pt-1 font-mono text-xs">{{ apiVersion }}</DialogDescription>

      <div class="flex max-h-[60vh] flex-col gap-4 overflow-y-auto py-2 pr-1">
        <p v-if="!form.curated && !schemaState" class="rounded-sm bg-muted p-3 text-sm text-muted-foreground">
          <template v-if="schemaLoading">Loading fields…</template>
          <template v-else>This form sets the name and labels. If {{ kind }} needs more, open it in YAML and add the rest.</template>
        </p>
        <p v-if="yamlFirst" class="rounded-sm bg-muted p-3 text-sm text-muted-foreground">
          Set in YAML: <span class="font-mono">{{ yamlOnly.join(', ') }}</span>
        </p>
        <p v-if="deniedHint" class="rounded-sm border border-destructive/40 p-3 text-sm text-destructive">
          {{ deniedHint }}
        </p>

        <template v-if="!showPreview">
          <FormFieldInput
            v-for="field in form.fields"
            :key="field.key"
            :field="field"
            :model-value="values[field.key]"
            :error="fieldErrors[field.key]"
            @update:model-value="setValue(field.key, $event)"
          />
          <SchemaObjectEditor v-if="schemaState" :node="schemaState.root" :value="schemaState.value" path="" />
        </template>
        <pre v-else class="max-h-[50vh] overflow-auto rounded-md bg-muted p-3 font-mono text-xs">{{ preview }}</pre>

        <ul v-if="generalErrors.length > 0" class="flex flex-col gap-1 text-sm text-destructive">
          <li v-for="(message, index) in generalErrors" :key="index">{{ message }}</li>
        </ul>
      </div>

      <DialogFooter class="sm:justify-between">
        <Button :variant="yamlFirst ? 'default' : 'outline'" tabindex="-1" :disabled="busy" @click="openInYaml">
          Open in YAML
        </Button>
        <div class="flex gap-2">
          <Button variant="outline" tabindex="-1" @click="close">
            Cancel
            <KeyboardHint>Esc</KeyboardHint>
          </Button>
          <Button variant="outline" tabindex="-1" :disabled="busy" @click="togglePreview">
            {{ showPreview ? 'Back to form' : 'Preview' }}
          </Button>
          <Button :variant="yamlFirst ? 'outline' : 'default'" :disabled="!canCreate" tabindex="-1" @click="create">
            {{ busy ? 'Creating…' : 'Create' }}
            <KeyboardHint>Enter</KeyboardHint>
          </Button>
        </div>
      </DialogFooter>
    </DialogContent>
  </Dialog>
</template>
