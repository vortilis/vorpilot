<template>
  <!--
    TemplateContainersSection — Pod template container placeholders for workloads.
    Reusable: Deployment, StatefulSet, DaemonSet, ReplicaSet, Job, CronJob.
    envSource determines path to containers in spec.
    NOTE: envSource 'pod' is NOT supported — Pod uses live ContainerCardsSection.
  -->
  <fieldset v-if="allContainers.length > 0" class="section-card">
    <legend class="section-title">Containers (Pod Template)</legend>

    <div class="containers-grid">
      <TemplateContainerCard
        v-for="c in allContainers"
        :key="c.name"
        :container="c"
        :cluster-id="clusterId"
        :namespace="namespace"
      />
    </div>
  </fieldset>
</template>

<script setup lang="ts">
/**
 * TemplateContainersSection — Placeholder grid for pod template containers.
 *
 * Reads container names + images from pod template spec based on envSource:
 * - 'podTemplate' → spec.template.spec
 * - 'cronJobTemplate' → spec.jobTemplate.spec.template.spec
 *
 * Parses all three container arrays (init, regular, ephemeral).
 * Reusable across all workload types with pod templates.
 *
 * NOTE: envSource 'pod' is intentionally unsupported — Pod uses live
 * ContainerCardsSection for real-time container status.
 */
import { computed } from 'vue'
import type { ParsedResource } from '@/composables/useResourceDetail'
import { parseRawEnvVar } from '@/lib/k8sResourceParsers'
import { parseProbes } from '@/utils/parseContainerStatus'
import type {
  ContainerKind,
  ContainerPort,
  ContainerResources,
  ContainerEnvFromSource,
  ContainerEnvVar,
  VolumeMount,
  ContainerProbes,
} from '@/utils/parseContainerStatus'
import { resolveVolumeTypeName } from '@/utils/parseVolumeUtils'
import TemplateContainerCard from './TemplateContainerCard.vue'

// Re-export shared types under Template* aliases for backward compatibility
// (TemplateContainerCard.vue imports TemplateContainer + TemplateContainerEnvFrom)
export type TemplateContainerPort = ContainerPort
export type TemplateContainerResources = ContainerResources
export type TemplateContainerEnvFrom = ContainerEnvFromSource
export type TemplateContainerEnvVar = ContainerEnvVar
export type TemplateContainerVolumeMount = VolumeMount

export interface TemplateContainer {
  name: string
  image: string
  kind: ContainerKind
  ports?: ContainerPort[]
  resources?: ContainerResources
  volumeMounts?: VolumeMount[]
  envVars: ContainerEnvVar[]
  envFrom: ContainerEnvFromSource[]
  imagePullPolicy?: string
  probes?: ContainerProbes
}

const props = defineProps<{
  resource: ParsedResource
  envSource: string
  clusterId: string
  namespace?: string
}>()

/** Resolve pod template spec based on envSource */
const templateSpec = computed((): Record<string, unknown> | undefined => {
  const spec = props.resource.spec as Record<string, unknown> | undefined
  if (!spec) return undefined

  if (props.envSource === 'podTemplate') {
    const template = spec.template as Record<string, unknown> | undefined
    return template?.spec as Record<string, unknown> | undefined
  }
  if (props.envSource === 'cronJobTemplate') {
    const jobTemplate = spec.jobTemplate as Record<string, unknown> | undefined
    const jobSpec = jobTemplate?.spec as Record<string, unknown> | undefined
    const template = jobSpec?.template as Record<string, unknown> | undefined
    return template?.spec as Record<string, unknown> | undefined
  }
  return undefined
})

