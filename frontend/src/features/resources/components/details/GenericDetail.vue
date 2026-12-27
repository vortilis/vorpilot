<template>
  <div ref="rootRef" class="generic-detail p-4 space-y-4" tabindex="-1">
    <!-- Always rendered: compact inline info bar (age, UID, owner refs) -->
    <ResourceInfoBar
      :metadata="metadata"
      :cluster-id="clusterId"
    />

    <!-- KPI sections — rendered before Labels/Annotations for visual priority -->
    <DeploymentStatusSection
      v-if="hasSection('deployment-status')"
      :resource="resource"
    />
    <!-- ReplicaSetsSection: owned RS with New/Old classification -->
    <ReplicaSetsSection
      v-if="hasSection('deployment-replicasets')"
      :resource="resource"
      :cluster-id="clusterId"
    />
    <StatefulSetStatusSection v-if="hasSection('statefulset-status')" :resource="resource" />
    <DaemonSetStatusSection v-if="hasSection('daemonset-status')" :resource="resource" />
    <ReplicaSetStatusSection v-if="hasSection('replicaset-status')" :resource="resource" />
    <JobStatusSection v-if="hasSection('job-status')" :resource="resource" />
    <CronJobStatusSection v-if="hasSection('cronjob-status')" :resource="resource" />

    <!-- Partial resource KPI sections -->
    <PodStatusSection v-if="hasSection('pod-status')" :resource="resource" />
    <ServiceStatusSection v-if="hasSection('service-status')" :resource="resource" />
    <!-- ServiceEndpointsSection: live EndpointSlices for Service -->
    <ServiceEndpointsSection
      v-if="hasSection('service-endpoints')"
      :resource="resource"
      :cluster-id="clusterId"
    />
    <NodeStatusSection v-if="hasSection('node-status')" :resource="resource" />
    <NodeCapacitySection
      v-if="hasSection('node-capacity')"
      :resource="resource"
      :cluster-id="clusterId"
    />
    <TaintsSection v-if="hasSection('node-taints')" :resource="resource" />

    <!-- Node Lease section -->
    <NodeLeaseSection
      v-if="hasSection('node-lease')"
      :resource="resource"
      :cluster-id="clusterId"
    />

    <NamespaceStatusSection v-if="hasSection('namespace-status')" :resource="resource" />
    <SecretStatusSection v-if="hasSection('secret-status')" :resource="resource" />

    <!-- KPI sections of the less common kinds -->
    <ServiceAccountStatusSection
      v-if="hasSection('serviceaccount-status')"
      :resource="resource"
    />
    <PriorityClassStatusSection
      v-if="hasSection('priorityclass-status')"
      :resource="resource"
    />
    <IngressClassStatusSection
      v-if="hasSection('ingressclass-status')"
      :resource="resource"
    />
    <StorageClassStatusSection
      v-if="hasSection('storageclass-status')"
      :resource="resource"
    />
    <ReplicationControllerStatusSection
      v-if="hasSection('replicationcontroller-status')"
      :resource="resource"
    />
    <CsrStatusSection
      v-if="hasSection('csr-status')"
      :resource="resource"
    />

    <!-- KPI sections -->
    <HpaStatusSection v-if="hasSection('hpa-status')" :resource="resource" />
    <PvStatusSection v-if="hasSection('pv-status')" :resource="resource" />
    <PvcStatusSection v-if="hasSection('pvc-status')" :resource="resource" />
    <!-- UsingPodsSection: pods mounting this PVC -->
    <UsingPodsSection
      v-if="hasSection('pvc-pods')"
      :resource="resource"
      :cluster-id="clusterId"
    />
    <PdbStatusSection v-if="hasSection('pdb-status')" :resource="resource" />
    <!-- Usage over time from the metrics store; self-hides without one -->
    <UsageHistorySection
      v-if="hasSection('usage-history')"
      :resource="resource"
      :cluster-id="clusterId"
    />

    <!-- Webhook KPI section -->
    <WebhookStatusSection v-if="hasSection('webhook-status')" :resource="resource" />

    <!-- Labels + Annotations grid pair (after KPIs for visual priority) -->
    <div v-if="hasLabels || hasAnnotations" class="grid-pair">
      <LabelsSection v-if="hasLabels" :labels="metadata.labels" />
      <AnnotationsSection v-if="hasAnnotations" :annotations="visibleAnnotations" />
    </div>

    <!-- Table sections -->
    <IngressTlsSection v-if="hasSection('ingress-tls')" :resource="resource" />
    <IngressRulesSection v-if="hasSection('ingress-rules')" :resource="resource" />
    <HpaMetricsSection v-if="hasSection('hpa-metrics')" :resource="resource" />
    <PolicyRulesSection v-if="hasSection('policy-rules')" :resource="resource" />
    <SubjectsSection v-if="hasSection('subjects')" :resource="resource" />
    <NetworkPolicyRulesSection v-if="hasSection('networkpolicy-rules')" :resource="resource" />
    <VpaSection v-if="hasSection('vpa-info')" :resource="resource" />

    <!-- Webhook rules table -->
    <WebhookRulesSection
      v-if="hasSection('webhook-rules')"
      :resource="resource"
      :is-mutating="resource.kind === 'MutatingWebhookConfiguration'"
    />

    <!-- Table sections of the less common kinds -->
    <EndpointsSubsetsSection
      v-if="hasSection('endpoints-subsets')"
      :resource="resource"
    />
    <EndpointSliceSection
      v-if="hasSection('endpointslice-info')"
      :resource="resource"
    />
    <LimitRangeSection
      v-if="hasSection('limitrange-limits')"
      :resource="resource"
    />
    <ResourceQuotaSection
      v-if="hasSection('resourcequota-usage')"
      :resource="resource"
    />
    <CSINodeSection
      v-if="hasSection('csinode-drivers')"
      :resource="resource"
    />

    <!-- Template Containers: placeholder for workload pod template containers -->
    <TemplateContainersSection
      v-if="hasSection('template-containers') && descriptor.envSource"
      :resource="resource"
      :env-source="descriptor.envSource"
      :cluster-id="clusterId"
      :namespace="metadata.namespace"
    />

    <!-- Workload Pods/Jobs: embedded live table for workload-specific pods or jobs.
         Hidden for Services without spec.selector (headless/ExternalName).
         Deployment path: wrapped in <EmbeddedDeploymentRsTracker>
         which subscribes to owned ReplicaSets and exposes activeRsNames + sawFirstEvent
         via slot props; EmbeddedPodsSection forwards them into useEmbeddedPods to
         build the owner-ref chain fieldSelector. Non-Deployment path: unchanged. -->
    <template v-if="hasSection('workload-pods') && hasWorkloadSelector">
      <EmbeddedDeploymentRsTracker
        v-if="isDeployment"
        :cluster-id="clusterId"
        :deployment="deploymentForTracker"
        v-slot="{ activeRsNames, sawFirstEvent }"
      >
        <EmbeddedPodsSection
          :resource="resource"
          :cluster-id="clusterId"
          :mode="workloadPodsMode"
          :active-rs-names="activeRsNames"
          :saw-first-event="sawFirstEvent"
        />
      </EmbeddedDeploymentRsTracker>
      <EmbeddedPodsSection
        v-else
        :resource="resource"
        :cluster-id="clusterId"
        :mode="workloadPodsMode"
      />
    </template>

    <!-- Node Pods: show namespace column because pods come from multiple namespaces -->
    <EmbeddedPodsSection
      v-if="hasSection('node-pods')"
      :resource="resource"
      :cluster-id="clusterId"
      :show-namespace="true"
      :mode="nodePodsMode"
    />

    <!-- Namespace Pods: hide namespace column (redundant — all pods are in this namespace) -->
    <EmbeddedPodsSection
      v-if="hasSection('namespace-pods')"
      :resource="resource"
      :cluster-id="clusterId"
      :show-namespace="false"
      :mode="namespacePodsMode"
    />

    <!-- Namespace related resource sections -->
    <NamespaceQuotaSection
      v-if="hasSection('namespace-quotas')"
      :resource="resource"
      :cluster-id="clusterId"
    />
    <NamespaceLimitRangesSection
      v-if="hasSection('namespace-limitranges')"
      :resource="resource"
      :cluster-id="clusterId"
    />

    <!-- ContainerCards: for all Pods (parser returns spec-based entries for Pending pods) -->
    <ContainerCardsSection
      v-if="resource.kind === 'Pod'"
      :container-statuses="containerStatuses"
      :cluster-id="clusterId"
      :namespace="metadata.namespace"
      :pod-name="metadata.name"
    />

    <!-- Data: only if section in descriptor -->
    <DataSection
      v-if="hasSection('data')"
      :data="resource.data"
      :show-byte-sizes="resource.kind === 'Secret'"
    />

    <!-- Conditions: only if section in descriptor AND status.conditions present -->
    <ConditionsSection
      v-if="hasSection('conditions') && conditions.length > 0"
      :conditions="conditions"
    />

    <!-- Volumes: Pod + all workloads. envSource guard reuses same pattern as TemplateContainersSection -->
    <VolumesSection
      v-if="hasSection('volumes') && descriptor.envSource"
      :resource="resource"
      :env-source="descriptor.envSource"
    />

    <!-- Tolerations: Pod + all workloads -->
    <TolerationsSection
      v-if="hasSection('tolerations') && descriptor.envSource"
      :resource="resource"
      :env-source="descriptor.envSource"
    />

    <!-- Node Selector: Pod + all workloads -->
    <NodeSelectorSection
      v-if="hasSection('node-selector') && descriptor.envSource"
      :resource="resource"
      :env-source="descriptor.envSource"
    />

    <!-- Volume Claim Templates: StatefulSet only, no envSource needed -->
    <VolumeClaimTemplatesSection
      v-if="hasSection('volume-claim-templates')"
      :resource="resource"
    />

    <!-- Events: only if events subscription in descriptor AND events present -->
    <EventsSection
      v-if="descriptor.subscriptions.includes('events') && events.length > 0"
      :events="events"
    />

    <!-- Spec / Status: always at bottom (collapsible, raw YAML) -->
    <div v-if="hasSection('spec-tree') || hasSection('status-tree')" class="grid-pair">
      <YamlSection
        v-if="hasSection('spec-tree') && hasSpec"
        title="Spec"
        :data="resource.spec"
      />
      <YamlSection
        v-if="hasSection('status-tree') && hasStatus"
        title="Status"
        :data="resource.status"
      />
    </div>
  </div>
