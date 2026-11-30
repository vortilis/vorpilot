<script setup lang="ts">
/**
 * SchemaObjectEditor — the fields of one object of a form built from a schema,
 * recursive. Shows the fields on screen in schema order:
 * scalars, maps and lists through FormFieldInput, objects as nested boxes,
 * lists of objects through SchemaArrayEditor, nodes the form cannot edit as a
 * "set in YAML" line. "Add field" offers the optional properties not shown
 * yet; an added field can be removed again. Edits go through the injected
 * SchemaEditor (useSchemaForm), which owns the value tree.
 */
import { computed, inject } from 'vue'
import { Plus, X } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import {
  DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu'
import FormFieldInput from './FormFieldInput.vue'
import SchemaArrayEditor from './SchemaArrayEditor.vue'
import { propertyNode, type ObjectNode, type SchemaNode } from '../../createForm/schemaModel'
import {
  addableFields, childPath, formFieldFor,
  type ArrayValue, type ListValue, type MapValue, type ObjectValue, type ScalarValue, type TreeValue,
} from '../../createForm/schemaValues'
import type { FieldValue, KeyValue } from '../../createForm/fieldModel'
import { SCHEMA_EDITOR } from '../../composables/useSchemaForm'

const props = defineProps<{
  node: ObjectNode
  value: ObjectValue
  path: string
}>()

const editor = inject(SCHEMA_EDITOR)!

interface Row {
  name: string
  path: string
  node: SchemaNode
  value: TreeValue
  required: boolean
}

const rows = computed<Row[]>(() => props.node.properties
  .filter(name => name in props.value.fields)
  .map(name => ({
    name,
    path: childPath(props.path, name),
    node: propertyNode(editor.source(), props.node, name),
    value: props.value.fields[name],
    required: props.node.required.includes(name),
  })))

const addable = computed(() => addableFields(editor.source(), props.node, props.value))

function setLeaf(row: Row, next: FieldValue): void {
  if (row.value.kind === 'scalar') editor.setText(row.value, row.path, String(next))
  else if (row.value.kind === 'map') editor.setRows(row.value, row.path, next as KeyValue[])
  else if (row.value.kind === 'list') editor.setItems(row.value, row.path, next as string[])
}

function leafValue(value: TreeValue): FieldValue {
  if (value.kind === 'scalar') return (value as ScalarValue).text
  if (value.kind === 'map') return (value as MapValue).rows
  return (value as ListValue).items
}
</script>

<template>
  <div class="flex flex-col gap-4">
    <template v-for="row in rows" :key="row.name">
      <div
        v-if="row.node.kind === 'scalar' || row.node.kind === 'map' || row.node.kind === 'list'"
        class="relative"
      >
        <FormFieldInput
          :field="formFieldFor(row.name, row.node, row.required, row.path)"
          :model-value="leafValue(row.value)"
          :error="editor.errorAt(row.path)"
          @update:model-value="setLeaf(row, $event)"
        />
        <Button
          v-if="!row.required"
          variant="ghost" size="icon" class="absolute -top-1.5 right-0 size-6" :title="`Remove ${row.name}`"
          @click="editor.removeField(node, value, path, row.name)"
        >
          <X class="size-3.5" />
        </Button>
      </div>

      <fieldset v-else-if="row.node.kind === 'object'" class="flex flex-col gap-3 rounded-md border border-border p-3">
        <legend class="flex items-center gap-1 px-1 text-sm font-medium">
          {{ row.name }}<span v-if="row.required" class="text-destructive"> *</span>
          <Button
            v-if="!row.required"
            variant="ghost" size="icon" class="size-6" :title="`Remove ${row.name}`"
            @click="editor.removeField(node, value, path, row.name)"
          >
            <X class="size-3.5" />
          </Button>
        </legend>
        <p v-if="editor.errorAt(row.path)" class="text-xs text-destructive">{{ editor.errorAt(row.path) }}</p>
        <p v-else-if="row.node.description" class="text-xs text-muted-foreground">{{ row.node.description }}</p>
        <SchemaObjectEditor :node="row.node" :value="row.value as ObjectValue" :path="row.path" />
      </fieldset>

      <SchemaArrayEditor
        v-else-if="row.node.kind === 'array'"
        :name="row.name"
        :node="row.node"
        :value="row.value as ArrayValue"
        :path="row.path"
        :required="row.required"
        @remove="editor.removeField(node, value, path, row.name)"
      />

      <div v-else class="flex flex-col gap-0.5 text-sm">
        <span class="font-medium">{{ row.name }}<span v-if="row.required" class="text-destructive"> *</span></span>
        <span class="text-xs text-muted-foreground">
          {{ row.required ? 'Set in YAML: the form cannot edit this field.' : 'Can be set in YAML.' }}
        </span>
        <p v-if="editor.errorAt(row.path)" class="text-xs text-destructive">{{ editor.errorAt(row.path) }}</p>
      </div>
    </template>

    <DropdownMenu v-if="addable.length > 0">
      <DropdownMenuTrigger as-child>
        <Button variant="outline" size="sm" class="self-start">
          <Plus class="size-3.5" />
          Add field
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="start" class="max-h-72 overflow-y-auto">
        <DropdownMenuItem
          v-for="name in addable"
          :key="name"
          class="font-mono text-xs"
          @select="editor.addField(node, value, path, name)"
        >
          {{ name }}
        </DropdownMenuItem>
      </DropdownMenuContent>
    </DropdownMenu>
  </div>
</template>
