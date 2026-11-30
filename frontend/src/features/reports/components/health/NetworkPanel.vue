<!--
  NetworkPanel - Network health panel (v2: Services + Ingresses + Network Policies).

  Three collapsible groups by resource type (rendered only when non-empty):
    Services group (worst-severity icon: error if dead, else warning):
      Dead        — all endpoints not ready (status-error)
      No Backends — selector matches no pods (status-warning)
      Degraded    — partial endpoint readiness (status-warning)
    Ingresses group (worst-severity icon: error > warning > info):
      No Address  — LB not provisioned (status-error)
      No Backends — no routing rules (status-warning)
      No TLS      — named hosts over plain HTTP (status-info)
    Network Policies group (informational, muted icon):
      Default Deny — ingress|egress|both (status-info)
      Namespace-wide — applies to all pods (muted-foreground)

  Empty state: "No network issues" (shown when all three arrays empty).
  Header: issue badge (services + ingresses only), separate muted policy count for netpol info.
  Expand/collapse pattern reused from AlertsPanel.
-->
<script lang="ts">
// Module scope — OUTSIDE the component fn, so all NetworkPanel instances share one
// ref (the useTopology.ts singleton pattern). Persists to localStorage.
import { useStorage } from '@vueuse/core'

const NETWORK_ALL_SERVICES_KEY = 'vorp-health-network-all-services'
const showAllServices = useStorage(NETWORK_ALL_SERVICES_KEY, false)
</script>

<script setup lang="ts">
import { ref, computed } from 'vue'
import { CheckCircle, AlertCircle, AlertTriangle, Info, ChevronDown, ChevronRight } from 'lucide-vue-next'
import { Checkbox } from '@/components/ui/checkbox'
import { Tooltip, TooltipContent, TooltipTrigger } from '@/components/ui/tooltip'
import NestedRingGauge from './NestedRingGauge.vue'
import { ringFraction, countRingColor, type RingSpec } from '../../lib/ringMath'
import type { ServiceNetworkIssue, IngressHealthIssue, NetworkPolicyInfo, ServiceSummary } from '../../lib/healthTypes'

interface Props {
  issues: ServiceNetworkIssue[]
  ingressIssues: IngressHealthIssue[]
  networkPolicies: NetworkPolicyInfo[]
  serviceSummary: ServiceSummary
}

const props = defineProps<Props>()

// serviceIssues === analyzeServiceEndpoints(rows).length === props.issues.length (single source):
// the monitored-universe problem count. It is the SAME in both modes — the toggle changes only
// the healthy pool and the denominator, never the problem count.
const serviceIssues = computed(() =>
  props.serviceSummary.monitoredTotal - props.serviceSummary.monitoredHealthy,
)
// The component just picks the pair. Checked → the all-universe
// pair (allHealthy, allTotal) where allHealthy = allTotal − issues (selectorless services can't be
// endpoint-checked and count as healthy); unchecked → the monitored pair (monitoredHealthy,
// monitoredTotal). readyHealthy = readyDenom − serviceIssues yields monitoredHealthy in monitored
// mode and allHealthy in all mode — one expression, both pairs, no re-aggregation.
const readyDenom = computed(() =>
  showAllServices.value ? props.serviceSummary.allTotal : props.serviceSummary.monitoredTotal,
)
const readyHealthy = computed(() => readyDenom.value - serviceIssues.value)
const readyRings = computed<RingSpec[]>(() => [{
  frac: ringFraction(readyHealthy.value, readyDenom.value),
  color: countRingColor(serviceIssues.value, readyDenom.value),
}])

// Services
const deadServices = computed(() => props.issues.filter(i => i.severity === 'dead'))
const noBackendServices = computed(() => props.issues.filter(i => i.severity === 'no-backends'))
const degradedServices = computed(() => props.issues.filter(i => i.severity === 'degraded'))

// Ingresses
const noAddressIngresses = computed(() => props.ingressIssues.filter(i => i.severity === 'no-address'))
const noBackendIngresses = computed(() => props.ingressIssues.filter(i => i.severity === 'no-backends'))
const noTlsIngresses = computed(() => props.ingressIssues.filter(i => i.severity === 'no-tls'))

// Issue badge count — only real issues (services + ingresses), NOT informational netpol entries
const issueCount = computed(() => props.issues.length + props.ingressIssues.length)
// Any content to show (issues OR informational netpol entries)
const hasContent = computed(() =>
  props.issues.length + props.ingressIssues.length + props.networkPolicies.length > 0
)