</template>

<script setup lang="ts">
/**
 * GenericDetail - Universal resource overview component (descriptor-driven)
 *
 * Renders sections based on DetailDescriptor from detailDescriptorConfig.
 * Each section type is conditionally rendered based on:
 * 1. Section present in descriptor.sections
 * 2. Actual data availability in resource
 *
 * Static sections always rendered: ResourceInfoBar (age/UID/owners), Labels, Annotations.
 * KPI sections rendered before Labels/Annotations for visual priority.
 * Conditional sections: Conditions, Env, Data, Spec/Status trees.
 * Live sections: ContainerCardsSection (Pod kind only), EventsSection (events).
 */
import { ref, computed, onMounted } from 'vue'
import type { ParsedResource } from '@/composables/useResourceDetail'
import type { DetailDescriptor, SectionType, K8sCondition } from '@/config/detailDescriptorConfig'
import ResourceInfoBar from './ResourceInfoBar.vue'
import LabelsSection from './LabelsSection.vue'
import AnnotationsSection from './AnnotationsSection.vue'
import ConditionsSection from './ConditionsSection.vue'
import DataSection from './DataSection.vue'
import YamlSection from './YamlSection.vue'
import EventsSection from './EventsSection.vue'
import ContainerCardsSection from './ContainerCardsSection.vue'
import DeploymentStatusSection from './DeploymentStatusSection.vue'
import StatefulSetStatusSection from './StatefulSetStatusSection.vue'
import DaemonSetStatusSection from './DaemonSetStatusSection.vue'
import ReplicaSetStatusSection from './ReplicaSetStatusSection.vue'
import JobStatusSection from './JobStatusSection.vue'
import CronJobStatusSection from './CronJobStatusSection.vue'
import ServiceAccountStatusSection from './ServiceAccountStatusSection.vue'
import PriorityClassStatusSection from './PriorityClassStatusSection.vue'
import IngressClassStatusSection from './IngressClassStatusSection.vue'
import StorageClassStatusSection from './StorageClassStatusSection.vue'
import ReplicationControllerStatusSection from './ReplicationControllerStatusSection.vue'
import CsrStatusSection from './CsrStatusSection.vue'
import EndpointsSubsetsSection from './EndpointsSubsetsSection.vue'
import EndpointSliceSection from './EndpointSliceSection.vue'
import LimitRangeSection from './LimitRangeSection.vue'
import ResourceQuotaSection from './ResourceQuotaSection.vue'
import CSINodeSection from './CSINodeSection.vue'
import HpaStatusSection from './HpaStatusSection.vue'
import PvStatusSection from './PvStatusSection.vue'
import PvcStatusSection from './PvcStatusSection.vue'
import PdbStatusSection from './PdbStatusSection.vue'
import IngressTlsSection from './IngressTlsSection.vue'
import IngressRulesSection from './IngressRulesSection.vue'
import HpaMetricsSection from './HpaMetricsSection.vue'
import PolicyRulesSection from './PolicyRulesSection.vue'
import SubjectsSection from './SubjectsSection.vue'
import NetworkPolicyRulesSection from './NetworkPolicyRulesSection.vue'
import VpaSection from './VpaSection.vue'
import PodStatusSection from './PodStatusSection.vue'
import ServiceStatusSection from './ServiceStatusSection.vue'
import NodeStatusSection from './NodeStatusSection.vue'
import NodeCapacitySection from './NodeCapacitySection.vue'
import TaintsSection from './TaintsSection.vue'
import NamespaceStatusSection from './NamespaceStatusSection.vue'
import SecretStatusSection from './SecretStatusSection.vue'
import TemplateContainersSection from './TemplateContainersSection.vue'
import EmbeddedPodsSection from './EmbeddedPodsSection.vue'
import EmbeddedDeploymentRsTracker from '@/features/resources/components/EmbeddedDeploymentRsTracker.vue'
import type { DeploymentLike } from '@/composables/useOwnedByDeployment'
import VolumesSection from './VolumesSection.vue'
import TolerationsSection from './TolerationsSection.vue'
import NodeSelectorSection from './NodeSelectorSection.vue'
import VolumeClaimTemplatesSection from './VolumeClaimTemplatesSection.vue'
import WebhookStatusSection from './WebhookStatusSection.vue'
import WebhookRulesSection from './WebhookRulesSection.vue'
import NamespaceQuotaSection from './NamespaceQuotaSection.vue'
import NamespaceLimitRangesSection from './NamespaceLimitRangesSection.vue'
import NodeLeaseSection from './NodeLeaseSection.vue'
import ServiceEndpointsSection from './ServiceEndpointsSection.vue'
import ReplicaSetsSection from './ReplicaSetsSection.vue'
import UsingPodsSection from './UsingPodsSection.vue'
import UsageHistorySection from './UsageHistorySection.vue'
import type { EmbeddedMode } from '@/composables/useEmbeddedPods'
import type { EventEntry } from '@/services/adapters/types'
import type { ContainerStatusEntry } from '@/utils/parseContainerStatus'

