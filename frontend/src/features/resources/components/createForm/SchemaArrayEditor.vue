<script setup lang="ts">
/**
 * SchemaArrayEditor — a list of objects in a form drawn from a schema,
 * editing the form's object at path: each element is a SchemaObjectEditor
 * that starts with its required fields; "Add <item>" appends one, each can be
 * removed. An optional list can be removed as a whole. Elements are keyed by
 * their ids (itemIds.ts), so a removal keeps the others' typed text.
 */
import { computed, inject } from 'vue'
import { Plus, X } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import SchemaObjectEditor from './SchemaObjectEditor.vue'
import { singular, type ArrayNode } from '../../createForm/schemaModel'
import { initialObject } from '../../createForm/schemaView'
import { addElement, removeElement } from '../../createForm/formDoc'
import { itemId } from '../../createForm/itemIds'
import { FORM_DOC } from '../../createForm/formDocContext'
import { getAt, toFieldPath, type Path } from '../../createForm/objectPath'

const props = defineProps<{
  name: string
  node: ArrayNode
  path: Path
  required: boolean
}>()

const emit = defineEmits<{ remove: [] }>()

const context = inject(FORM_DOC)!
const doc = context.doc
const itemName = computed(() => singular(props.name))

const items = computed(() => {
  const list = getAt(doc.object, props.path)
  return Array.isArray(list) ? (list as object[]) : []
})

function add(): void {
  addElement(doc, props.path, initialObject(context.source()!, props.node.item))
}

function remove(index: number): void {
  removeElement(doc, props.path, index, { keepEmpty: props.required })
}

const errorAt = (path: Path) => doc.errors[toFieldPath(path)]
</script>

<template>
  <fieldset class="flex flex-col gap-3 rounded-md border border-border p-3">
    <legend class="flex items-center gap-1 px-1 text-sm font-medium">
      {{ name }}<span v-if="required" class="text-destructive"> *</span>
      <Button v-if="!required" variant="ghost" size="icon" class="size-6" :title="`Remove ${name}`" @click="emit('remove')">
        <X class="size-3.5" />
      </Button>
    </legend>
    <p v-if="errorAt(path)" class="text-xs text-destructive">{{ errorAt(path) }}</p>
    <p v-else-if="node.description" class="text-xs text-muted-foreground">{{ node.description }}</p>

    <div
      v-for="(item, index) in items"
      :key="itemId(item)"
      class="flex flex-col gap-3 rounded-md bg-muted/40 p-3"
    >
      <div class="flex items-center justify-between text-xs font-medium text-muted-foreground">
        <span>{{ itemName }} {{ index + 1 }}</span>
        <Button
          variant="ghost" size="icon" class="size-6" :title="`Remove ${itemName} ${index + 1}`"
          @click="remove(index)"
        >
          <X class="size-3.5" />
        </Button>
      </div>
      <p v-if="errorAt([...path, index])" class="text-xs text-destructive">{{ errorAt([...path, index]) }}</p>
      <SchemaObjectEditor :node="node.item" :path="[...path, index]" />
    </div>

    <Button variant="outline" size="sm" class="self-start" @click="add">
      <Plus class="size-3.5" />
      Add {{ itemName }}
    </Button>
  </fieldset>
</template>
