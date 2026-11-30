/**
 * parseContainerStatus.ts — Pure parsing utilities for Kubernetes Pod container statuses.
 *
 * Extracted from the former useDetailPodContainers.ts. No Vue dependency.
 * Used by useResourceDetailLive (live composable) for container status parsing.
 *
 * Public API:
 *   - parseAllContainerStatuses(obj) → ContainerStatusEntry[]
 *   - All types re-exported for backward compatibility
 */
import { parseRawEnvVar, type RawEnvVar } from '@/lib/k8sResourceParsers'
import { resolveVolumeTypeName } from '@/utils/parseVolumeUtils'

// =============================================================================
// Types
// =============================================================================

export type ContainerKind = 'init' | 'regular' | 'ephemeral' | 'sidecar'

export interface ContainerPort {
  containerPort: number
  protocol: string   // 'TCP' | 'UDP' | 'SCTP'
  name?: string
}

export interface VolumeMount {
  name: string
  mountPath: string
  readOnly?: boolean
  subPath?: string
  volumeType?: string   // e.g. 'configMap', 'secret', 'pvc', 'emptyDir', ...
}

/** Re-export RawEnvVar as ContainerEnvVar for backward compatibility */
export type ContainerEnvVar = RawEnvVar

export interface ContainerEnvFromSource {
  type: 'ConfigMap' | 'Secret'
  name: string
  prefix?: string
  // TODO: resolve actual keys from ConfigMap/Secret via API call for popover display
}

export interface ContainerEnvInfo {
  envVars: ContainerEnvVar[]             // parsed inline env vars
  envFrom: ContainerEnvFromSource[]      // envFrom references
}

export interface ContainerResources {
  cpuRequest?: string   // e.g. "100m", "0.5"
  cpuLimit?: string
  memRequest?: string   // e.g. "128Mi", "1Gi"
  memLimit?: string
}

/** Structured probe configuration parsed from spec container. */
export type ProbeHandlerType = 'httpGet' | 'tcpSocket' | 'exec' | 'grpc'

export interface ProbeInfo {
  type: ProbeHandlerType
  /** Human-readable target: ":8080/health", ":5432", "cmd", ":50051/svc" */
  target: string
  initialDelaySeconds?: number
  periodSeconds?: number
  timeoutSeconds?: number
  successThreshold?: number
  failureThreshold?: number
}

export interface ContainerProbes {
  liveness?: ProbeInfo
  readiness?: ProbeInfo
  startup?: ProbeInfo
}

export interface ContainerLastState {
  state: 'running' | 'waiting' | 'terminated'
  reason?: string
  exitCode?: number
  signal?: number        // e.g. 9 (SIGKILL), 15 (SIGTERM)
  finishedAt?: string
}

export interface ContainerStatusEntry {
  name: string
  image: string            // As the spec names it
  kind: ContainerKind
  state: 'running' | 'waiting' | 'terminated' | 'unknown'
  stateDetail?: string    // waiting.reason or terminated.reason
  ready: boolean
  restartCount: number
  startedAt?: string      // running.startedAt
  // --- new fields ---
  exitCode?: number
  signal?: number          // terminated.signal (SIGKILL=9, etc.)
  finishedAt?: string
  message?: string
  lastState?: ContainerLastState
  ports?: ContainerPort[]
  resources?: ContainerResources
  envInfo?: ContainerEnvInfo
  volumeMounts?: VolumeMount[]
  // Spec-level config (parsed from spec container)
  imagePullPolicy?: string  // 'Always' | 'IfNotPresent' | 'Never'
  probes?: ContainerProbes
  // Live usage metrics (from METRICS_UPDATE events)
  cpuUsage?: string      // e.g. "50m"
  memoryUsage?: string   // e.g. "64Mi"
}

// =============================================================================
// Internal types (not exported — used by parseContainerState and mapContainerStatus)
// =============================================================================

/** K8s ContainerState → { state, stateDetail, startedAt, exitCode, signal, finishedAt, message } */
interface ParsedState {
  state: ContainerStatusEntry['state']
  stateDetail?: string
  startedAt?: string
  exitCode?: number
  signal?: number
  finishedAt?: string
  message?: string
}

// =============================================================================
// Private helpers
// =============================================================================