const rootRef = ref<HTMLElement | null>(null)
onMounted(() => rootRef.value?.focus())

const props = defineProps<{
  resource: ParsedResource
  clusterId: string
  descriptor: DetailDescriptor
  events: EventEntry[]
  containerStatuses: ContainerStatusEntry[]
}>()

const metadata = computed(() => props.resource.metadata)

// Annotations filtering - hide system annotations
const HIDDEN_ANNOTATIONS = [
  'kubectl.kubernetes.io/last-applied-configuration',
  'deployment.kubernetes.io/revision',
]

const visibleAnnotations = computed(() => {
  const annotations = metadata.value.annotations
  if (!annotations) return {}
  return Object.fromEntries(
    Object.entries(annotations)
      .filter(([key]) => !HIDDEN_ANNOTATIONS.includes(key))
  )
})

const hasLabels = computed(() =>
  metadata.value.labels && Object.keys(metadata.value.labels).length > 0
)

const hasAnnotations = computed(() =>
  visibleAnnotations.value && Object.keys(visibleAnnotations.value).length > 0
)

/** Check if a section type is present in the descriptor */
function hasSection(type: SectionType): boolean {
  return props.descriptor.sections.includes(type)
}

/** Mode computed for Node embedded pods — MUST be computed, NOT inline template object.
 * Inline objects create a new reference on every re-render → Vue watch detects change →
 * composable restarts subscription → infinite restart loop. */
