<script setup lang="ts">
/**
 * HpaCreatePage — the create page of a HorizontalPodAutoscaler (autoscaling/v2):
 * its target (a Deployment, StatefulSet or ReplicaSet of the namespace, or
 * another kind with a scale subresource typed by hand — discovery does not
 * show which kinds have one), the replica bounds, the metrics
 * (HpaMetricsEditor) and Other fields for behavior, in the frame every create
 * page shares (CreatePageShell). What the target says (useHpaForm: an owner,
 * no replicas, another autoscaler, requests missing) shows as warnings; they
 * never stop a create. State: useHpaForm.
 */
import { computed } from 'vue'
import ChoiceMenu from '@/components/ChoiceMenu.vue'
import CreatePageShell from './CreatePageShell.vue'
import HpaMetricsEditor from './HpaMetricsEditor.vue'
import DocField from '../createForm/DocField.vue'
import ObjectPicker from '../createWorkload/ObjectPicker.vue'
import OtherFields from '../createWorkload/OtherFields.vue'
import PathErrors from '../createWorkload/PathErrors.vue'
import { useClustersStore } from '@/stores/clustersStore'
import { useContextStore } from '@/stores/contextStore'
import { useHpaForm } from '../../composables/useHpaForm'
import { pageModel } from '../../composables/useCreatePage'
import {
  HPA_SPEC_OWNED, TARGET_KINDS, TARGET_PATH, setTargetKind, targetKindOf, type TargetKind,
} from '../../createForm/hpaKinds'
import type { CreateTarget } from '../../createForm/createTargets'

const props = defineProps<{
  clusterId: string
  target: CreateTarget
  startNamespace: string
}>()

const clusters = useClustersStore()
const context = useContextStore()
const form = useHpaForm({
  clusterId: props.clusterId,
  target: props.target,
  namespace: props.startNamespace || context.namespace || '',
  clusterVersion: () => clusters.getCluster(props.clusterId)?.version,
})
const { doc, pickers } = form

const targetKind = computed({
  get: () => targetKindOf(doc.object),
  set: (next: TargetKind) => setTargetKind(doc, next),
})

const replicasHint = computed(() => {
  const now = form.facts.value?.replicas
  if (now === undefined) return undefined
  return now === 1 ? 'Now 1 replica.' : `Now ${now} replicas.`
})
const containers = computed(() => form.facts.value?.containers.map(c => c.name) ?? [])

const model = pageModel(form)
</script>

<template>
  <CreatePageShell :cluster-id="clusterId" :target="target" :model="model">
    <section class="flex flex-col gap-2" data-testid="hpa-target">
      <h2 class="text-sm font-medium">Target</h2>
      <div class="grid grid-cols-3 items-start gap-4">
        <div class="flex flex-col gap-1.5">
          <span class="text-sm font-medium">Target kind</span>
          <ChoiceMenu v-model="targetKind" name="Target kind" wide :options="TARGET_KINDS" />
        </div>
        <ObjectPicker
          v-if="targetKind !== 'other'"
          :key="targetKind" :path="[...TARGET_PATH, 'name']" :label="targetKind" :picker="pickers[targetKind]" required
        />
        <template v-else>
          <DocField
            :path="[...TARGET_PATH, 'apiVersion']" label="API version" required mono placeholder="apps/v1"
            hint="With its group: argoproj.io/v1alpha1"
          />
          <DocField :path="[...TARGET_PATH, 'kind']" label="Kind" required mono placeholder="Rollout" />
          <DocField :path="[...TARGET_PATH, 'name']" label="Name" required mono />
        </template>
      </div>
      <PathErrors :paths="[TARGET_PATH]" />
      <p v-for="note in form.targetNotes.value" :key="note" class="text-xs text-status-warning" data-testid="hpa-target-note">
        {{ note }}
      </p>
    </section>

    <div class="grid grid-cols-2 items-start gap-4">
      <DocField
        :path="['spec', 'minReplicas']" label="Min replicas" type="integer" :rules="{ min: 0 }" placeholder="1"
        hint="Empty: 1"
      />
      <DocField
        :path="['spec', 'maxReplicas']" label="Max replicas" type="integer" :rules="{ min: 1 }" required
        :hint="replicasHint"
      />
    </div>

    <HpaMetricsEditor
      :schema="form.schema.value" :schema-loading="form.schemaLoading.value" :container-offered="form.containerOffered.value"
      :notes="form.rowNotes.value" :containers="containers" @choose="form.chooseMetric"
    />

    <OtherFields :path="['spec']" :owned="HPA_SPEC_OWNED" :schema="form.schema.value" :loading="form.schemaLoading.value" />
  </CreatePageShell>
</template>
