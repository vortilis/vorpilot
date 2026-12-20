<script setup lang="ts">
/**
 * ServiceCreatePage — the create page of a Service: its type (a switch that
 * would remove something entered asks first), the selector with "Fill from a
 * workload" (or the DNS name of an ExternalName), the ports, session affinity
 * and the external traffic policy, and Other fields for the rest the type
 * takes — in the frame every create page shares (CreatePageShell). State:
 * useServiceForm, created here so the frame's fields and the sections edit
 * one object.
 */
import { computed } from 'vue'
import ChoiceMenu from '@/components/ChoiceMenu.vue'
import CreatePageShell from './CreatePageShell.vue'
import ServicePortsEditor from './ServicePortsEditor.vue'
import WorkloadFillButton from './WorkloadFillButton.vue'
import DocField from '../createForm/DocField.vue'
import OtherFields from '../createWorkload/OtherFields.vue'
import PathErrors from '../createWorkload/PathErrors.vue'
import { useClustersStore } from '@/stores/clustersStore'
import { useContextStore } from '@/stores/contextStore'
import { useServiceForm } from '../../composables/useServiceForm'
import { pageModel } from '../../composables/useCreatePage'
import { getAt } from '../../createForm/objectPath'
import {
  SERVICE_TYPE_OPTIONS, externalNameHint, serviceSpecOwned, takesNodePorts, type ServiceType,
} from '../../createForm/serviceKinds'
import type { CreateTarget } from '../../createForm/createTargets'

const props = defineProps<{
  clusterId: string
  target: CreateTarget
  startNamespace: string
}>()

const clusters = useClustersStore()
const context = useContextStore()
const form = useServiceForm({
  clusterId: props.clusterId,
  target: props.target,
  namespace: props.startNamespace || context.namespace || '',
  clusterVersion: () => clusters.getCluster(props.clusterId)?.version,
})
const { doc, type } = form

const typeChoice = computed({
  get: () => type.value,
  set: (next: ServiceType) => void form.chooseType(next),
})

const exposed = computed(() => takesNodePorts(type.value))
const external = computed(() => type.value === 'ExternalName')
// A Headless Service's cluster IP is its type; another's shows its errors in Other fields.
const typeErrorPaths = computed(() => (type.value === 'Headless'
  ? [['spec', 'type'], ['spec', 'clusterIP'], ['spec', 'clusterIPs'], ['spec', 'clusterIPs', 0]]
  : [['spec', 'type']]))
const selectorEmpty = computed(() => {
  const selector = getAt(doc.object, ['spec', 'selector'])
  return !external.value && (typeof selector !== 'object' || selector === null || Object.keys(selector).length === 0)
})

const AFFINITY = [{ value: '', label: 'None' }, { value: 'ClientIP', label: 'ClientIP (same client, same pod)' }]
const POLICY = [{ value: '', label: 'Cluster' }, { value: 'Local', label: 'Local (keeps the client address)' }]

const model = pageModel(form)
</script>

<template>
  <CreatePageShell :cluster-id="clusterId" :target="target" :model="model">
    <div class="grid grid-cols-2 gap-4">
      <div class="flex flex-col gap-1.5">
        <span class="text-sm font-medium">Type</span>
        <ChoiceMenu v-model="typeChoice" name="Type" wide :options="SERVICE_TYPE_OPTIONS" />
        <PathErrors :paths="typeErrorPaths" />
        <p v-if="type === 'Headless'" class="text-xs text-muted-foreground">
          Each pod gets a DNS name. For a StatefulSet whose pods must find each other before they are ready,
          add publishNotReadyAddresses in Other fields.
        </p>
      </div>
      <div v-if="external" class="flex flex-col gap-1">
        <DocField :path="['spec', 'externalName']" label="External name" required mono placeholder="db.example.com" />
        <p v-if="externalNameHint(doc.object)" class="text-xs text-status-warning">{{ externalNameHint(doc.object) }}</p>
      </div>
    </div>

    <section v-if="!external" class="flex flex-col gap-2">
      <div class="flex items-end justify-between gap-4">
        <h2 class="text-sm font-medium">Selector</h2>
        <WorkloadFillButton
          :lists="form.fillLists" :namespace="form.namespace.value" :filling="form.filling.value" :note="form.fillNote.value"
          test-id="service-fill" @fill="form.fillFrom"
        />
      </div>
      <DocField
        :path="['spec', 'selector']" label="Pod labels" kind="map" key-placeholder="app" value-placeholder="web"
        data-testid="service-selector"
      />
      <p v-if="selectorEmpty" class="text-xs text-muted-foreground" data-testid="service-selector-empty">
        No selector: the Service picks no pods by itself; its EndpointSlices are yours to manage.
      </p>
    </section>

    <ServicePortsEditor
      :node-ports="exposed"
      :note="external ? 'An ExternalName Service names its ports for reference only: traffic goes to the external name.' : undefined"
    />

    <div class="grid grid-cols-2 gap-4">
      <DocField :path="['spec', 'sessionAffinity']" label="Session affinity" kind="choice" :options="AFFINITY" />
      <DocField
        v-if="exposed"
        :path="['spec', 'externalTrafficPolicy']" label="External traffic policy" kind="choice" :options="POLICY"
      />
    </div>

    <OtherFields
      :path="['spec']" :owned="serviceSpecOwned(doc.object)" :schema="form.schema.value" :loading="form.schemaLoading.value"
    />
  </CreatePageShell>
</template>
