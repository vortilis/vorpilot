<script setup lang="ts">
/**
 * VolumesEditor — the pod's volumes: a name and one source — a ConfigMap, a
 * Secret or a PVC picked from the namespace (or typed), an empty directory, or
 * any other source the schema has (hostPath, NFS, CSI, projected…) through
 * Other fields. Switching the source drops the old one (variants.ts). A
 * ConfigMap or Secret also says which keys become files and their modes
 * (VolumeItemsEditor); the rest of a source (optional…) is in its own Other
 * fields.
 */
import { computed, inject } from 'vue'
import { Plus, X } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import ChoiceMenu from '@/components/ChoiceMenu.vue'
import DocField from '../createForm/DocField.vue'
import ObjectPicker from './ObjectPicker.vue'
import OtherFields from './OtherFields.vue'
import PathErrors from './PathErrors.vue'
import { FORM_DOC } from '../../createForm/formDocContext'
import { addElement, removeElement } from '../../createForm/formDoc'
import { itemId } from '../../createForm/itemIds'
import { getAt, type Path } from '../../createForm/objectPath'
import { setVolumeSource } from '../../createForm/variants'
import { OTHER_VOLUME_OWNED, VOLUME_SOURCES, volumeSourceOf, type VolumeSource } from '../../createForm/workloadOwnership'
import type { WorkloadSchema } from '../../composables/useWorkloadForm'
import type { PickerList } from '../../composables/usePickerList'
import type { ObjectKeys } from '../../composables/useObjectKeys'
import VolumeItemsEditor from './VolumeItemsEditor.vue'

const props = defineProps<{
  /** The pod's volumes list. */
  path: Path
  schema: WorkloadSchema | null
  schemaLoading: boolean
  configMaps: PickerList
  secrets: PickerList
  pvcs: PickerList
  keys: ObjectKeys
}>()

const { doc } = inject(FORM_DOC)!

const volumes = computed(() => {
  const list = getAt(doc.object, props.path)
  return Array.isArray(list) ? (list as object[]) : []
})

const SOURCES: { value: VolumeSource; label: string }[] = [
  { value: 'configMap', label: 'ConfigMap' },
  { value: 'secret', label: 'Secret' },
  { value: 'persistentVolumeClaim', label: 'PersistentVolumeClaim' },
  { value: 'emptyDir', label: 'Empty directory' },
  { value: 'other', label: 'Other source' },
]

const MEDIUMS = [
  { value: '', label: "The node's disk" },
  { value: 'Memory', label: 'Memory (tmpfs)' },
]

function add(): void {
  const taken = new Set(volumes.value.map(v => (v as Record<string, unknown>).name))
  let n = volumes.value.length + 1
  while (taken.has(`volume-${n}`)) n++
  addElement(doc, props.path, { name: `volume-${n}`, emptyDir: {} })
}

const sourceAt = (index: number) => volumeSourceOf(volumes.value[index])
</script>

<template>
  <div class="flex flex-col gap-2">
    <div class="text-sm font-medium">Volumes</div>
    <PathErrors :paths="[path]" />
    <div
      v-for="(volume, index) in volumes"
      :key="itemId(volume)"
      class="flex flex-col gap-3 rounded-md bg-muted/40 p-3"
      data-testid="pod-volume"
    >
      <div class="grid grid-cols-[1fr_auto_auto] items-start gap-2">
        <DocField :path="[...path, index, 'name']" label="Name" required mono />
        <div class="flex flex-col gap-1.5">
          <span class="text-sm font-medium">Source</span>
          <ChoiceMenu
            name="Source"
            :options="SOURCES"
            :model-value="sourceAt(index)"
            @update:model-value="setVolumeSource(doc, [...path, index], $event)"
          />
        </div>
        <Button variant="ghost" size="icon" class="mt-6 shrink-0" :title="`Remove volume ${index + 1}`" @click="removeElement(doc, path, index)">
          <X class="size-4" />
        </Button>
      </div>

      <!-- An "other source" volume shows its own errors through its Other fields. -->
      <PathErrors v-if="sourceAt(index) !== 'other'" :paths="[[...path, index]]" />
      <template v-if="sourceAt(index) === 'configMap'">
        <ObjectPicker :path="[...path, index, 'configMap', 'name']" label="ConfigMap" :picker="configMaps" required />
        <VolumeItemsEditor :path="[...path, index, 'configMap']" source="configmaps" :keys="keys" />
      </template>
      <template v-else-if="sourceAt(index) === 'secret'">
        <ObjectPicker :path="[...path, index, 'secret', 'secretName']" label="Secret" :picker="secrets" required />
        <VolumeItemsEditor :path="[...path, index, 'secret']" source="secrets" :keys="keys" />
      </template>
      <ObjectPicker
        v-else-if="sourceAt(index) === 'persistentVolumeClaim'"
        :path="[...path, index, 'persistentVolumeClaim', 'claimName']" label="PersistentVolumeClaim" :picker="pvcs" required
      />
      <div v-else-if="sourceAt(index) === 'emptyDir'" class="grid grid-cols-2 gap-2">
        <DocField :path="[...path, index, 'emptyDir', 'medium']" label="Stored in" kind="choice" :options="MEDIUMS" />
        <DocField :path="[...path, index, 'emptyDir', 'sizeLimit']" label="Size limit" type="quantity" placeholder="1Gi" mono />
      </div>

      <OtherFields
        v-if="sourceAt(index) === 'other'"
        :path="[...path, index]" :owned="OTHER_VOLUME_OWNED" :schema="schema" :loading="schemaLoading"
        title="Source fields"
      />
      <OtherFields
        v-else
        :path="[...path, index, sourceAt(index)]"
        :owned="VOLUME_SOURCES[sourceAt(index) as keyof typeof VOLUME_SOURCES]"
        :schema="schema" :loading="schemaLoading"
      />
    </div>
    <Button variant="outline" size="sm" class="self-start" @click="add">
      <Plus class="size-3.5" />
      Add volume
    </Button>
  </div>
</template>