function parseContainerState(cs: Record<string, unknown>): ParsedState {
  const stateObj = cs.state as Record<string, unknown> | undefined
  if (!stateObj) return { state: 'unknown' }

  if (stateObj.running) {
    const running = stateObj.running as Record<string, unknown>
    return { state: 'running', startedAt: running.startedAt as string | undefined }
  }
  if (stateObj.waiting) {
    const waiting = stateObj.waiting as Record<string, unknown>
    return {
      state: 'waiting',
      stateDetail: waiting.reason as string | undefined,
      message: waiting.message as string | undefined,
    }
  }
  if (stateObj.terminated) {
    const terminated = stateObj.terminated as Record<string, unknown>
    return {
      state: 'terminated',
      stateDetail: terminated.reason as string | undefined,
      exitCode: terminated.exitCode as number | undefined,
      signal: terminated.signal as number | undefined,
      finishedAt: terminated.finishedAt as string | undefined,
      message: terminated.message as string | undefined,
    }
  }
  return { state: 'unknown' }
}

/** Parse cs.lastState into ContainerLastState */
function parseLastState(cs: Record<string, unknown>): ContainerLastState | undefined {
  const lastStateObj = cs.lastState as Record<string, unknown> | undefined
  if (!lastStateObj) return undefined

  if (lastStateObj.running) {
    return { state: 'running' }
  }
  if (lastStateObj.waiting) {
    const w = lastStateObj.waiting as Record<string, unknown>
    return { state: 'waiting', reason: w.reason as string | undefined }
  }
  if (lastStateObj.terminated) {
    const t = lastStateObj.terminated as Record<string, unknown>
    return {
      state: 'terminated',
      reason: t.reason as string | undefined,
      exitCode: t.exitCode as number | undefined,
      signal: t.signal as number | undefined,
      finishedAt: t.finishedAt as string | undefined,
    }
  }
  return undefined
}

/** Parse a single K8s probe object into ProbeInfo. */
function parseProbe(probe: Record<string, unknown> | undefined): ProbeInfo | undefined {
  if (!probe) return undefined

  let type: ProbeHandlerType
  let target: string

  if (probe.httpGet) {
    type = 'httpGet'
    const h = probe.httpGet as Record<string, unknown>
    const port = h.port ?? ''
    const path = (h.path as string) ?? '/'
    target = `:${port}${path}`
  } else if (probe.tcpSocket) {
    type = 'tcpSocket'
    const t = probe.tcpSocket as Record<string, unknown>
    target = `:${t.port ?? ''}`
  } else if (probe.exec) {
    type = 'exec'
    const e = probe.exec as Record<string, unknown>
    const cmd = Array.isArray(e.command) ? (e.command as string[]).join(' ') : ''
    target = cmd || 'cmd'
  } else if (probe.grpc) {
    type = 'grpc'
    const g = probe.grpc as Record<string, unknown>
    const port = g.port ?? ''
    const svc = g.service ? `/${g.service}` : ''
    target = `:${port}${svc}`
  } else {
    return undefined
  }

  return {
    type,
    target,
    initialDelaySeconds: probe.initialDelaySeconds as number | undefined,
    periodSeconds: probe.periodSeconds as number | undefined,
    timeoutSeconds: probe.timeoutSeconds as number | undefined,
    successThreshold: probe.successThreshold as number | undefined,
    failureThreshold: probe.failureThreshold as number | undefined,
  }
}

/** Parse all three probe types from a spec container. Exported for reuse in TemplateContainersSection. */
export function parseProbes(specContainer: Record<string, unknown>): ContainerProbes | undefined {
  const liveness = parseProbe(specContainer.livenessProbe as Record<string, unknown> | undefined)
  const readiness = parseProbe(specContainer.readinessProbe as Record<string, unknown> | undefined)
  const startup = parseProbe(specContainer.startupProbe as Record<string, unknown> | undefined)

  if (!liveness && !readiness && !startup) return undefined
  return { liveness, readiness, startup }
}

