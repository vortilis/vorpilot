<script setup lang="ts">
/**
 * SchemaArrayEditor — a list of objects in a form built from a schema:
 * each element is a SchemaObjectEditor that starts with
 * its required fields; "Add <item>" appends one, each can be removed. An
 * optional list can be removed as a whole. Edits go through the injected
 * SchemaEditor.
 */
import { computed, inject } from 'vue'
import { Plus, X } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import SchemaObjectEditor from './SchemaObjectEditor.vue'
import { singular, type ArrayNode } from '../../createForm/schemaModel'
import { itemPath, type ArrayValue } from '../../createForm/schemaValues'
import { SCHEMA_EDITOR } from '../../composables/useSchemaForm'

const props = defineProps<{
  name: string
  node: ArrayNode
  value: ArrayValue
  path: string
  required: boolean
}>()

const emit = defineEmits<{ remove: [] }>()

const editor = inject(SCHEMA_EDITOR)!
const itemName = computed(() => singular(props.name))
</script>

<template>
  <fieldset class="flex flex-col gap-3 rounded-md border border-border p-3">
    <legend class="flex items-center gap-1 px-1 text-sm font-medium">
      {{ name }}<span v-if="required" class="text-destructive"> *</span>
      <Button v-if="!required" variant="ghost" size="icon" class="size-6" :title="`Remove ${name}`" @click="emit('remove')">
        <X class="size-3.5" />
      </Button>
    </legend>
    <p v-if="editor.errorAt(path)" class="text-xs text-destructive">{{ editor.errorAt(path) }}</p>
    <p v-else-if="node.description" class="text-xs text-muted-foreground">{{ node.description }}</p>

    <div
      v-for="(item, index) in value.items"
      :key="index"
      class="flex flex-col gap-3 rounded-md bg-muted/40 p-3"
    >
      <div class="flex items-center justify-between text-xs font-medium text-muted-foreground">
        <span>{{ itemName }} {{ index + 1 }}</span>
        <Button
          variant="ghost" size="icon" class="size-6" :title="`Remove ${itemName} ${index + 1}`"
          @click="editor.removeItem(value, path, index)"
        >
          <X class="size-3.5" />
        </Button>
      </div>
      <p v-if="editor.errorAt(itemPath(path, index))" class="text-xs text-destructive">
        {{ editor.errorAt(itemPath(path, index)) }}
      </p>
      <SchemaObjectEditor :node="node.item" :value="item" :path="itemPath(path, index)" />
    </div>

    <Button variant="outline" size="sm" class="self-start" @click="editor.addItem(node, value, path)">
      <Plus class="size-3.5" />
      Add {{ itemName }}
    </Button>
  </fieldset>
</template>
