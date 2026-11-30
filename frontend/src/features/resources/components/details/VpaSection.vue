<template>
  <!--
    VpaSection — VerticalPodAutoscaler: target ref, update policy, container policies,
    recommendations table (container/CPU/Memory target/lower/upper).
    Self-hides when spec absent.
  -->
  <fieldset v-if="hasContent" class="section-card">
    <legend class="section-title">VerticalPodAutoscaler</legend>

    <!-- Target + Update Policy header row -->
    <div class="flex flex-wrap gap-4 mb-3 text-sm">
      <div v-if="targetRef">
        <span class="text-muted-foreground text-xs uppercase tracking-wide mr-1">Target</span>
        <ResourceRefLink :link="targetRefLink">
          <span class="font-mono">{{ targetRef }}</span>
        </ResourceRefLink>
      </div>
      <div v-if="updateMode">
        <span class="text-muted-foreground text-xs uppercase tracking-wide mr-1">Update Mode</span>
        <span>{{ updateMode }}</span>
      </div>
    </div>

    <!-- Container Policies -->
    <template v-if="containerPolicies.length > 0">
      <p class="text-xs text-muted-foreground mb-1">Container Policies</p>
      <table class="detail-table mb-3">
        <thead>
          <tr>
            <th class="detail-th">Container</th>
            <th class="detail-th">Mode</th>
            <th class="detail-th">Min CPU</th>
            <th class="detail-th">Max CPU</th>
            <th class="detail-th">Min Mem</th>
            <th class="detail-th">Max Mem</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="p in containerPolicies" :key="p.container" class="detail-row">
            <td class="detail-td font-mono">{{ p.container }}</td>
            <td class="detail-td text-muted-foreground">{{ p.mode }}</td>
            <td class="detail-td font-mono text-muted-foreground">{{ p.minCpu }}</td>
            <td class="detail-td font-mono text-muted-foreground">{{ p.maxCpu }}</td>
            <td class="detail-td font-mono text-muted-foreground">{{ p.minMem }}</td>
            <td class="detail-td font-mono text-muted-foreground">{{ p.maxMem }}</td>
          </tr>
        </tbody>
      </table>
    </template>

    <!-- Recommendations -->
    <template v-if="recommendations.length > 0">
      <p class="text-xs text-muted-foreground mb-1">Recommendations</p>
      <table class="detail-table">
        <thead>
          <tr>
            <th class="detail-th">Container</th>
            <th class="detail-th">CPU Target</th>
            <th class="detail-th">CPU Lower</th>
            <th class="detail-th">CPU Upper</th>
            <th class="detail-th">Mem Target</th>
            <th class="detail-th">Mem Lower</th>
            <th class="detail-th">Mem Upper</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="r in recommendations" :key="r.container" class="detail-row">
            <td class="detail-td font-mono">{{ r.container }}</td>
            <td class="detail-td font-mono text-status-success">{{ r.cpuTarget }}</td>
            <td class="detail-td font-mono text-muted-foreground">{{ r.cpuLower }}</td>
            <td class="detail-td font-mono text-muted-foreground">{{ r.cpuUpper }}</td>
            <td class="detail-td font-mono text-status-success">{{ r.memTarget }}</td>
            <td class="detail-td font-mono text-muted-foreground">{{ r.memLower }}</td>
            <td class="detail-td font-mono text-muted-foreground">{{ r.memUpper }}</td>
          </tr>
        </tbody>
      </table>
    </template>
  </fieldset>
</template>

<script setup lang="ts">
/**
 * VpaSection — renders VerticalPodAutoscaler spec + status.recommendation.
 * Uses formatCpuSmart / formatMemHuman from k8sResourceParsers for value display.
 * Registered via 'vpa-info' SectionType.
 */
import { computed } from 'vue'
import ResourceRefLink from '@/components/ResourceRefLink.vue'
import type { ResourceLink } from '@/utils/resourceLinkRegistry'
import type { ParsedResource } from '@/composables/useResourceDetail'
import { formatCpuSmart, formatMemHuman } from '@/lib/k8sResourceParsers'

const props = defineProps<{ resource: ParsedResource }>()

interface ContainerPolicy {
  container: string; mode: string
  minCpu: string; maxCpu: string; minMem: string; maxMem: string
}
interface Recommendation {
  container: string
  cpuTarget: string; cpuLower: string; cpuUpper: string
  memTarget: string; memLower: string; memUpper: string
}

const spec = computed(() => props.resource.spec as Record<string, unknown> | undefined)
const status = computed(() => props.resource.status as Record<string, unknown> | undefined)

const targetRef = computed<string | null>(() => {
  const ref = spec.value?.targetRef as Record<string, string> | undefined
  return ref ? `${ref.kind}/${ref.name}` : null
})

const targetRefLink = computed<ResourceLink | null>(() => {
  if (!targetRef.value) return null
  const slashIdx = targetRef.value.indexOf('/')
  if (slashIdx === -1) return null
  return {
    kind: targetRef.value.slice(0, slashIdx),
    name: targetRef.value.slice(slashIdx + 1),
    namespace: props.resource.metadata.namespace,
  }
})

const updateMode = computed<string | null>(() => {
  const policy = spec.value?.updatePolicy as Record<string, string> | undefined
  return policy?.updateMode ?? null
})

const containerPolicies = computed<ContainerPolicy[]>(() => {
  const raw = spec.value?.resourcePolicy as Record<string, unknown> | undefined
  const containers = raw?.containerPolicies as Record<string, unknown>[] | undefined
  if (!containers) return []
  return containers.map(c => {
    const minAllowed = c.minAllowed as Record<string, string> | undefined
    const maxAllowed = c.maxAllowed as Record<string, string> | undefined
    return {
      container: (c.containerName as string) ?? '—',
      mode: (c.mode as string) ?? 'Auto',
      minCpu: minAllowed?.cpu ? formatCpuSmart(minAllowed.cpu) : '—',
      maxCpu: maxAllowed?.cpu ? formatCpuSmart(maxAllowed.cpu) : '—',
      minMem: minAllowed?.memory ? formatMemHuman(minAllowed.memory) : '—',
      maxMem: maxAllowed?.memory ? formatMemHuman(maxAllowed.memory) : '—',
    }
  })
})

const recommendations = computed<Recommendation[]>(() => {
  const recs = status.value?.recommendation as Record<string, unknown> | undefined
  const containerRecs = recs?.containerRecommendations as Record<string, unknown>[] | undefined
  if (!containerRecs) return []
  function res(obj: Record<string, string> | undefined, key: 'cpu' | 'memory', fmt: (v: string) => string): string {
    return obj?.[key] ? fmt(obj[key]) : '—'
  }
  return containerRecs.map(c => ({
    container: (c.containerName as string) ?? '—',
    cpuTarget: res(c.target as Record<string, string>, 'cpu', formatCpuSmart),
    cpuLower: res(c.lowerBound as Record<string, string>, 'cpu', formatCpuSmart),
    cpuUpper: res(c.upperBound as Record<string, string>, 'cpu', formatCpuSmart),
    memTarget: res(c.target as Record<string, string>, 'memory', formatMemHuman),
    memLower: res(c.lowerBound as Record<string, string>, 'memory', formatMemHuman),
    memUpper: res(c.upperBound as Record<string, string>, 'memory', formatMemHuman),
  }))
})

const hasContent = computed(() =>
  !!targetRef.value || containerPolicies.value.length > 0 || recommendations.value.length > 0
)
</script>