/** Parse a spec container object to extract ports, resources, env info, and volume mounts. */
function parseContainerSpec(
  specContainer: Record<string, unknown>,
  specVolumes?: Record<string, unknown>[],
): { ports: ContainerPort[]; resources: ContainerResources | undefined; envInfo: ContainerEnvInfo | undefined; volumeMounts: VolumeMount[]; imagePullPolicy?: string; probes?: ContainerProbes } {
  const rawPorts = specContainer.ports
  const ports: ContainerPort[] = Array.isArray(rawPorts)
    ? (rawPorts as Record<string, unknown>[]).map(p => ({
        containerPort: (p.containerPort as number) ?? 0,
        protocol: (p.protocol as string) ?? 'TCP',
        name: p.name as string | undefined,
      }))
    : []

  const res = specContainer.resources as Record<string, unknown> | undefined
  const requests = res?.requests as Record<string, string> | undefined
  const limits = res?.limits as Record<string, string> | undefined

  const cpuRequest = requests?.cpu
  const cpuLimit = limits?.cpu
  const memRequest = requests?.memory
  const memLimit = limits?.memory

  // Best-Effort QoS: no requests AND no limits → resources undefined
  const hasAnyResource = cpuRequest || cpuLimit || memRequest || memLimit
  const resources: ContainerResources | undefined = hasAnyResource
    ? { cpuRequest, cpuLimit, memRequest, memLimit }
    : undefined

  // Env: parse inline env vars + envFrom references
  const rawEnv = specContainer.env
  const envVars: ContainerEnvVar[] = Array.isArray(rawEnv)
    ? (rawEnv as Record<string, unknown>[]).map(parseRawEnvVar)
    : []

  const rawEnvFrom = specContainer.envFrom
  const envFrom: ContainerEnvFromSource[] = Array.isArray(rawEnvFrom)
    ? (rawEnvFrom as Record<string, unknown>[]).flatMap((ef): ContainerEnvFromSource[] => {
        if (ef.configMapRef) {
          const cmRef = ef.configMapRef as Record<string, unknown>
          return [{ type: 'ConfigMap' as const, name: (cmRef.name as string) ?? '', prefix: ef.prefix as string | undefined }]
        }
        if (ef.secretRef) {
          const sRef = ef.secretRef as Record<string, unknown>
          return [{ type: 'Secret' as const, name: (sRef.name as string) ?? '', prefix: ef.prefix as string | undefined }]
        }
        return []
      })
    : []

  const envInfo: ContainerEnvInfo | undefined = (envVars.length > 0 || envFrom.length > 0)
    ? { envVars, envFrom }
    : undefined

  // Build name -> type lookup from pod-level spec.volumes
  const volumeTypeByName = new Map<string, string>()
  if (specVolumes) {
    for (const v of specVolumes) {
      const vname = v.name as string | undefined
      if (!vname) continue
      volumeTypeByName.set(vname, resolveVolumeTypeName(v))
    }
  }

  const rawMounts = specContainer.volumeMounts
  const volumeMounts: VolumeMount[] = Array.isArray(rawMounts)
    ? (rawMounts as Record<string, unknown>[]).map(m => ({
        name: (m.name as string) ?? '',
        mountPath: (m.mountPath as string) ?? '',
        readOnly: m.readOnly as boolean | undefined,
        subPath: m.subPath as string | undefined,
        volumeType: volumeTypeByName.get((m.name as string) ?? '') ?? undefined,
      }))
    : []

  // imagePullPolicy
  const imagePullPolicy = specContainer.imagePullPolicy as string | undefined

  // Probes
  const probes = parseProbes(specContainer)

  return { ports, resources, envInfo, volumeMounts, imagePullPolicy, probes }
}

/** Parse a single K8s containerStatus object -> ContainerStatusEntry */
function mapContainerStatus(
  cs: Record<string, unknown>,
  kind: ContainerKind,
  specContainer?: Record<string, unknown>,
  specVolumes?: Record<string, unknown>[],
): ContainerStatusEntry {
  const parsed = parseContainerState(cs)
  const specData = specContainer ? parseContainerSpec(specContainer, specVolumes) : undefined

  return {
    name: (cs.name as string) ?? '',
    // The spec first: the status may name the image by a bare sha256:….
    image: (specContainer?.image as string) || (cs.image as string) || '',
    kind,
    state: parsed.state,
    stateDetail: parsed.stateDetail,
    ready: (cs.ready as boolean) ?? false,
    restartCount: (cs.restartCount as number) ?? 0,
    startedAt: parsed.startedAt,
    exitCode: parsed.exitCode,
    signal: parsed.signal,
    finishedAt: parsed.finishedAt,
    message: parsed.message,
    lastState: parseLastState(cs),
    ports: specData?.ports.length ? specData.ports : undefined,
    resources: specData?.resources,
    envInfo: specData?.envInfo,
    volumeMounts: specData?.volumeMounts.length ? specData.volumeMounts : undefined,
    imagePullPolicy: specData?.imagePullPolicy,
    probes: specData?.probes,
  }
}

