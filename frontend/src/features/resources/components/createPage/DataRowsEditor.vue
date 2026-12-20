<script setup lang="ts">
/**
 * DataRowsEditor — the keys and values of a ConfigMap or Secret: a row per
 * key, its value typed or read from a file (DataValueInput), "Add key" and
 * "Add from file" (a row keyed by the file's name). A key's error shows under
 * its row at once (a bad or repeated key) or after the server's answer. The
 * rows are the form's (useConfigMapForm / useSecretForm), not this editor's:
 * every edit emits the whole list.
 */
import { ref } from 'vue'
import { FileUp, Plus, X } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import DataValueInput from './DataValueInput.vue'
import { newRow, type DataRow, type DataValue } from '../../createForm/dataRows'
import { readFileValue } from '../../createForm/fileValue'

const props = defineProps<{
  rows: readonly DataRow[]
  /** A row's error, or undefined. */
  errorOf: (row: DataRow) => string | undefined
  secret?: boolean
}>()

const emit = defineEmits<{ 'update:rows': [rows: DataRow[]] }>()

const picker = ref<HTMLInputElement | null>(null)
const fileError = ref('')

function update(index: number, patch: Partial<DataRow>): void {
  emit('update:rows', props.rows.map((row, i) => (i === index ? { ...row, ...patch } : row)))
}

function setValue(index: number, value: DataValue): void {
  update(index, { text: value.text, binary: value.binary })
}

/** A file read into a row: its value, and its name as the key when none is typed yet (one edit). */
function setFromFile(index: number, value: DataValue, name: string): void {
  update(index, { text: value.text, binary: value.binary, key: props.rows[index].key || name })
}

function remove(index: number): void {
  emit('update:rows', props.rows.filter((_, i) => i !== index))
}

function add(): void {
  emit('update:rows', [...props.rows, newRow()])
}

async function addFromFile(event: Event): Promise<void> {
  const input = event.target as HTMLInputElement
  const file = input.files?.[0]
  input.value = ''
  if (!file) return
  const read = await readFileValue(file)
  fileError.value = read.ok ? '' : read.error
  if (read.ok) emit('update:rows', [...props.rows, newRow(file.name, read.value)])
}
</script>

<template>
  <div class="flex flex-col gap-3">
    <div v-for="(row, index) in rows" :key="row.id" class="flex flex-col gap-1" data-testid="data-row">
      <div class="flex items-start gap-2">
        <Input
          :model-value="row.key"
          placeholder="key"
          class="w-56 shrink-0 font-mono"
          aria-label="Key"
          spellcheck="false"
          autocomplete="off"
          :aria-invalid="Boolean(errorOf(row)) || undefined"
          @update:model-value="update(index, { key: String($event).trim() })"
        />
        <DataValueInput
          :model-value="row"
          :secret="secret"
          :label="`Value of ${row.key || 'the new key'}`"
          :invalid="Boolean(errorOf(row))"
          @update:model-value="setValue(index, $event)"
          @file="(value, name) => setFromFile(index, value, name)"
        />
        <Button variant="ghost" size="icon" class="size-9 shrink-0" :aria-label="`Remove ${row.key || 'the key'}`" @click="remove(index)">
          <X class="size-4" />
        </Button>
      </div>
      <p v-if="errorOf(row)" class="text-xs text-destructive" data-testid="data-row-error">{{ errorOf(row) }}</p>
    </div>
    <div class="flex items-center gap-2">
      <Button variant="outline" size="sm" class="gap-1" @click="add">
        <Plus class="size-3.5" />
        Add key
      </Button>
      <Button variant="outline" size="sm" class="gap-1" @click="picker?.click()">
        <FileUp class="size-3.5" />
        Add from file
      </Button>
      <input ref="picker" type="file" class="hidden" aria-label="Add a key from a file" @change="addFromFile">
    </div>
    <p v-if="fileError" class="text-xs text-destructive">{{ fileError }}</p>
  </div>
</template>
