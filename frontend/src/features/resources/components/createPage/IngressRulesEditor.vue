<script setup lang="ts">
/**
 * IngressRulesEditor — the rules of an Ingress: a card per rule with its host
 * (empty: any host) and its paths, each with a path, a path type and a
 * backend (IngressBackendEditor). A rule starts with "/" to a Service; a rule
 * left without paths is refused before any call (it would route nothing). Fields edit the
 * form's object (FORM_DOC); errors of a list or a row show where they belong.
 */
import { computed, inject } from 'vue'
import { Plus, X } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import DocField from '../createForm/DocField.vue'
import PathErrors from '../createWorkload/PathErrors.vue'
import IngressBackendEditor from './IngressBackendEditor.vue'
import { FORM_DOC } from '../../createForm/formDocContext'
import { addElement, removeElement } from '../../createForm/formDoc'
import { getAt } from '../../createForm/objectPath'
import { itemId } from '../../createForm/itemIds'
import { PATH_TYPES, newPath, newRule } from '../../createForm/ingressKinds'
import type { PickerList } from '../../composables/usePickerList'
import type { ServicePortReads } from '../../composables/useIngressForm'

const props = defineProps<{
  services: PickerList
  portReads: ServicePortReads
}>()

const { doc } = inject(FORM_DOC)!
const RULES = ['spec', 'rules'] as const

function rowsAt(path: readonly (string | number)[]): { key: string; index: number }[] {
  const items = getAt(doc.object, path)
  return Array.isArray(items) ? items.map((item, index) => ({ key: itemId(item as object), index })) : []
}

const rules = computed(() => rowsAt(RULES))
const pathsOf = (rule: number) => rowsAt([...RULES, rule, 'http', 'paths'])
</script>

<template>
  <section class="flex flex-col gap-3">
    <h2 class="text-sm font-medium">Rules</h2>
    <PathErrors :paths="[['spec'], [...RULES]]" />
    <div v-for="rule in rules" :key="rule.key" class="flex flex-col gap-3 rounded-md border p-3" data-testid="ingress-rule">
      <div class="flex items-start gap-2">
        <div class="flex-1">
          <DocField
            :path="[...RULES, rule.index, 'host']" label="Host" mono placeholder="app.example.com"
            hint="Empty: any host. A wildcard is allowed as the first label (*.example.com)."
          />
        </div>
        <Button
          variant="ghost" size="icon" class="mt-6 size-8 shrink-0" :aria-label="`Remove rule ${rule.index + 1}`"
          @click="removeElement(doc, [...RULES], rule.index)"
        >
          <X class="size-4" />
        </Button>
      </div>
      <PathErrors :paths="[[...RULES, rule.index], [...RULES, rule.index, 'http'], [...RULES, rule.index, 'http', 'paths']]" />
      <div
        v-for="path in pathsOf(rule.index)" :key="path.key"
        class="flex flex-col gap-2 border-l-2 border-border pl-3" data-testid="ingress-path"
      >
        <div class="flex items-start gap-2">
          <div class="grid flex-1 grid-cols-3 gap-2">
            <DocField
              :path="[...RULES, rule.index, 'http', 'paths', path.index, 'path']" label="Path" mono placeholder="/"
              class="col-span-2"
            />
            <DocField
              :path="[...RULES, rule.index, 'http', 'paths', path.index, 'pathType']" label="Path type" kind="choice"
              :options="PATH_TYPES"
            />
          </div>
          <Button
            variant="ghost" size="icon" class="mt-6 size-8 shrink-0" :aria-label="`Remove path ${path.index + 1}`"
            @click="removeElement(doc, [...RULES, rule.index, 'http', 'paths'], path.index)"
          >
            <X class="size-4" />
          </Button>
        </div>
        <IngressBackendEditor
          :path="[...RULES, rule.index, 'http', 'paths', path.index, 'backend']" :services="props.services" :port-reads="props.portReads"
        />
        <PathErrors :paths="[[...RULES, rule.index, 'http', 'paths', path.index]]" />
      </div>
      <div>
        <Button variant="ghost" size="sm" class="gap-1" @click="addElement(doc, [...RULES, rule.index, 'http', 'paths'], newPath())">
          <Plus class="size-3.5" />
          Add path
        </Button>
      </div>
    </div>
    <div>
      <Button variant="outline" size="sm" class="gap-1" @click="addElement(doc, [...RULES], newRule())">
        <Plus class="size-3.5" />
        Add rule
      </Button>
    </div>
  </section>
</template>
