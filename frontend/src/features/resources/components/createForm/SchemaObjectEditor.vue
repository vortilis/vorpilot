<script setup lang="ts">
/**
 * SchemaObjectEditor — the fields of one object of a form drawn from the
 * kind's schema, recursive, editing the form's object at path. Shows the
 * fields on screen in schema order (schemaView.rowsOf): scalars, maps and
 * lists through DocField, objects as nested boxes, lists of objects through
 * SchemaArrayEditor, fields the form cannot edit as a "set in YAML" line.
 * "Add field" offers the optional properties not shown yet; an added one can
 * be removed again. owned: what hand-made sections own here ("Other fields").
 */
import { computed, inject } from 'vue'
import { Plus, X } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import {
  DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu'
import DocField from './DocField.vue'
import SchemaArrayEditor from './SchemaArrayEditor.vue'
import type { ObjectNode, ScalarNode, SchemaNode } from '../../createForm/schemaModel'
import { addableOf, addProperty, removeProperty, rowsOf, scalarType, type FieldRow, type Owned } from '../../createForm/schemaView'
import { FORM_DOC, type ChoiceOption } from '../../createForm/formDocContext'
import { toFieldPath, type Path } from '../../createForm/objectPath'

const props = defineProps<{
  node: ObjectNode
  path: Path
  owned?: Owned
}>()

const context = inject(FORM_DOC)!
const doc = context.doc
const source = computed(() => context.source()!)

const rows = computed<FieldRow[]>(() => rowsOf(source.value, props.node, doc, props.path, props.owned))
const addable = computed(() => addableOf(source.value, props.node, doc, props.path, props.owned))

const PLACEHOLDERS: Partial<Record<string, string>> = {
  intOrString: '8080 or http',
  quantity: '500m, 1Gi',
  integer: '0',
}

function choices(node: ScalarNode, required: boolean): ChoiceOption[] | null {
  const empty: ChoiceOption = { value: '', label: required ? 'Choose…' : 'Not set' }
  if (node.type === 'boolean') {
    const both = [{ value: 'true', label: 'true' }, { value: 'false', label: 'false' }]
    return required ? both : [empty, ...both]
  }
  if (node.enum) return [empty, ...node.enum.map(value => ({ value, label: value }))]
  return null
}

function isLeaf(node: SchemaNode): boolean {
  return node.kind === 'scalar' || node.kind === 'map' || node.kind === 'list'
}

function errorAt(path: Path): string | undefined {
  return doc.errors[toFieldPath(path)]
}
</script>

<template>
  <div class="flex flex-col gap-4">
    <template v-for="row in rows" :key="row.name">
      <template v-if="isLeaf(row.node)">
        <DocField
          v-if="row.node.kind === 'scalar' && choices(row.node, row.required)"
          :path="row.path"
          :label="row.name"
          kind="choice"
          :type="scalarType(row.node).type"
          :rules="scalarType(row.node).rules"
          :options="choices(row.node, row.required)!"
          :required="row.required"
          :hint="row.node.description"
          :removable="!row.required"
          @remove="removeProperty(doc, row.path, row.owned)"
        />
        <DocField
          v-else-if="row.node.kind === 'scalar'"
          :path="row.path"
          :label="row.name"
          :type="scalarType(row.node).type"
          :rules="scalarType(row.node).rules"
          :placeholder="PLACEHOLDERS[row.node.type]"
          :secret="row.node.secret"
          :required="row.required"
          :hint="row.node.description"
          :removable="!row.required"
          @remove="removeProperty(doc, row.path, row.owned)"
        />
        <DocField
          v-else-if="row.node.kind === 'map'"
          :path="row.path"
          :label="row.name"
          kind="map"
          :type="row.node.valueType"
          :keep-empty="row.required"
          :required="row.required"
          :hint="row.node.description"
          :removable="!row.required"
          @remove="removeProperty(doc, row.path, row.owned)"
        />
        <DocField
          v-else-if="row.node.kind === 'list'"
          :path="row.path"
          :label="row.name"
          kind="list"
          :type="row.node.itemType"
          :placeholder="PLACEHOLDERS[row.node.itemType]"
          :keep-empty="row.required"
          :required="row.required"
          :hint="row.node.description"
          :removable="!row.required"
          @remove="removeProperty(doc, row.path, row.owned)"
        />
      </template>

      <fieldset v-else-if="row.node.kind === 'object'" class="flex flex-col gap-3 rounded-md border border-border p-3">
        <legend class="flex items-center gap-1 px-1 text-sm font-medium">
          {{ row.name }}<span v-if="row.required" class="text-destructive"> *</span>
          <Button
            v-if="!row.required"
            variant="ghost" size="icon" class="size-6" :title="`Remove ${row.name}`"
            @click="removeProperty(doc, row.path, row.owned)"
          >
            <X class="size-3.5" />
          </Button>
        </legend>
        <p v-if="errorAt(row.path)" class="text-xs text-destructive">{{ errorAt(row.path) }}</p>
        <p v-else-if="row.node.description" class="text-xs text-muted-foreground">{{ row.node.description }}</p>
        <SchemaObjectEditor :node="row.node" :path="row.path" :owned="row.owned" />
      </fieldset>

      <SchemaArrayEditor
        v-else-if="row.node.kind === 'array'"
        :name="row.name"
        :node="row.node"
        :path="row.path"
        :required="row.required"
        @remove="removeProperty(doc, row.path)"
      />

      <div v-else class="flex flex-col gap-0.5 text-sm">
        <span class="font-medium">{{ row.name }}<span v-if="row.required" class="text-destructive"> *</span></span>
        <span class="text-xs text-muted-foreground">
          {{ row.required ? 'Set in YAML: the form cannot edit this field.' : 'Can be set in YAML.' }}
        </span>
        <p v-if="errorAt(row.path)" class="text-xs text-destructive">{{ errorAt(row.path) }}</p>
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
          @select="addProperty(source, node, doc, path, name)"
        >
          {{ name }}
        </DropdownMenuItem>
      </DropdownMenuContent>
    </DropdownMenu>
  </div>
</template>
