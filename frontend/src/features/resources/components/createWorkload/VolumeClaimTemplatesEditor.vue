<script setup lang="ts">
/**
 * VolumeClaimTemplatesEditor — a StatefulSet's volume claim templates: each
 * replica gets its own PVC made from one. A name (what containers mount), a
 * StorageClass (StorageClassChoice: the cluster's default, none, or one
 * picked from the cluster), a size and an access mode.
 */
import { computed, inject } from 'vue'
import { Plus, X } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import ChoiceMenu from '@/components/ChoiceMenu.vue'
import DocField from '../createForm/DocField.vue'
import StorageClassChoice from '../createPage/StorageClassChoice.vue'
import PathErrors from './PathErrors.vue'
import { FORM_DOC } from '../../createForm/formDocContext'
import { addElement, removeElement, writeValue } from '../../createForm/formDoc'
import { itemId } from '../../createForm/itemIds'
import { getAt, type Path } from '../../createForm/objectPath'
import { ACCESS_MODES, accessModeOf } from '../../createForm/pvcKinds'
import type { PickerList } from '../../composables/usePickerList'

defineProps<{
  storageClasses: PickerList
}>()

const { doc } = inject(FORM_DOC)!
const path: Path = ['spec', 'volumeClaimTemplates']

const templates = computed(() => {
  const list = getAt(doc.object, path)
  return Array.isArray(list) ? (list as object[]) : []
})

function add(): void {
  const taken = new Set(templates.value.map(t => (t as { metadata?: { name?: string } }).metadata?.name))
  let n = templates.value.length + 1
  while (taken.has(`data-${n}`)) n++
  addElement(doc, path, { metadata: { name: n === 1 && !taken.has('data') ? 'data' : `data-${n}` }, spec: { accessModes: ['ReadWriteOnce'] } })
}
</script>

<template>
  <div class="flex flex-col gap-2">
    <div class="text-sm font-medium">Volume claim templates</div>
    <p class="text-xs text-muted-foreground">Each replica gets its own volume from a template; containers mount it by name.</p>
    <PathErrors :paths="[path, ...templates.map((_, index) => [...path, index])]" />
    <div
      v-for="(template, index) in templates"
      :key="itemId(template)"
      class="flex flex-col gap-3 rounded-md bg-muted/40 p-3"
      data-testid="volume-claim-template"
    >
      <div class="grid grid-cols-[1fr_1fr_auto] items-start gap-2">
        <DocField :path="[...path, index, 'metadata', 'name']" label="Name" required mono />
        <DocField :path="[...path, index, 'spec', 'resources', 'requests', 'storage']" label="Size" type="quantity" required placeholder="10Gi" mono />
        <Button variant="ghost" size="icon" class="mt-6 shrink-0" :title="`Remove template ${index + 1}`" @click="removeElement(doc, path, index)">
          <X class="size-4" />
        </Button>
      </div>
      <div class="grid grid-cols-2 items-start gap-2">
        <StorageClassChoice :path="[...path, index, 'spec', 'storageClassName']" :classes="storageClasses" />
        <div class="flex flex-col gap-1.5">
          <span class="text-sm font-medium">Access mode</span>
          <ChoiceMenu
            wide name="Access mode" :options="ACCESS_MODES" :model-value="accessModeOf(doc.object, [...path, index, 'spec'])"
            @update:model-value="writeValue(doc, [...path, index, 'spec', 'accessModes'], [$event])"
          />
          <PathErrors :paths="[[...path, index, 'spec', 'accessModes']]" />
        </div>
      </div>
    </div>
    <Button variant="outline" size="sm" class="self-start" @click="add">
      <Plus class="size-3.5" />
      Add template
    </Button>
  </div>
</template>
