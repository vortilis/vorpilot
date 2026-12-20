<script setup lang="ts">
/**
 * SchedulingSection — where the pods may run, on the Pod tab: the Affinity
 * feature's editors (node labels and rules, tolerations, pods to run next to
 * or away from) over the form's scheduling draft (useWorkloadForm.affinity),
 * plus a node by name and a priority class. The cluster's nodes, read once the
 * Pod tab is first opened (useAffinityNodes), feed the suggestions and "pods
 * can run on N of M nodes" (schedulingFacts.ts); without permission to list
 * nodes it works on typed values alone. A pod rule whose labels no longer
 * match these pods (renamed after the rule was added) is pointed out.
 */
import { computed, inject, ref, useId } from 'vue'
import { X } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import SearchSelect from '@/components/SearchSelect.vue'
import AffinityNodesTab from '../../affinity/AffinityNodesTab.vue'
import AffinityPodsTab from '../../affinity/AffinityPodsTab.vue'
import AffinityTolerationsTab from '../../affinity/AffinityTolerationsTab.vue'
import ObjectPicker from './ObjectPicker.vue'
import PathErrors from './PathErrors.vue'
import { normalizedForm, type AffinityForm } from '../../affinity/affinityModel'
import { daemonSetTolerations, summarizeNodes, type NodeInfo } from '../../affinity/nodeScheduling'
import { nodeFit, staleRuleLabels } from '../../createForm/schedulingFacts'
import type { NodesState } from '../../affinity/useAffinityNodes'
import { FORM_DOC } from '../../createForm/formDocContext'
import { readText, writeValue } from '../../createForm/formDoc'
import { getAt } from '../../createForm/objectPath'
import type { WorkloadKind } from '../../createForm/workloadKinds'
import type { WorkloadForm } from '../../composables/useWorkloadForm'
import type { PickerList } from '../../composables/usePickerList'

const props = defineProps<{
  kind: WorkloadKind
  form: WorkloadForm
  nodes: readonly NodeInfo[]
  nodesState: NodesState
  priorityClasses: PickerList
}>()

const { doc } = inject(FORM_DOC)!
const tab = ref('nodes')
const pod = computed(() => props.kind.podSpec)

const model = computed({
  get: () => props.form.affinity.value,
  set: (next: AffinityForm) => props.form.setAffinity(next),
})

const summary = computed(() => summarizeNodes(props.nodes))
const written = computed(() => normalizedForm(props.form.affinity.value))
const podLabels = computed<Record<string, string>>(() => {
  const labels = getAt(doc.object, props.kind.podTemplate ? [...props.kind.podTemplate, 'metadata', 'labels'] : ['metadata', 'labels'])
  return (typeof labels === 'object' && labels !== null ? labels : {}) as Record<string, string>
})

// A DaemonSet's pods get tolerations the controller adds: count them in.
const extra = computed(() => (props.kind.name === 'DaemonSet'
  ? daemonSetTolerations(getAt(doc.object, [...pod.value, 'hostNetwork']) === true)
  : []))
const nodeName = computed(() => readText(doc, [...pod.value, 'nodeName'], 'string'))
const fit = computed(() => nodeFit(props.nodes, written.value, extra.value, nodeName.value))
const stale = computed(() => staleRuleLabels(written.value.podRules, podLabels.value))
const nodeFieldId = `scheduling-node-${useId()}`

const nodeOptions = computed(() => props.nodes.map(node => ({ value: node.name })))
function setNodeName(next: string): void {
  writeValue(doc, [...pod.value, 'nodeName'], next.trim() || undefined)
}

const nodesNote = computed(() => {
  if (props.nodesState === 'no-access') return "You don't have permission to list nodes: no suggestions and no node count."
  if (props.nodesState === 'unavailable') return 'The nodes could not be read: no suggestions and no node count.'
  return ''
})
</script>

<template>
  <div class="flex flex-col gap-3">
    <div class="text-sm font-medium">Scheduling</div>
    <PathErrors :paths="[[...pod, 'nodeSelector'], [...pod, 'affinity'], [...pod, 'tolerations'], [...pod, 'nodeName']]" />

    <Tabs v-model="tab">
      <TabsList>
        <TabsTrigger value="nodes" class="text-xs">Nodes</TabsTrigger>
        <TabsTrigger value="tolerations" class="text-xs">Tolerations ({{ written.tolerations.length }})</TabsTrigger>
        <TabsTrigger value="pods" class="text-xs">Pods ({{ written.podRules.length }})</TabsTrigger>
      </TabsList>
      <TabsContent value="nodes" class="pt-3">
        <AffinityNodesTab v-model="model" :labels="summary.labels" />
      </TabsContent>
      <TabsContent value="tolerations" class="pt-3">
        <AffinityTolerationsTab v-model="model" :taints="summary.taints" />
      </TabsContent>
      <TabsContent value="pods" class="pt-3">
        <AffinityPodsTab v-model="model" :topology-keys="summary.topologyKeys" :pod-labels="podLabels" />
      </TabsContent>
    </Tabs>

    <p v-if="stale.length" class="text-xs text-status-warning" data-testid="scheduling-stale">
      Pod rules name {{ stale.join(', ') }}, which these pods no longer have: check the rules after a rename.
    </p>

    <template v-if="nodesState === 'ready'">
      <p v-if="fit.kind === 'named'" class="text-xs" :class="fit.exists ? 'text-muted-foreground' : 'text-destructive'" data-testid="scheduling-fit">
        {{ fit.exists ? `Pods go to ${fit.name}; the rules above do not apply.` : `No node is named ${fit.name}: the pods will stay Pending.` }}
      </p>
      <p v-else class="text-xs" :class="fit.fitting === 0 ? 'text-destructive' : 'text-muted-foreground'" data-testid="scheduling-fit">
        Pods can run on {{ fit.fitting }} of {{ fit.total }} {{ fit.total === 1 ? 'node' : 'nodes' }}
      </p>
    </template>
    <p v-else-if="nodesState === 'loading'" class="text-xs text-muted-foreground">Reading nodes…</p>
    <p v-else-if="nodesNote" class="text-xs text-muted-foreground">{{ nodesNote }}</p>

    <div class="grid grid-cols-2 gap-3">
      <div class="flex flex-col gap-1.5">
        <label :for="nodeFieldId" class="text-sm font-medium">Node</label>
        <div class="flex items-center gap-1">
          <SearchSelect
            :id="nodeFieldId"
            :model-value="nodeName"
            :options="nodeOptions"
            allow-typed
            placeholder="Any node the rules allow"
            @update:model-value="setNodeName"
          />
          <Button v-if="nodeName" variant="ghost" size="icon" class="size-8 shrink-0" title="Clear the node" @click="setNodeName('')">
            <X class="size-3.5" />
          </Button>
        </div>
        <p class="text-xs text-muted-foreground">Skips the scheduler: the pod goes to this node or nowhere.</p>
      </div>
      <ObjectPicker :path="[...pod, 'priorityClassName']" label="Priority class" :picker="priorityClasses" />
    </div>
  </div>
</template>
