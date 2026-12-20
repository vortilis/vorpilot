<script setup lang="ts">
/**
 * VolumeItemsEditor — what a ConfigMap or Secret volume puts in its directory:
 * all keys as files (no items), or only the listed keys, each at a path of
 * its own with its own mode; and the mode of the files (defaultMode). Modes
 * are typed in octal (0644) and stored as numbers (valueTypes.ts).
 */
import { computed, inject } from 'vue'
import { Plus, X } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import DocField from '../createForm/DocField.vue'
import KeyPicker from './KeyPicker.vue'
import PathErrors from './PathErrors.vue'
import { FORM_DOC } from '../../createForm/formDocContext'
import { addElement, readText, removeElement } from '../../createForm/formDoc'
import { itemId } from '../../createForm/itemIds'
import { getAt, type Path } from '../../createForm/objectPath'
import type { KeySource, ObjectKeys } from '../../composables/useObjectKeys'

const props = defineProps<{
  /** The volume's configMap or secret source. */
  path: Path
  source: KeySource
  keys: ObjectKeys
}>()

const { doc } = inject(FORM_DOC)!
const itemsPath = computed(() => [...props.path, 'items'])
const items = computed(() => {
  const list = getAt(doc.object, itemsPath.value)
  return Array.isArray(list) ? (list as object[]) : []
})
const objectName = computed(() => readText(doc, [...props.path, props.source === 'secrets' ? 'secretName' : 'name'], 'string'))
</script>

<template>
  <div class="flex flex-col gap-2">
    <div class="grid grid-cols-2 gap-2">
      <DocField
        :path="[...path, 'defaultMode']" label="File mode" type="octal" :rules="{ min: 0, max: 511 }" mono placeholder="0644"
      />
    </div>
    <div class="text-sm font-medium">Keys as files</div>
    <p class="text-xs text-muted-foreground">None listed: every key becomes a file named after it.</p>
    <PathErrors :paths="[itemsPath, ...items.map((_, index) => [...itemsPath, index])]" />
    <div
      v-for="(item, index) in items"
      :key="itemId(item)"
      class="grid grid-cols-[1fr_1fr_8rem_auto] items-start gap-2"
      data-testid="volume-item"
    >
      <KeyPicker :path="[...itemsPath, index, 'key']" :source="source" :object-name="objectName" :keys="keys" with-binary required />
      <DocField :path="[...itemsPath, index, 'path']" label="File path" required mono placeholder="config.yaml" />
      <DocField :path="[...itemsPath, index, 'mode']" label="Mode" type="octal" :rules="{ min: 0, max: 511 }" mono placeholder="0644" />
      <Button variant="ghost" size="icon" class="mt-6 shrink-0" :title="`Remove key ${index + 1}`" @click="removeElement(doc, itemsPath, index)">
        <X class="size-4" />
      </Button>
    </div>
    <Button variant="outline" size="sm" class="self-start" @click="addElement(doc, itemsPath, {})">
      <Plus class="size-3.5" />
      Add key
    </Button>
  </div>
</template>
