<script setup lang="ts">
/**
 * HpaMetricsEditor — an autoscaler's metrics, a row each: CPU or memory of the
 * pods or of one container (a utilization of requests or an average value per
 * pod), drawn by hand; a Pods, Object or External metric, drawn by Other fields
 * from the cluster's schema. Switching a row's metric drops the old source
 * (useHpaForm.chooseMetric). A row's warnings (no metrics API, a request
 * missing) show under it. No rows: the server scales on CPU at 80%.
 */
import { computed, inject } from 'vue'
import { Plus, X } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import ChoiceMenu from '@/components/ChoiceMenu.vue'
import DocField from '../createForm/DocField.vue'
import OtherFields from '../createWorkload/OtherFields.vue'
import PathErrors from '../createWorkload/PathErrors.vue'
import { FORM_DOC } from '../../createForm/formDocContext'
import { addElement, removeElement } from '../../createForm/formDoc'
import { itemId } from '../../createForm/itemIds'
import {
  METRICS_PATH, RESOURCE_TARGET_TYPES, isSchemaRow, metricChoiceOf, metricChoices, metricRows, metricTypeOf, newMetricRow,
  resourceTargetTypeOf, setResourceTargetType, sourceKeyOf, type MetricChoice, type ResourceTargetType,
} from '../../createForm/hpaKinds'
import type { WorkloadSchema } from '../../composables/useWorkloadForm'

const props = defineProps<{
  schema: WorkloadSchema | null
  schemaLoading: boolean
  containerOffered: boolean
  notes: readonly string[][]
  /** Names of the target's containers, for a container's metric. */
  containers: readonly string[]
}>()

const emit = defineEmits<{ choose: [index: number, choice: MetricChoice] }>()

const { doc } = inject(FORM_DOC)!

/** The rows themselves (the object's own elements: their ids key the list). */
const rows = computed(() => metricRows(doc.object))

const choices = (index: number) =>
  metricChoices(metricChoiceOf(rows.value[index]), { container: props.containerOffered, schema: props.schema !== null })

const sourcePath = (index: number) => [...METRICS_PATH, index, sourceKeyOf(rows.value[index])]
const targetPath = (index: number) => [...sourcePath(index), 'target']
const resourceRow = (index: number) => ['Resource', 'ContainerResource'].includes(metricTypeOf(rows.value[index]))
const resourceName = (index: number) => String((rows.value[index][sourceKeyOf(rows.value[index])] as { name?: unknown })?.name ?? '')

function setTargetType(index: number, type: ResourceTargetType): void {
  setResourceTargetType(doc, targetPath(index), type)
}

const containerHint = computed(() => (props.containers.length > 0 ? `In the target: ${props.containers.join(', ')}` : undefined))
</script>

<template>
  <section class="flex flex-col gap-2">
    <h2 class="text-sm font-medium">Metrics</h2>
    <PathErrors :paths="[METRICS_PATH]" />
    <p v-if="rows.length === 0" class="text-xs text-muted-foreground" data-testid="hpa-no-metrics">
      No metrics: the server scales on CPU at 80%.
    </p>
    <div
      v-for="(row, index) in rows"
      :key="itemId(row)"
      class="flex flex-col gap-3 rounded-md bg-muted/40 p-3"
      data-testid="hpa-metric"
    >
      <div class="grid grid-cols-[1fr_auto] items-start gap-2">
        <div class="flex flex-col gap-1.5">
          <span class="text-sm font-medium">Metric</span>
          <div class="w-72">
            <ChoiceMenu
              name="Metric" wide :options="choices(index)" :model-value="metricChoiceOf(rows[index])"
              @update:model-value="emit('choose', index, $event)"
            />
          </div>
        </div>
        <Button variant="ghost" size="icon" class="mt-6 shrink-0" :title="`Remove metric ${index + 1}`" @click="removeElement(doc, METRICS_PATH, index)">
          <X class="size-4" />
        </Button>
      </div>
      <!-- A row's own errors (its type, a source missing) have no other place, whatever it draws. -->
      <PathErrors :paths="[[...METRICS_PATH, index], [...METRICS_PATH, index, 'type']]" />

      <template v-if="resourceRow(index)">
        <div class="grid grid-cols-3 items-start gap-2">
          <DocField
            v-if="metricTypeOf(rows[index]) === 'ContainerResource'"
            :path="[...sourcePath(index), 'container']" label="Container" required mono :hint="containerHint"
          />
          <div class="flex flex-col gap-1.5">
            <span class="text-sm font-medium">Target</span>
            <ChoiceMenu
              name="Target" wide :options="RESOURCE_TARGET_TYPES" :model-value="resourceTargetTypeOf(doc, targetPath(index))"
              @update:model-value="setTargetType(index, $event)"
            />
          </div>
          <DocField
            v-if="resourceTargetTypeOf(doc, targetPath(index)) === 'Utilization'"
            :path="[...targetPath(index), 'averageUtilization']" label="Utilization, %" type="integer" :rules="{ min: 1 }"
            required placeholder="80"
          />
          <DocField
            v-else
            :path="[...targetPath(index), 'averageValue']" label="Average value" type="quantity" required mono
            :placeholder="resourceName(index) === 'memory' ? '512Mi' : '500m'"
          />
        </div>
        <PathErrors :paths="[sourcePath(index), targetPath(index), [...targetPath(index), 'type'], [...targetPath(index), 'value']]" />
      </template>
      <OtherFields
        v-else-if="isSchemaRow(rows[index])"
        :path="sourcePath(index)" :owned="{}" :schema="schema" :loading="schemaLoading" title="Metric fields"
      />

      <p v-for="note in notes[index] ?? []" :key="note" class="text-xs text-status-warning" data-testid="hpa-metric-note">{{ note }}</p>
    </div>
    <Button variant="outline" size="sm" class="self-start" @click="addElement(doc, METRICS_PATH, newMetricRow(doc.object))">
      <Plus class="size-3.5" />
      Add metric
    </Button>
  </section>
</template>
