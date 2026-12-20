<!--
  HelmRemovedObjects — what an operation deletes, above its preview: each
  object (linked), what its delete takes with it in error colour (a CRD's
  objects, a namespace's contents, a volume's data), and, when such a delete
  is grave, a checkbox the run waits for (v-model, reset by the dialog on each
  new preview). title replaces the heading (the uninstall says whose objects).
-->
<script setup lang="ts">
import { computed } from 'vue'
import { AlertTriangle } from 'lucide-vue-next'
import { Checkbox } from '@/components/ui/checkbox'
import type { HelmRemovedObject } from '@/services/adapters/types-helm'
import HelmResourceLink from './HelmResourceLink.vue'
import { cascadeText, isGrave, needsConfirmation } from './removedObjects'

const props = defineProps<{
  objects: HelmRemovedObject[]
  title?: string
  disabled?: boolean
}>()
const confirmed = defineModel<boolean>({ default: false })

const asks = computed(() => needsConfirmation(props.objects))

function key(o: HelmRemovedObject): string {
  return `${o.resource.apiVersion}/${o.resource.kind}/${o.resource.namespace}/${o.resource.name}`
}
</script>

<template>
  <div v-if="objects.length" class="flex flex-col gap-1.5 text-sm" data-testid="helm-removed-objects">
    <p class="flex items-center gap-1.5 font-medium" :class="asks ? 'text-status-error' : 'text-foreground'">
      <AlertTriangle v-if="asks" class="size-4 shrink-0" />
      {{ title || `This deletes (${objects.length}):` }}
    </p>
    <ul class="ml-5 list-disc max-h-40 overflow-y-auto text-xs">
      <li v-for="o in objects" :key="key(o)" :class="o.unreadable ? 'text-muted-foreground' : ''">
        <HelmResourceLink :resource="o.resource" />
        <span v-if="o.resource.namespace" class="text-muted-foreground"> in {{ o.resource.namespace }}</span>
        <p
          v-if="cascadeText(o)"
          :class="isGrave(o) ? 'text-status-error' : 'text-muted-foreground'"
          data-testid="helm-removed-cascade"
        >
          {{ cascadeText(o) }}
        </p>
      </li>
    </ul>
    <label v-if="asks" class="flex items-center gap-2 text-sm text-status-error" data-testid="helm-removed-confirm">
      <Checkbox v-model="confirmed" :disabled="disabled" />
      I understand these objects and their data are deleted.
    </label>
  </div>
</template>