/** Parse container array from template spec */
function parseContainerArray(
  arr: unknown,
  kind: ContainerKind,
  specVolumes?: Record<string, unknown>[],
): TemplateContainer[] {
  if (!Array.isArray(arr)) return []

  // Build name -> type lookup from pod-level spec.volumes
  const volumeTypeByName = new Map<string, string>()
  if (specVolumes) {
    for (const v of specVolumes) {
      const vname = v.name as string | undefined
      if (vname) volumeTypeByName.set(vname, resolveVolumeTypeName(v))
    }
  }

  return (arr as Record<string, unknown>[]).map(c => {
    // Ports
    const rawPorts = c.ports
    const ports: ContainerPort[] | undefined = Array.isArray(rawPorts)
      ? (rawPorts as Record<string, unknown>[]).map(p => ({
          containerPort: (p.containerPort as number) ?? 0,
          protocol: (p.protocol as string) ?? 'TCP',
          name: p.name as string | undefined,
        }))
      : undefined

    // Resources
    const res = c.resources as Record<string, unknown> | undefined
    const requests = res?.requests as Record<string, string> | undefined
    const limits = res?.limits as Record<string, string> | undefined
    const hasAny = requests?.cpu || requests?.memory || limits?.cpu || limits?.memory
    const resources: ContainerResources | undefined = hasAny
      ? { cpuRequest: requests?.cpu, cpuLimit: limits?.cpu, memRequest: requests?.memory, memLimit: limits?.memory }
      : undefined

    // Volume mounts (with type correlation from specVolumes)
    const rawMounts = c.volumeMounts
    const volumeMounts: VolumeMount[] | undefined = Array.isArray(rawMounts)
      ? (rawMounts as Record<string, unknown>[]).map(m => ({
          name: (m.name as string) ?? '',
          mountPath: (m.mountPath as string) ?? '',
          readOnly: m.readOnly as boolean | undefined,
          subPath: m.subPath as string | undefined,
          volumeType: volumeTypeByName.get((m.name as string) ?? '') ?? undefined,
        }))
      : undefined

    // Env vars (shared parser from k8sResourceParsers)
    const rawEnv = c.env
    const envVars: ContainerEnvVar[] = Array.isArray(rawEnv)
      ? (rawEnv as Record<string, unknown>[]).map(parseRawEnvVar)
      : []

    // EnvFrom
    const rawEnvFrom = c.envFrom
    const envFrom: ContainerEnvFromSource[] = Array.isArray(rawEnvFrom)
      ? (rawEnvFrom as Record<string, unknown>[]).flatMap((ef): ContainerEnvFromSource[] => {
          if (ef.configMapRef) {
            const ref = ef.configMapRef as Record<string, unknown>
            return [{ type: 'ConfigMap', name: (ref.name as string) ?? '', prefix: ef.prefix as string | undefined }]
          }
          if (ef.secretRef) {
            const ref = ef.secretRef as Record<string, unknown>
            return [{ type: 'Secret', name: (ref.name as string) ?? '', prefix: ef.prefix as string | undefined }]
          }
          return []
        })
      : []

    return {
      name: (c.name as string) ?? '',
      image: (c.image as string) ?? '',
      // K8s 1.28+ sidecar: init container with restartPolicy: Always
      kind: kind === 'init' && (c.restartPolicy as string | undefined) === 'Always'
        ? 'sidecar'
        : kind,
      ports: ports?.length ? ports : undefined,
      resources,
      volumeMounts: volumeMounts?.length ? volumeMounts : undefined,
      envVars,
      envFrom,
      imagePullPolicy: c.imagePullPolicy as string | undefined,
      probes: parseProbes(c),
    }
  })
}

const allContainers = computed((): TemplateContainer[] => {
  const ts = templateSpec.value
  if (!ts) return []
  const specVolumes = Array.isArray(ts.volumes) ? (ts.volumes as Record<string, unknown>[]) : undefined
  return [
    ...parseContainerArray(ts.initContainers, 'init', specVolumes),
    ...parseContainerArray(ts.containers, 'regular', specVolumes),
    ...parseContainerArray(ts.ephemeralContainers, 'ephemeral', specVolumes),
  ]
})

</script>

<style scoped>
/* .section-card, .section-title — globals.css @layer components */

.containers-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(320px, 1fr));
  gap: 0.5rem;
}

</style>
