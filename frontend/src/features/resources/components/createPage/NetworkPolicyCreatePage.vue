<script setup lang="ts">
/**
 * NetworkPolicyCreatePage — the create page of a NetworkPolicy
 * (networking.k8s.io/v1): the pods it applies to (a label selector with
 * "Fill from a workload", how many pods it selects now, which other policies
 * already apply to them), then incoming and outgoing traffic, each not
 * restricted here, denied, or allowed only by its rules (NetworkPolicyRuleEditor),
 * with "Allow all" as a preset. Restricted egress that lets no DNS through is
 * warned about, with "Allow DNS". No Other fields: the whole spec is drawn
 * here. In the frame every create page shares (CreatePageShell). State:
 * useNetworkPolicyForm.
 */
import { computed } from 'vue'
import { Plus } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import ChoiceMenu from '@/components/ChoiceMenu.vue'
import CreatePageShell from './CreatePageShell.vue'
import LabelSelectorEditor from './LabelSelectorEditor.vue'
import NetworkPolicyRuleEditor from './NetworkPolicyRuleEditor.vue'
import WorkloadFillButton from './WorkloadFillButton.vue'
import PathErrors from '../createWorkload/PathErrors.vue'
import { useClustersStore } from '@/stores/clustersStore'
import { useContextStore } from '@/stores/contextStore'
import { POD_SELECTOR_PATH, useNetworkPolicyForm } from '../../composables/useNetworkPolicyForm'
import { pageModel } from '../../composables/useCreatePage'
import { NAMESPACE_NAME_LABEL } from '../../createForm/labelSelectors'
import { keyedElements } from '../../createForm/itemIds'
import { getAt } from '../../createForm/objectPath'
import {
  DIRECTIONS, DIRECTION_STATES, addRule, allowsAll, directionState, rulesPath, type Direction,
} from '../../createForm/networkPolicyKinds'
import type { CreateTarget } from '../../createForm/createTargets'

const props = defineProps<{
  clusterId: string
  target: CreateTarget
  startNamespace: string
}>()

const clusters = useClustersStore()
const context = useContextStore()
const form = useNetworkPolicyForm({
  clusterId: props.clusterId,
  target: props.target,
  namespace: props.startNamespace || context.namespace || '',
  clusterVersion: () => clusters.getCluster(props.clusterId)?.version,
})
const { doc } = form

// The namespaces the app knows, suggested by name (the list may be limited: any name can be typed).
const namespaceSuggestions = computed(() => new Map([[NAMESPACE_NAME_LABEL, new Map(context.namespaces.map(name => [name, 0]))]]))

const TITLES: Record<Direction, string> = { Ingress: 'Incoming traffic (ingress)', Egress: 'Outgoing traffic (egress)' }

function stateHint(direction: Direction): string {
  const traffic = direction === 'Ingress' ? 'incoming' : 'outgoing'
  switch (directionState(doc.object, direction)) {
    case 'open': return `This policy does not restrict ${traffic} traffic; another policy on these pods still may.`
    case 'deny': return `All ${traffic} traffic of these pods is denied, unless another policy allows it.`
    default: return allowsAll(doc.object, direction)
      ? `All ${traffic} traffic is allowed.`
      : `Only what a rule allows gets through; rules add up.`
  }
}

const rules = (direction: Direction) => keyedElements(getAt(doc.object, rulesPath(direction)))

const model = pageModel(form)
</script>

<template>
  <CreatePageShell :cluster-id="clusterId" :target="target" :model="model">
    <p class="text-xs text-muted-foreground">A policy takes effect only where the cluster's network plugin enforces NetworkPolicy.</p>
    <PathErrors :paths="[['spec']]" />

    <LabelSelectorEditor :path="POD_SELECTOR_PATH" title="Pods this policy applies to" empty-text="Empty: every pod in the namespace.">
      <template #actions>
        <WorkloadFillButton
          :lists="form.fill.lists" :namespace="form.namespace.value" :filling="form.fill.filling.value"
          :note="form.fill.noteFor(POD_SELECTOR_PATH)" test-id="policy-fill" @fill="form.fillPods"
        />
      </template>
      <p
        v-if="form.pods.text.value" class="text-xs"
        :class="form.pods.none.value ? 'text-status-warning' : 'text-muted-foreground'" data-testid="policy-pods-count"
      >
        {{ form.pods.text.value }}
      </p>
      <p v-if="form.alsoApplies.value.length" class="text-xs text-muted-foreground" data-testid="policy-also">
        Also applies to these pods: {{ form.alsoApplies.value.join(', ') }}. Policies add up: what another allows stays allowed.
      </p>
    </LabelSelectorEditor>

    <PathErrors :paths="[['spec', 'policyTypes']]" />
    <section
      v-for="direction in DIRECTIONS" :key="direction"
      class="flex flex-col gap-3" :data-testid="`policy-${direction.toLowerCase()}`"
    >
      <div class="flex items-center justify-between gap-4">
        <h2 class="text-sm font-medium">{{ TITLES[direction] }}</h2>
        <div class="flex items-center gap-2">
          <ChoiceMenu
            :model-value="directionState(doc.object, direction)" :name="direction" :options="DIRECTION_STATES"
            @update:model-value="state => form.chooseDirection(direction, state)"
          />
          <Button
            variant="outline" size="sm" :disabled="allowsAll(doc.object, direction)"
            @click="form.chooseAllowAll(direction)"
          >
            Allow all
          </Button>
        </div>
      </div>
      <p class="text-xs text-muted-foreground">{{ stateHint(direction) }}</p>
      <PathErrors :paths="[rulesPath(direction)]" />
      <NetworkPolicyRuleEditor
        v-for="rule in rules(direction)" :key="rule.key"
        :form="form" :cluster-id="clusterId" :direction="direction" :index="rule.index"
        :namespace-suggestions="namespaceSuggestions"
      />
      <Button
        v-if="directionState(doc.object, direction) !== 'open'"
        variant="outline" size="sm" class="self-start" @click="addRule(doc, direction)"
      >
        <Plus class="size-3.5" />
        Add a rule
      </Button>
      <div
        v-if="direction === 'Egress' && form.dnsMissing.value"
        class="flex flex-col gap-1.5 rounded-md border border-status-warning/40 p-3" data-testid="policy-dns"
      >
        <p class="text-xs text-status-warning">Outgoing traffic is restricted and no rule lets DNS through: names will not resolve.</p>
        <div class="flex items-center gap-3">
          <Button variant="outline" size="sm" @click="form.allowDns()">Allow DNS</Button>
          <span class="text-xs text-muted-foreground">Allows UDP and TCP port 53 to any address. On OpenShift also allow port 5353.</span>
        </div>
      </div>
    </section>
  </CreatePageShell>
</template>
