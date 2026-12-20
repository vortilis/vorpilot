<script setup lang="ts">
/**
 * KindSection — the kind's own tab on the create page: replicas and how an
 * update rolls out (Deployment, StatefulSet, DaemonSet), the governing Service
 * and volume claim templates (StatefulSet), runs and retries (Job), the
 * schedule (CronJob, described in words), the selector and the pod template's
 * labels and annotations, and the spec's Other fields.
 *
 * The selector follows the object's name until edited; its pairs show
 * read-only above the pod labels, which always include them. A StatefulSet's
 * maxUnavailable is not offered here: alpha behind a gate the API server
 * drops it under (Other fields still have it). The API server does not
 * validate a StatefulSet's pod template or claim templates at create: the
 * page says so, and checks the claim templates' required fields itself.
 */
import { computed, inject, ref, watch } from 'vue'
import ChoiceMenu from '@/components/ChoiceMenu.vue'
import DocField from '../createForm/DocField.vue'
import KeyValueEditor from '../createForm/KeyValueEditor.vue'
import ObjectPicker from './ObjectPicker.vue'
import OtherFields from './OtherFields.vue'
import PathErrors from './PathErrors.vue'
import VolumeClaimTemplatesEditor from './VolumeClaimTemplatesEditor.vue'
import { FORM_DOC } from '../../createForm/formDocContext'
import { getAt, toFieldPath, type Path } from '../../createForm/objectPath'
import { setStrategyType, strategyTypeOf } from '../../createForm/variants'
import { selectorPairs, selectorPath, templateLabelsPath, type WorkloadKind } from '../../createForm/workloadKinds'
import { JOB_OWNED, workloadSpecOwned } from '../../createForm/workloadOwnership'
import { describeSchedule, loadDescriber } from '../../createForm/cronDescription'
import type { Row } from '../../createForm/formDoc'
import type { WorkloadForm } from '../../composables/useWorkloadForm'
import type { PickerList } from '../../composables/usePickerList'

const props = defineProps<{
  kind: WorkloadKind
  form: WorkloadForm
  services: PickerList
  storageClasses: PickerList
}>()

const { doc } = inject(FORM_DOC)!
const name = computed(() => props.kind.name)

// ─── update strategy ─────────────────────────────────────────────────────────
const strategyPath = computed<Path>(() => (name.value === 'Deployment' ? ['spec', 'strategy'] : ['spec', 'updateStrategy']))
const strategyOptions = computed(() => (name.value === 'Deployment'
  ? [{ value: 'RollingUpdate', label: 'Rolling update' }, { value: 'Recreate', label: 'Recreate: stop all, then start' }]
  : [{ value: 'RollingUpdate', label: 'Rolling update' }, { value: 'OnDelete', label: 'On delete: only pods you delete' }]))
const strategy = computed(() => strategyTypeOf(doc, strategyPath.value, 'RollingUpdate'))

// ─── schedule ────────────────────────────────────────────────────────────────
const description = ref<string | null>(null)
watch(
  () => getAt(doc.object, ['spec', 'schedule']),
  async schedule => {
    if (name.value !== 'CronJob') return
    const describer = await loadDescriber()
    description.value = describeSchedule(describer, typeof schedule === 'string' ? schedule : '')
  },
  { immediate: true },
)
const scheduleHint = computed(() => {
  const schedule = getAt(doc.object, ['spec', 'schedule'])
  if (!description.value) {
    // @every and other forms cronstrue does not read: the server decides.
    if (typeof schedule === 'string' && schedule.trim().startsWith('@')) return 'Custom schedule'
    return 'Cron format: minute hour day month weekday, or @daily, @hourly…'
  }
  const zone = getAt(doc.object, ['spec', 'timeZone'])
  return `${description.value} (${typeof zone === 'string' && zone ? zone : 'time zone of the cluster'})`
})

// ─── labels ──────────────────────────────────────────────────────────────────
const labelsPath = computed(() => templateLabelsPath(props.kind))
const labelsError = computed(() => (labelsPath.value ? doc.errors[toFieldPath(labelsPath.value)] : undefined))
function setPodLabels(rows: { key: string; value: string; id?: number }[]): void {
  props.form.setPodLabelRows(rows.map((row, index): Row => ({ id: row.id ?? -(index + 1), key: row.key, value: row.value })))
}