const nodePodsMode = computed<EmbeddedMode>(() => ({
  kind: 'node',
  nodeName: metadata.value.name,
}))

/** Mode computed for Namespace embedded pods — same referential stability requirement. */
const namespacePodsMode = computed<EmbeddedMode>(() => ({
  kind: 'namespace',
  namespaceName: metadata.value.name,
}))

/** Guard: hide workload-pods section for Services without spec.selector (headless/ExternalName). */
const hasWorkloadSelector = computed(() => {
  if (props.resource.kind !== 'Service') return true
  const selector = (props.resource.spec as Record<string, unknown> | undefined)?.selector as Record<string, unknown> | undefined
  return !!selector && Object.keys(selector).length > 0
})

/** Mode for workload embedded pods.
 * Services use spec.selector (flat map) — selectorPath: 'direct'.
 * All other workloads use spec.selector.matchLabels — selectorPath: 'matchLabels' (default).
 * Referential stability via computed() prevents watch restart loops. */
const workloadPodsMode = computed<EmbeddedMode>(() => {
  if (props.resource.kind === 'Service') {
    return { kind: 'workload', resource: props.resource, selectorPath: 'direct' }
  }
  return { kind: 'workload', resource: props.resource }
})

/** True when the current resource is a Deployment — splits the `workload-pods`
 * template case so only Deployments are wrapped with <EmbeddedDeploymentRsTracker>. */