// Section visibility
const hasServiceIssues = computed(() => props.issues.length > 0)
const hasIngressIssues = computed(() => props.ingressIssues.length > 0)
const hasNetpolInfo = computed(() => props.networkPolicies.length > 0)

// Severity icon logic per group
const servicesSeverity = computed(() => {
  if (deadServices.value.length > 0) return 'error'
  return 'warning'
})

const ingressesSeverity = computed(() => {
  if (noAddressIngresses.value.length > 0) return 'error'
  if (noBackendIngresses.value.length > 0) return 'warning'
  return 'info'
})

// Expand/collapse state (AlertsPanel pattern)
const expandedGroups = ref(new Set<string>())

function toggleGroup(key: string) {
  if (expandedGroups.value.has(key)) {
    expandedGroups.value.delete(key)
  } else {
    expandedGroups.value.add(key)
  }
  expandedGroups.value = new Set(expandedGroups.value)
}
</script>

<template>
  <div class="bg-card border border-border rounded-sm flex flex-col h-full overflow-hidden">
    <!-- Header -->
    <div class="flex items-center gap-2 px-4 py-3 border-b border-border shrink-0">
      <span class="text-sm font-medium">Network</span>
      <NestedRingGauge
        v-if="readyDenom > 0"
        :rings="readyRings" :size="38" :notch="0" :thickness="5"
      />
      <span v-if="readyDenom > 0" class="text-xs text-muted-foreground">
        {{ readyHealthy }}/{{ readyDenom }} ready
      </span>
      <span class="ml-auto flex items-center gap-3">
        <Tooltip :delay-duration="400">
          <TooltipTrigger as-child>
            <label class="flex items-center gap-1.5 text-xs text-muted-foreground cursor-pointer select-none">
              <Checkbox :model-value="showAllServices" class="size-3.5" @update:model-value="showAllServices = !!$event" />
              All services
            </label>
          </TooltipTrigger>
          <TooltipContent side="top" :side-offset="4" class="max-w-xs text-xs">
            Include services without selectors (ExternalName, headless) — they can't be
            endpoint-checked and count as healthy.
          </TooltipContent>
        </Tooltip>
        <span v-if="issueCount > 0" class="text-xs text-status-warning">
          {{ issueCount }} {{ issueCount === 1 ? 'issue' : 'issues' }}
        </span>
        <span v-if="hasNetpolInfo" class="text-xs text-muted-foreground">
          {{ networkPolicies.length }} {{ networkPolicies.length === 1 ? 'policy' : 'policies' }}
        </span>
      </span>
    </div>

    <!-- Empty state -->
    <div v-if="!hasContent" class="flex items-center gap-2 px-4 py-6 text-status-success">
      <CheckCircle class="size-4 shrink-0" />
      <span class="text-sm">No network issues</span>
    </div>

    <!-- Content -->
    <div v-if="hasContent" class="flex-1 overflow-y-auto p-4 flex flex-col gap-2">

      <!-- ── Services ── -->
      <div v-if="hasServiceIssues" class="border border-border rounded-xs overflow-hidden">
        <button
          class="w-full flex items-center gap-2 px-3 py-2 hover:bg-muted/50 text-left"
          @click="toggleGroup('services')"
        >
          <AlertCircle v-if="servicesSeverity === 'error'" class="size-3.5 text-status-error shrink-0" />
          <AlertTriangle v-else class="size-3.5 text-status-warning shrink-0" />
          <span class="text-sm font-medium flex-1">Services</span>
          <span class="text-xs text-primary">{{ issues.length }} {{ issues.length === 1 ? 'issue' : 'issues' }}</span>
          <ChevronDown v-if="expandedGroups.has('services')" class="size-3.5 text-muted-foreground" />
          <ChevronRight v-else class="size-3.5 text-muted-foreground" />
        </button>

        <div v-if="expandedGroups.has('services')" class="border-t border-border bg-muted/20">
          <!-- Dead -->
          <div v-for="svc in deadServices" :key="`${svc.namespace}/${svc.name}`" class="px-4 py-1.5 text-xs">
            <span class="text-foreground">{{ svc.namespace }}/{{ svc.name }}</span>
            <span class="text-status-error"> — 0/{{ svc.totalEndpoints }} endpoints ready</span>
          </div>
          <!-- No Backends -->
          <div v-for="svc in noBackendServices" :key="`${svc.namespace}/${svc.name}`" class="px-4 py-1.5 text-xs">
            <span class="text-foreground">{{ svc.namespace }}/{{ svc.name }}</span>
            <span class="text-status-warning"> — no endpoints</span>
          </div>
          <!-- Degraded -->
          <div v-for="svc in degradedServices" :key="`${svc.namespace}/${svc.name}`" class="px-4 py-1.5 text-xs">
            <span class="text-foreground">{{ svc.namespace }}/{{ svc.name }}</span>
            <span class="text-status-warning"> — {{ svc.readyEndpoints }}/{{ svc.totalEndpoints }} endpoints ({{ svc.readyPercent }}%)</span>
          </div>
        </div>
      </div>

      <!-- ── Ingresses ── -->
      <div v-if="hasIngressIssues" class="border border-border rounded-xs overflow-hidden">
        <button
          class="w-full flex items-center gap-2 px-3 py-2 hover:bg-muted/50 text-left"
          @click="toggleGroup('ingresses')"
        >
          <AlertCircle v-if="ingressesSeverity === 'error'" class="size-3.5 text-status-error shrink-0" />
          <AlertTriangle v-else-if="ingressesSeverity === 'warning'" class="size-3.5 text-status-warning shrink-0" />
          <Info v-else class="size-3.5 text-status-info shrink-0" />
          <span class="text-sm font-medium flex-1">Ingresses</span>
          <span class="text-xs text-primary">{{ ingressIssues.length }} {{ ingressIssues.length === 1 ? 'issue' : 'issues' }}</span>
          <ChevronDown v-if="expandedGroups.has('ingresses')" class="size-3.5 text-muted-foreground" />
          <ChevronRight v-else class="size-3.5 text-muted-foreground" />
        </button>

        <div v-if="expandedGroups.has('ingresses')" class="border-t border-border bg-muted/20">
          <!-- No Address -->
          <div v-for="ing in noAddressIngresses" :key="`${ing.namespace}/${ing.name}`" class="px-4 py-1.5 text-xs">
            <span class="text-foreground">{{ ing.namespace }}/{{ ing.name }}</span>
            <span class="text-status-error"> — no LB address</span>
          </div>
          <!-- No Backends -->
          <div v-for="ing in noBackendIngresses" :key="`${ing.namespace}/${ing.name}`" class="px-4 py-1.5 text-xs">
            <span class="text-foreground">{{ ing.namespace }}/{{ ing.name }}</span>
            <span class="text-status-warning"> — no routing rules</span>
          </div>
          <!-- No TLS -->
          <div v-for="ing in noTlsIngresses" :key="`${ing.namespace}/${ing.name}`" class="px-4 py-1.5 text-xs">
            <span class="text-foreground">{{ ing.namespace }}/{{ ing.name }}</span>
            <span class="text-status-info"> — HTTP only</span>
            <span v-if="ing.hosts" class="text-muted-foreground"> ({{ ing.hosts }})</span>
          </div>
        </div>
      </div>

      <!-- ── Network Policies ── -->
      <div v-if="hasNetpolInfo" class="border border-border rounded-xs overflow-hidden">
        <button
          class="w-full flex items-center gap-2 px-3 py-2 hover:bg-muted/50 text-left"
          @click="toggleGroup('netpol')"
        >
          <Info class="size-3.5 text-muted-foreground shrink-0" />
          <span class="text-sm font-medium flex-1">Network Policies</span>
          <span class="text-xs text-muted-foreground">{{ networkPolicies.length }} {{ networkPolicies.length === 1 ? 'policy' : 'policies' }}</span>
          <ChevronDown v-if="expandedGroups.has('netpol')" class="size-3.5 text-muted-foreground" />
          <ChevronRight v-else class="size-3.5 text-muted-foreground" />
        </button>

        <div v-if="expandedGroups.has('netpol')" class="border-t border-border bg-muted/20">
          <div v-for="pol in networkPolicies" :key="`${pol.namespace}/${pol.name}`" class="px-4 py-1.5 text-xs">
            <span class="text-foreground">{{ pol.namespace }}/{{ pol.name }}</span>
            <span v-if="pol.isDefaultDenyIngress && pol.isDefaultDenyEgress" class="text-status-info">
              — default deny ingress+egress
            </span>
            <span v-else-if="pol.isDefaultDenyIngress" class="text-status-info">
              — default deny ingress
            </span>
            <span v-else-if="pol.isDefaultDenyEgress" class="text-status-info">
              — default deny egress
            </span>
            <span v-if="pol.isSelectAll" class="text-muted-foreground">
              {{ (pol.isDefaultDenyIngress || pol.isDefaultDenyEgress) ? ', ' : ' — ' }}applies to all pods
            </span>
          </div>
        </div>
      </div>

    </div>
  </div>
</template>
