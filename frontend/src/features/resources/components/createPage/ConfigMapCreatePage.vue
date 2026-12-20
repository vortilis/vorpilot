<script setup lang="ts">
/**
 * ConfigMapCreatePage — the create page of a ConfigMap: its keys and values
 * (typed, or read from files: text into data, anything else into binaryData),
 * their size in the request against the 1 MiB limits, and immutable, in the frame every
 * create page shares (CreatePageShell). State: useConfigMapForm, created here
 * so the frame's fields and the rows edit one object.
 */
import CreatePageShell from './CreatePageShell.vue'
import DataRowsEditor from './DataRowsEditor.vue'
import DocField from '../createForm/DocField.vue'
import { useContextStore } from '@/stores/contextStore'
import { useConfigMapForm } from '../../composables/useConfigMapForm'
import { MAX_MANIFEST_BYTES, formatSize } from '../../createForm/objectSize'
import { IMMUTABLE_OPTIONS } from '../../createForm/dataRows'
import { pageModel } from '../../composables/useCreatePage'
import type { CreateTarget } from '../../createForm/createTargets'

const props = defineProps<{
  clusterId: string
  target: CreateTarget
  startNamespace: string
}>()

const context = useContextStore()
const form = useConfigMapForm({
  clusterId: props.clusterId,
  target: props.target,
  namespace: props.startNamespace || context.namespace || '',
})

const model = pageModel(form, { dirty: form.dirty })
</script>

<template>
  <CreatePageShell :cluster-id="clusterId" :target="target" :model="model">
    <section class="flex flex-col gap-3">
      <div class="flex items-baseline justify-between gap-2">
        <h2 class="text-sm font-medium">Data</h2>
        <span class="text-xs text-muted-foreground" data-testid="data-size">
          {{ formatSize(form.sendSize.value) }} of {{ formatSize(MAX_MANIFEST_BYTES) }}
        </span>
      </div>
      <p v-if="form.doc.errors.data" class="text-sm text-destructive" data-testid="data-error">{{ form.doc.errors.data }}</p>
      <p v-if="form.doc.errors.binaryData" class="text-sm text-destructive">{{ form.doc.errors.binaryData }}</p>
      <DataRowsEditor :rows="form.rows.value" :error-of="form.errorOf" @update:rows="form.setRows" />
    </section>
    <div class="max-w-xs">
      <DocField
        :path="['immutable']" label="Immutable" kind="choice" type="boolean" :options="IMMUTABLE_OPTIONS"
        hint="The data of an immutable ConfigMap cannot be changed later."
      />
    </div>
  </CreatePageShell>
</template>