const isDeployment = computed(() => props.resource.kind === 'Deployment')

/** Stable-reference Deployment descriptor for <EmbeddedDeploymentRsTracker>.
 *
 * Hand-memoized by value. A naive `computed(() => ({ namespace, name }))` would
 * return a fresh object on every live Scout update (new resourceVersion, spec
 * churn, status churn) because `metadata.value` reloads. useOwnedByDeployment's
 * watch([cid, dep], { deep: true, immediate: true }) would fire on each ref
 * reassignment → stop()+start() on the RS subscription → a subscription storm
 * on every Deployment MODIFIED event. A tracker integration test is the regression pin.
 *
 * The closure-scoped `prev` reference preserves identity when values are
 * structurally unchanged. Null branches (wrong kind, missing coordinates)
 * set `prev = null`; `null === null` is already ref-stable. */
let prevDeploymentForTracker: DeploymentLike | null = null
const deploymentForTracker = computed<DeploymentLike | null>(() => {
  if (props.resource.kind !== 'Deployment') {
    prevDeploymentForTracker = null
    return null
  }
  const ns = metadata.value.namespace
  const name = metadata.value.name
  if (!ns || !name) {
    prevDeploymentForTracker = null
    return null
  }
  if (prevDeploymentForTracker !== null
    && prevDeploymentForTracker.namespace === ns
    && prevDeploymentForTracker.name === name) {
    return prevDeploymentForTracker
  }
  const next: DeploymentLike = { namespace: ns, name }
  prevDeploymentForTracker = next
  return next
})

/** Conditions from status.conditions (cast to K8sCondition[]) */
const conditions = computed<K8sCondition[]>(() => {
  const raw = props.resource.status?.conditions
  if (!Array.isArray(raw)) return []
  return raw as K8sCondition[]
})

/** Spec/Status availability for YamlSection v-if */
const hasSpec = computed(() =>
  props.resource.spec && Object.keys(props.resource.spec).length > 0
)

const hasStatus = computed(() =>
  props.resource.status && Object.keys(props.resource.status).length > 0
)
</script>

<style scoped>
.generic-detail {
  max-width: 1200px;
  margin: 0 auto;
  outline: none;
}

.grid-pair {
  display: grid;
  grid-template-columns: repeat(2, 1fr);
  gap: 1rem;
}

@media (max-width: 640px) {
  .grid-pair {
    grid-template-columns: 1fr;
  }
}
</style>
