<script setup lang="ts">
/**
 * OtherFields — the fields the hand-made sections do not show, drawn from the
 * kind's schema at one anchor of the object (a pod spec, a container, a
 * volume's source): a collapsed block that opens by itself when it already
 * holds something or one of its fields has an error. Nothing without a
 * schema; while the schema loads, a short note. An error on a field that is
 * not on screen lands on the anchor and shows above the block.
 */
import { computed, inject, ref, watch } from 'vue'
import { ChevronRight } from 'lucide-vue-next'
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from '@/components/ui/collapsible'
import SchemaObjectEditor from '../createForm/SchemaObjectEditor.vue'
import PathErrors from './PathErrors.vue'
import { FORM_DOC } from '../../createForm/formDocContext'
import { isOwnedPath, nodeAt, rowsOf, type Owned } from '../../createForm/schemaView'
import { fieldPathCovers, parseFieldPath, toFieldPath, type Path } from '../../createForm/objectPath'
import type { ObjectNode } from '../../createForm/schemaModel'
import type { WorkloadSchema } from '../../composables/useWorkloadForm'

const props = withDefaults(defineProps<{
  path: Path
  owned: Owned
  schema: WorkloadSchema | null
  loading?: boolean
  title?: string
}>(), { title: 'Other fields' })

const { doc } = inject(FORM_DOC)!

const node = computed<ObjectNode | null>(() => {
  if (!props.schema) return null
  const found = nodeAt(props.schema.source, props.schema.root, props.path)
  return found?.kind === 'object' ? found : null
})

const holdsSomething = computed(() =>
  node.value !== null && props.schema !== null && rowsOf(props.schema.source, node.value, doc, props.path, props.owned).length > 0)
/** An error on one of its own fields — not on a field a hand-made section draws under the same anchor. */
const hasError = computed(() => {
  const at = toFieldPath(props.path)
  return Object.keys(doc.errors).some(key =>
    key !== at && fieldPathCovers(at, key) && !isOwnedPath(props.owned, parseFieldPath(key).slice(props.path.length)))
})

const open = ref(holdsSomething.value)
watch(hasError, error => {
  if (error) open.value = true
})
</script>

<template>
  <PathErrors :paths="[path]" />
  <p v-if="!schema && loading" class="text-xs text-muted-foreground">Loading other fields…</p>
  <Collapsible v-else-if="node" v-model:open="open" class="rounded-md border border-dashed border-border">
    <CollapsibleTrigger class="flex w-full items-center gap-1.5 px-3 py-2 text-left text-sm font-medium">
      <ChevronRight class="size-4 transition-transform" :class="open ? 'rotate-90' : ''" />
      {{ title }}
      <span v-if="holdsSomething && !open" class="text-xs font-normal text-muted-foreground">· set</span>
    </CollapsibleTrigger>
    <CollapsibleContent class="px-3 pb-3">
      <SchemaObjectEditor :node="node" :path="path" :owned="owned" />
    </CollapsibleContent>
  </Collapsible>
</template>
