<script setup lang="ts">
/**
 * PdbCreatePage — the create page of a PodDisruptionBudget (policy/v1): the
 * pods it covers (a label selector with "Fill from a workload" and how many
 * it selects now; empty covers every pod of the namespace, which is warned
 * about), the budget — Min available or Max unavailable, a number or a
 * percent — with what it allows on these pods, and the policy for pods that
 * are not ready, where the cluster takes it. What would keep evictions from
 * working (no eviction possible, owners the controller cannot scale, another
 * budget on the same pods) shows as warnings; they never stop a create. In
 * the frame every create page shares (CreatePageShell). State: usePdbForm.
 */
import { computed } from 'vue'
import ChoiceMenu from '@/components/ChoiceMenu.vue'
import CreatePageShell from './CreatePageShell.vue'
import LabelSelectorEditor from './LabelSelectorEditor.vue'
import WorkloadFillButton from './WorkloadFillButton.vue'
import DocField from '../createForm/DocField.vue'
import PathErrors from '../createWorkload/PathErrors.vue'
import { useClustersStore } from '@/stores/clustersStore'
import { useContextStore } from '@/stores/contextStore'
import { usePdbForm } from '../../composables/usePdbForm'
import { pageModel } from '../../composables/useCreatePage'
import {
  BUDGET_KINDS, EVICTION_POLICIES, EVICTION_POLICY_PATH, SELECTOR_PATH, budgetPath, setBudgetKind, type BudgetKind,
} from '../../createForm/pdbKinds'
import type { CreateTarget } from '../../createForm/createTargets'

const props = defineProps<{
  clusterId: string
  target: CreateTarget
  startNamespace: string
}>()

const clusters = useClustersStore()
const context = useContextStore()
const form = usePdbForm({
  clusterId: props.clusterId,
  target: props.target,
  namespace: props.startNamespace || context.namespace || '',
  clusterVersion: () => clusters.getCluster(props.clusterId)?.version,
})
const { doc } = form

const budgetKind = computed({
  get: () => form.kind.value,
  set: (next: BudgetKind) => setBudgetKind(doc, next),
})
const budgetLabel = computed(() => BUDGET_KINDS.find(k => k.value === budgetKind.value)!.label)
const budgetHint = computed(() => (budgetKind.value === 'minAvailable'
  ? 'Pods that must stay up: a number, or a percent of the replicas (rounded up).'
  : 'Pods that may be down at once: a number, or a percent of the replicas (rounded up).'))

const model = pageModel(form)
</script>

<template>
  <CreatePageShell :cluster-id="clusterId" :target="target" :model="model">
    <LabelSelectorEditor :path="SELECTOR_PATH" title="Pods this budget covers" empty-text="">
      <template #actions>
        <WorkloadFillButton
          :lists="form.fill.lists" :namespace="form.namespace.value" :filling="form.fill.filling.value"
          :note="form.fill.noteFor(SELECTOR_PATH)" test-id="pdb-fill" @fill="form.fillFrom"
        />
      </template>
      <p v-if="form.selectsAll.value" class="text-xs text-status-warning" data-testid="pdb-all">Covers every pod in the namespace.</p>
      <p
        v-if="form.pods.text.value" class="text-xs"
        :class="form.pods.none.value ? 'text-status-warning' : 'text-muted-foreground'" data-testid="pdb-pods-count"
      >
        {{ form.pods.text.value }}
      </p>
    </LabelSelectorEditor>

    <section class="flex flex-col gap-2" data-testid="pdb-budget">
      <h2 class="text-sm font-medium">Budget</h2>
      <PathErrors :paths="[['spec']]" />
      <div class="grid grid-cols-2 items-start gap-4">
        <div class="flex flex-col gap-1.5">
          <span class="text-sm font-medium">Kind</span>
          <ChoiceMenu v-model="budgetKind" name="Budget" wide :options="BUDGET_KINDS" />
        </div>
        <DocField
          :key="budgetKind"
          :path="budgetPath(budgetKind)" :label="budgetLabel" type="intOrString" :rules="{ min: 0 }" required mono
          placeholder="1 or 50%" :hint="budgetHint"
        />
      </div>
      <p v-if="form.example.value" class="text-xs text-muted-foreground" data-testid="pdb-example">{{ form.example.value }}</p>
      <p v-for="warning in form.warnings.value" :key="warning" class="text-xs text-status-warning" data-testid="pdb-warning">
        {{ warning }}
      </p>
    </section>

    <DocField
      v-if="form.evictionPolicyOffered.value"
      :path="EVICTION_POLICY_PATH" label="Pods that are not ready" kind="choice" :options="EVICTION_POLICIES"
      hint="IfHealthyBudget evicts a pod that is not ready only while the budget holds. AlwaysAllow always does, so such a pod never holds up a drain; the Kubernetes docs recommend it."
    />
  </CreatePageShell>
</template>
