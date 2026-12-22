<script setup lang="ts">
/**
 * LimitRangeTable — one item of a LimitRange as a table: a row per resource
 * of its type, a column per value the type takes (Container: default
 * request, default limit, min, max, max limit/request; Pod: min, max, ratio;
 * PVC: min and max storage). Each cell writes its quantity into the item
 * (formDoc writeText, so text that is no quantity yet stays as typed with
 * its error) and shows its own error.
 */
import { computed, inject } from 'vue'
import { X } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import PathErrors from '../createWorkload/PathErrors.vue'
import { FORM_DOC } from '../../createForm/formDocContext'
import { fieldError, readText, writeText } from '../../createForm/formDoc'
import { FIELD_TITLES, LIMIT_TYPES, cellPath, type LimitField } from '../../createForm/limitRangeKinds'

const props = defineProps<{
  index: number
  type: string
}>()
const emit = defineEmits<{ remove: [] }>()

const { doc } = inject(FORM_DOC)!
const spec = computed(() => LIMIT_TYPES.find(t => t.type === props.type))

const text = (field: LimitField, key: string) => readText(doc, cellPath(props.index, field, key), 'quantity')
const write = (field: LimitField, key: string, value: string | number) =>
  writeText(doc, cellPath(props.index, field, key), 'quantity', String(value).trim())
const error = (field: LimitField, key: string) => fieldError(doc, cellPath(props.index, field, key))
</script>

<template>
  <section class="flex flex-col gap-2 rounded-md border border-border p-3" :data-testid="`limit-type-${type}`">
    <div class="flex items-center justify-between">
      <h3 class="text-sm font-medium">{{ spec?.title ?? type }}</h3>
      <Button variant="ghost" size="sm" :aria-label="`Remove ${type}`" @click="emit('remove')">
        <X class="size-3.5" />
      </Button>
    </div>
    <PathErrors :paths="[['spec', 'limits', index]]" />
    <table v-if="spec" class="w-full text-sm">
      <thead>
        <tr class="text-left text-xs text-muted-foreground">
          <th class="w-40 pb-1 font-normal" />
          <th v-for="field in spec.fields" :key="field" class="pb-1 pr-2 font-normal">{{ FIELD_TITLES[field] }}</th>
        </tr>
      </thead>
      <tbody>
        <tr v-for="key in spec.resources" :key="key" class="align-top">
          <td class="py-1 font-mono text-xs">{{ key }}</td>
          <td v-for="field in spec.fields" :key="field" class="py-1 pr-2">
            <Input
              :model-value="text(field, key)" class="h-8 font-mono text-xs" :aria-label="`${key} ${FIELD_TITLES[field]}`"
              :aria-invalid="Boolean(error(field, key)) || undefined" :data-testid="`cell-${field}-${key}`"
              @update:model-value="value => write(field, key, value)"
            />
            <p v-if="error(field, key)" class="mt-0.5 text-xs text-destructive">{{ error(field, key) }}</p>
          </td>
        </tr>
      </tbody>
    </table>
  </section>
</template>
