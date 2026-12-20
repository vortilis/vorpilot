<script setup lang="ts">
/**
 * ResourcesEditor — a container's requests and limits: CPU, memory and
 * ephemeral storage as quantities, and rows for any other resource
 * (nvidia.com/gpu, hugepages-2Mi) beside them in the same maps.
 */
import { inject } from 'vue'
import DocField from '../createForm/DocField.vue'
import KeyValueEditor from '../createForm/KeyValueEditor.vue'
import { FORM_DOC } from '../../createForm/formDocContext'
import { fieldError, readExtraRows, writeExtraRows, type Row } from '../../createForm/formDoc'
import { toFieldPath, type Path } from '../../createForm/objectPath'

const props = defineProps<{
  /** The container. */
  path: Path
}>()

const { doc } = inject(FORM_DOC)!

const STANDARD = ['cpu', 'memory', 'ephemeral-storage'] as const
const GROUPS = [
  { key: 'requests', title: 'Requests', hint: 'What the scheduler reserves on a node' },
  { key: 'limits', title: 'Limits', hint: 'The most the container may use' },
] as const
const LABELS: Record<(typeof STANDARD)[number], { label: string; placeholder: string }> = {
  cpu: { label: 'CPU', placeholder: '250m' },
  memory: { label: 'Memory', placeholder: '256Mi' },
  'ephemeral-storage': { label: 'Ephemeral storage', placeholder: '1Gi' },
}

const mapPath = (group: string): Path => [...props.path, 'resources', group]

function setExtra(group: string, rows: { key: string; value: string; id?: number }[]): void {
  const withIds: Row[] = rows.map((row, index) => ({ id: row.id ?? -(index + 1), key: row.key, value: row.value }))
  writeExtraRows(doc, mapPath(group), withIds, 'quantity', STANDARD)
}
</script>

<template>
  <div class="grid grid-cols-2 gap-4">
    <div v-for="group in GROUPS" :key="group.key" class="flex flex-col gap-3">
      <div>
        <div class="text-sm font-medium">{{ group.title }}</div>
        <p v-if="doc.errors[toFieldPath(mapPath(group.key))]" class="text-xs text-destructive">
          {{ doc.errors[toFieldPath(mapPath(group.key))] }}
        </p>
        <p v-else class="text-xs text-muted-foreground">{{ group.hint }}</p>
      </div>
      <DocField
        v-for="resource in STANDARD"
        :key="resource"
        :path="[...mapPath(group.key), resource]"
        :label="LABELS[resource].label"
        type="quantity"
        :placeholder="LABELS[resource].placeholder"
        mono
      />
      <div class="flex flex-col gap-1.5">
        <span class="text-sm font-medium">Other resources</span>
        <KeyValueEditor
          :model-value="readExtraRows(doc, mapPath(group.key), STANDARD)"
          key-placeholder="nvidia.com/gpu"
          value-placeholder="1"
          :invalid="Boolean(fieldError(doc, [...mapPath(group.key), '*']))"
          @update:model-value="setExtra(group.key, $event)"
        />
        <p v-if="fieldError(doc, [...mapPath(group.key), '*'])" class="text-xs text-destructive">
          {{ fieldError(doc, [...mapPath(group.key), '*']) }}
        </p>
      </div>
    </div>
  </div>
</template>