/**
 * Synthesize ContainerStatusEntry[] from spec containers when status
 * arrays are empty (e.g. Pending pod before scheduling).
 * Reuses mapContainerStatus with minimal synthetic status objects to
 * avoid duplicating entry-construction logic.
 */
function synthesizeFromSpec(
  spec: Record<string, unknown>,
  specVolumes?: Record<string, unknown>[],
): ContainerStatusEntry[] {
  const result: ContainerStatusEntry[] = []

  // Helper: create minimal synthetic status for mapContainerStatus
  const makeSyntheticStatus = (sc: Record<string, unknown>): Record<string, unknown> => ({
    name: (sc.name as string) ?? '',
    image: (sc.image as string) ?? '',
    ready: false,
    restartCount: 0,
    state: { waiting: {} },
  })

  // Init containers
  const initContainers = spec.initContainers
  if (Array.isArray(initContainers)) {
    for (const sc of initContainers as Record<string, unknown>[]) {
      const isSidecar = (sc.restartPolicy as string | undefined) === 'Always'
      result.push(mapContainerStatus(makeSyntheticStatus(sc), isSidecar ? 'sidecar' : 'init', sc, specVolumes))
    }
  }

  // Regular containers
  const containers = spec.containers
  if (Array.isArray(containers)) {
    for (const sc of containers as Record<string, unknown>[]) {
      result.push(mapContainerStatus(makeSyntheticStatus(sc), 'regular', sc, specVolumes))
    }
  }

  // Ephemeral containers
  const ephemeralContainers = spec.ephemeralContainers
  if (Array.isArray(ephemeralContainers)) {
    for (const sc of ephemeralContainers as Record<string, unknown>[]) {
      result.push(mapContainerStatus(makeSyntheticStatus(sc), 'ephemeral', sc, specVolumes))
    }
  }

  return result
}

// =============================================================================
// Public API
// =============================================================================

/**
 * Extract all container statuses from pod.status, grouped: init → regular → ephemeral.
 * Correlates with pod.spec containers by name to populate ports, resources, env.
 *
 * @param obj - Raw K8s Pod object (from watchResources event.object)
 */
export function parseAllContainerStatuses(obj: Record<string, unknown>): ContainerStatusEntry[] {
  const status = obj.status as Record<string, unknown> | undefined
  const spec = obj.spec as Record<string, unknown> | undefined
  if (!status) return []

  // Build name → spec container lookup across all three spec arrays
  const specByName = new Map<string, Record<string, unknown>>()
  if (spec) {
    for (const key of ['containers', 'initContainers', 'ephemeralContainers'] as const) {
      const arr = spec[key]
      if (Array.isArray(arr)) {
        for (const sc of arr as Record<string, unknown>[]) {
          if (sc.name) specByName.set(sc.name as string, sc)
        }
      }
    }
  }

  // Extract pod-level spec.volumes for mount type correlation
  const specVolumes = spec && Array.isArray(spec.volumes)
    ? (spec.volumes as Record<string, unknown>[])
    : undefined

  const rawInit = status.initContainerStatuses
  const rawRegular = status.containerStatuses
  const rawEphemeral = status.ephemeralContainerStatuses

  const initArr = Array.isArray(rawInit) ? (rawInit as Record<string, unknown>[]) : []
  const regularArr = Array.isArray(rawRegular) ? (rawRegular as Record<string, unknown>[]) : []
  const ephemeralArr = Array.isArray(rawEphemeral) ? (rawEphemeral as Record<string, unknown>[]) : []

  // Fallback: if ALL status arrays are empty, synthesize from spec
  if (initArr.length === 0 && regularArr.length === 0 && ephemeralArr.length === 0 && spec) {
    return synthesizeFromSpec(spec as Record<string, unknown>, specVolumes)
  }

  return [
    ...initArr.map(cs => {
      const name = cs.name as string
      const specContainer = specByName.get(name)
      // K8s 1.28+ sidecar: init container with restartPolicy: Always
      const isSidecar = specContainer
        ? (specContainer.restartPolicy as string | undefined) === 'Always'
        : false
      return mapContainerStatus(cs, isSidecar ? 'sidecar' : 'init', specContainer, specVolumes)
    }),
    ...regularArr.map(cs => mapContainerStatus(cs, 'regular', specByName.get(cs.name as string), specVolumes)),
    ...ephemeralArr.map(cs => mapContainerStatus(cs, 'ephemeral', specByName.get(cs.name as string), specVolumes)),
  ]
}