const BOOLEAN_NO = [{ value: '', label: 'No' }, { value: 'true', label: 'Yes' }]
const CONCURRENCY = [
  { value: '', label: 'Allow: runs may overlap' },
  { value: 'Forbid', label: 'Forbid: skip a run while one is going' },
  { value: 'Replace', label: 'Replace: stop the running one' },
]
const POD_MANAGEMENT = [
  { value: '', label: 'Ordered: one at a time' },
  { value: 'Parallel', label: 'Parallel: all at once' },
]
const jobPath = computed<Path>(() => props.kind.jobSpec ?? ['spec'])
</script>

<template>
  <div class="flex flex-col gap-5">
    <!-- CronJob: schedule -->
    <div v-if="name === 'CronJob'" class="grid grid-cols-2 gap-4">
      <DocField :path="['spec', 'schedule']" label="Schedule" required mono placeholder="*/5 * * * *" :hint="scheduleHint" />
      <DocField
        v-if="form.timeZoneSupported.value"
        :path="['spec', 'timeZone']" label="Time zone" mono placeholder="Europe/Berlin"
        hint="Empty: the time zone of the cluster's controller manager"
      />
      <DocField :path="['spec', 'concurrencyPolicy']" label="Overlapping runs" kind="choice" :options="CONCURRENCY" />
      <DocField :path="['spec', 'suspend']" label="Suspended" kind="choice" type="boolean" :options="BOOLEAN_NO" />
      <DocField :path="['spec', 'startingDeadlineSeconds']" label="Start deadline (seconds)" type="integer" :rules="{ min: 0 }" hint="A missed run older than this is skipped" />
      <DocField :path="['spec', 'successfulJobsHistoryLimit']" label="Successful Jobs to keep" type="integer" :rules="{ min: 0 }" placeholder="3" />
      <DocField :path="['spec', 'failedJobsHistoryLimit']" label="Failed Jobs to keep" type="integer" :rules="{ min: 0 }" placeholder="1" />
    </div>

    <!-- Job and CronJob: runs and retries -->
    <div v-if="kind.jobSpec" class="grid grid-cols-2 gap-4">
      <DocField :path="[...jobPath, 'completions']" label="Completions" type="integer" :rules="{ min: 0 }" placeholder="1" hint="Successful pods needed" />
      <DocField :path="[...jobPath, 'parallelism']" label="Parallelism" type="integer" :rules="{ min: 0 }" placeholder="1" hint="Pods running at once" />
      <DocField :path="[...jobPath, 'backoffLimit']" label="Retries" type="integer" :rules="{ min: 0 }" placeholder="6" hint="Failed pods before the Job fails" />
      <DocField :path="[...jobPath, 'activeDeadlineSeconds']" label="Deadline (seconds)" type="integer" :rules="{ min: 1 }" hint="The Job fails after this long" />
      <DocField :path="[...jobPath, 'ttlSecondsAfterFinished']" label="Delete after finishing (seconds)" type="integer" :rules="{ min: 0 }" />
    </div>

    <!-- Deployment, StatefulSet, DaemonSet: replicas and updates -->
    <div v-if="kind.hasSelector" class="grid grid-cols-2 gap-4">
      <DocField v-if="name !== 'DaemonSet'" :path="['spec', 'replicas']" label="Replicas" type="integer" :rules="{ min: 0 }" />
      <ObjectPicker
        v-if="name === 'StatefulSet'"
        :path="['spec', 'serviceName']" label="Service" :picker="services"
        hint="The headless Service that gives the pods their names"
      />
      <DocField v-if="name === 'StatefulSet'" :path="['spec', 'podManagementPolicy']" label="Pods start" kind="choice" :options="POD_MANAGEMENT" />
      <div class="flex flex-col gap-1.5">
        <span class="text-sm font-medium">Updates</span>
        <ChoiceMenu
          wide name="Updates" :options="strategyOptions" :model-value="strategy"
          @update:model-value="setStrategyType(doc, strategyPath, $event, 'RollingUpdate')"
        />
        <PathErrors :paths="[strategyPath, [...strategyPath, 'type'], [...strategyPath, 'rollingUpdate']]" />
      </div>
      <template v-if="strategy === 'RollingUpdate'">
        <DocField
          v-if="name !== 'StatefulSet'"
          :path="[...strategyPath, 'rollingUpdate', 'maxUnavailable']" label="Max unavailable" type="intOrString" placeholder="25%" mono
        />
        <DocField
          v-if="name !== 'StatefulSet'"
          :path="[...strategyPath, 'rollingUpdate', 'maxSurge']" label="Max surge" type="intOrString" :placeholder="name === 'DaemonSet' ? '0' : '25%'" mono
        />
        <DocField
          v-if="name === 'StatefulSet'"
          :path="[...strategyPath, 'rollingUpdate', 'partition']" label="Partition" type="integer" :rules="{ min: 0 }"
          hint="Only pods with an ordinal at or above it are updated"
        />
      </template>
      <DocField v-if="name !== 'StatefulSet'" :path="['spec', 'minReadySeconds']" label="Min ready (seconds)" type="integer" :rules="{ min: 0 }" />
      <template v-if="name === 'Deployment'">
        <DocField :path="['spec', 'progressDeadlineSeconds']" label="Progress deadline (seconds)" type="integer" :rules="{ min: 1 }" placeholder="600" />
        <DocField :path="['spec', 'revisionHistoryLimit']" label="Revisions to keep" type="integer" :rules="{ min: 0 }" placeholder="10" />
      </template>
    </div>

    <p v-if="name === 'StatefulSet'" class="text-xs text-muted-foreground" data-testid="statefulset-note">
      The cluster does not check a StatefulSet's pod template or volume claim templates when it is created:
      a mistake there shows later, as pods that do not start. Check the pods after creating it.
    </p>
    <VolumeClaimTemplatesEditor v-if="name === 'StatefulSet'" :storage-classes="storageClasses" />

    <!-- Selector and pod template labels -->
    <PathErrors :paths="[['spec', 'selector'], ...(kind.podTemplate ? [[...kind.podTemplate, 'metadata']] : []), ['spec', 'jobTemplate', 'metadata']]" />
    <DocField
      v-if="kind.hasSelector"
      :path="selectorPath()" label="Selector" kind="map" key-placeholder="app"
      hint="Which pods belong to it; follows the name until you change it"
    />
    <div v-if="labelsPath" class="flex flex-col gap-1.5">
      <span class="text-sm font-medium">Pod labels</span>
      <KeyValueEditor
        :model-value="form.podLabelRows.value"
        :locked="selectorPairs(doc, kind)"
        :invalid="Boolean(labelsError)"
        @update:model-value="setPodLabels"
      />
      <p v-if="labelsError" class="text-xs text-destructive">{{ labelsError }}</p>
      <p v-else-if="kind.hasSelector" class="text-xs text-muted-foreground">The selector's labels are always included.</p>
    </div>
    <DocField
      v-if="kind.podTemplate"
      :path="[...kind.podTemplate, 'metadata', 'annotations']" label="Pod annotations" kind="map" multiline-values
      key-placeholder="prometheus.io/scrape"
    />
    <template v-if="name === 'CronJob'">
      <DocField :path="['spec', 'jobTemplate', 'metadata', 'labels']" label="Job labels" kind="map" />
      <DocField :path="['spec', 'jobTemplate', 'metadata', 'annotations']" label="Job annotations" kind="map" multiline-values />
    </template>

    <OtherFields
      v-if="kind.workloadSpec"
      :path="kind.workloadSpec" :owned="workloadSpecOwned(kind)" :schema="form.schema.value" :loading="form.schemaLoading.value"
    />
    <OtherFields
      v-if="name === 'CronJob'"
      :path="jobPath" :owned="JOB_OWNED" :schema="form.schema.value" :loading="form.schemaLoading.value"
      title="Other Job fields"
    />
  </div>
</template>
