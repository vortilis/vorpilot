<script setup lang="ts">
/**
 * MountsEditor — where a container mounts the pod's volumes: a volume (the
 * pod's volumes, and a StatefulSet's volume claim templates), a path, a sub
 * path, read-only. A mount of a volume that is no longer there keeps its name
 * so the server can say what is wrong.
 */
import { computed, inject } from 'vue'
import { Plus, X } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import DocField from '../createForm/DocField.vue'
import PathErrors from './PathErrors.vue'
import { FORM_DOC } from '../../createForm/formDocContext'
import { addElement, removeElement } from '../../createForm/formDoc'
import { itemId } from '../../createForm/itemIds'
import { getAt, type Path } from '../../createForm/objectPath'

const props = defineProps<{
  /** The container. */
  path: Path
  /** Names a mount may use: the volumes and volume claim templates. */
  volumeNames: readonly string[]
}>()

const { doc } = inject(FORM_DOC)!
const mountsPath = computed(() => [...props.path, 'volumeMounts'])
const mounts = computed(() => {
  const list = getAt(doc.object, mountsPath.value)
  return Array.isArray(list) ? (list as object[]) : []
})

function volumeOptions(index: number) {
  const current = getAt(doc.object, [...mountsPath.value, index, 'name'])
  const names = [...props.volumeNames]
  if (typeof current === 'string' && current && !names.includes(current)) names.push(current)
  return [{ value: '', label: 'Choose…' }, ...names.map(value => ({ value, label: value }))]
}

const READ_ONLY = [
  { value: '', label: 'Read-write' },
  { value: 'true', label: 'Read-only' },
]
</script>

<template>
  <div class="flex flex-col gap-2">
    <div class="text-sm font-medium">Volume mounts</div>
    <PathErrors :paths="[mountsPath, ...mounts.map((_, index) => [...mountsPath, index])]" />
    <p v-if="volumeNames.length === 0 && mounts.length === 0" class="text-xs text-muted-foreground">
      Add volumes on the Pod tab first.
    </p>
    <div
      v-for="(mount, index) in mounts"
      :key="itemId(mount)"
      class="grid grid-cols-[1fr_1.5fr_1fr_auto_auto] items-start gap-2 rounded-md bg-muted/40 p-3"
      data-testid="volume-mount"
    >
      <DocField :path="[...mountsPath, index, 'name']" label="Volume" kind="choice" :options="volumeOptions(index)" required />
      <DocField :path="[...mountsPath, index, 'mountPath']" label="Mount path" required mono placeholder="/data" />
      <DocField :path="[...mountsPath, index, 'subPath']" label="Sub path" mono />
      <DocField :path="[...mountsPath, index, 'readOnly']" label="Access" kind="choice" type="boolean" :options="READ_ONLY" />
      <Button variant="ghost" size="icon" class="mt-6 shrink-0" :title="`Remove mount ${index + 1}`" @click="removeElement(doc, mountsPath, index)">
        <X class="size-4" />
      </Button>
    </div>
    <Button
      v-if="volumeNames.length > 0 || mounts.length > 0"
      variant="outline" size="sm" class="self-start"
      @click="addElement(doc, mountsPath, {})"
    >
      <Plus class="size-3.5" />
      Add mount
    </Button>
  </div>
</template>
