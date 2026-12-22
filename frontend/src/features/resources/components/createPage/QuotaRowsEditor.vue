<script setup lang="ts">
/**
 * QuotaRowsEditor — the quota's rows of one kind: a count of another kind
 * (picked from the kinds the cluster serves, or typed as count/…), a
 * StorageClass's storage or PVCs (the class picked or typed), or any other
 * resource typed as its quota name (requests.nvidia.com/gpu). Each row has
 * its value and its error; the rows live in the form (useQuotaForm), which
 * writes them into spec.hard.
 */
import { computed } from 'vue'
import { Plus, X } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import ChoiceMenu from '@/components/ChoiceMenu.vue'
import SearchSelect from '@/components/SearchSelect.vue'
import { CLASS_RESOURCES, type ClassResource, type QuotaRow, type QuotaRowKind } from '../../createForm/quotaKinds'
import { MAX_NAMES, pickerProblem } from '../../composables/usePickerList'
import type { QuotaForm } from '../../composables/useQuotaForm'

const props = defineProps<{
  form: QuotaForm
  kind: QuotaRowKind
  title: string
  hint: string
  addLabel: string
}>()

const rows = computed(() => props.form.rows.value.filter(row => row.kind === props.kind))
const classes = props.form.storageClasses
const classOptions = computed(() => classes.names.value.map(value => ({ value })))
/** Why the class list may be short: not readable, or cut. */
const classHint = computed(() =>
  pickerProblem(classes.status.value) || (classes.truncated.value ? `Only the first ${MAX_NAMES} classes are listed; type others.` : ''))

function openClasses(open: boolean): void {
  if (open) props.form.storageClasses.open()
}

const update = (row: QuotaRow, patch: Record<string, unknown>) => props.form.updateRow(row.id, patch as Partial<QuotaRow>)
</script>

<template>
  <section class="flex flex-col gap-2" :data-testid="`quota-rows-${kind}`">
    <h3 class="text-sm font-medium">{{ title }}</h3>
    <p class="text-xs text-muted-foreground">{{ hint }}</p>
    <div v-for="row in rows" :key="row.id" class="flex flex-col gap-1" data-testid="quota-row">
      <div class="flex items-center gap-2">
        <div v-if="row.kind === 'count'" class="w-80">
          <SearchSelect
            :model-value="row.target" :options="form.countOptions.value" allow-typed placeholder="Choose a kind…"
            aria-label="Kind" data-testid="quota-row-kind" @update:model-value="value => update(row, { target: value.trim() })"
          />
        </div>
        <template v-else-if="row.kind === 'class'">
          <div class="w-60">
            <SearchSelect
              :model-value="row.className" :options="classOptions" allow-typed placeholder="Choose a StorageClass…"
              :loading="classes.status.value === 'loading'" aria-label="StorageClass"
              data-testid="quota-row-class" @update:open="openClasses"
              @update:model-value="value => update(row, { className: value.trim() })"
            />
          </div>
          <div class="w-48">
            <ChoiceMenu
              :model-value="row.resource" wide name="Counts" :options="CLASS_RESOURCES"
              @update:model-value="(value: ClassResource) => update(row, { resource: value })"
            />
          </div>
        </template>
        <Input
          v-else :model-value="row.key" class="w-80 font-mono" placeholder="requests.nvidia.com/gpu" aria-label="Resource"
          data-testid="quota-row-key"
          @update:model-value="value => update(row, { key: String(value) })"
        />
        <Input
          :model-value="row.value" class="w-32 font-mono" :placeholder="row.kind === 'class' && row.resource === 'requests.storage' ? '100Gi' : '10'"
          :aria-invalid="Boolean(form.rowError(row)) || undefined" aria-label="Value" data-testid="quota-row-value"
          @update:model-value="value => update(row, { value: String(value) })"
        />
        <Button variant="ghost" size="sm" aria-label="Remove row" @click="form.removeRow(row.id)">
          <X class="size-3.5" />
        </Button>
      </div>
      <p v-if="form.rowError(row)" class="text-xs text-destructive">{{ form.rowError(row) }}</p>
    </div>
    <p v-if="kind === 'class' && rows.length > 0 && classHint" class="text-xs text-muted-foreground">{{ classHint }}</p>
    <Button variant="outline" size="sm" class="self-start" :data-testid="`quota-add-${kind}`" @click="form.addRow(kind)">
      <Plus class="size-3.5" />
      {{ addLabel }}
    </Button>
  </section>
</template>
