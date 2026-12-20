/**
 * workloadOwnership.ts — which fields of a workload the create page's
 * hand-made sections own, where its "Other fields" are anchored, and where a
 * server error lands. Pure.
 *
 * Every anchor of Other fields (the workload spec, a CronJob's job spec, the
 * pod spec, each container, each container port, each probe and hook of a
 * container that keeps running, each volume's source) has an Owned: what the
 * sections own there. Other fields show the rest; a partly owned object (a
 * StatefulSet's updateStrategy, a securityContext, the chosen HTTP GET of a
 * probe, whose host has no hand field) shows only its other keys. Some fields
 * are owned to hide them, with no section: a regular container's
 * restartPolicy, the probes and hooks of an init container that is not a
 * sidecar (the server refuses them), the handlers competing with a probe's or
 * hook's chosen one (only one may be set), a Job's selector (the server makes
 * it). The pod spec's scheduling fields belong to the Scheduling section.
 *
 * The owned paths are also where the sections draw fields, so a server error
 * finds its field by the longest owned or Other-fields path that covers it
 * (longestCovering, in useCreateDoc), and the tab that shows it. On a tie the
 * later target wins, so the containers list, given a tab of its own after the
 * anchors, overrides its owner's.
 */
import { getAt, toFieldPath } from './objectPath'
import { itemId } from './itemIds'
import { META_FIELDS } from './objectNames'
import { isBlank, missingIn, prefixed, pushTargets } from './fieldPatterns'
import type { DocAnchor, DocTarget } from '../composables/useCreateDoc'
import type { Owned } from './schemaView'
import { RUNNING_ONLY_FIELDS, containersPath, volumesPath, type WorkloadKind } from './workloadKinds'
import { HOOK_HANDLERS, PROBE_HANDLERS, type Handler } from './variants'

/** The header (name, labels), the kind's tab, the pod's tab, or a container's tab by its id. */
export type TabId = 'meta' | 'kind' | 'pod' | `container:${string}`

/** An anchor of Other fields on a workload page (always with what the sections own there). */
export type Anchor = DocAnchor<TabId> & { owned: Owned }

export const JOB_OWNED = {
  completions: true, parallelism: true, backoffLimit: true, activeDeadlineSeconds: true, ttlSecondsAfterFinished: true,
  template: true, selector: true, manualSelector: true,
} as const

/** What the kind's tab owns in the workload spec. */
export function workloadSpecOwned(kind: WorkloadKind): Owned {
  switch (kind.name) {
    case 'Deployment':
      return {
        replicas: true, strategy: true, minReadySeconds: true, progressDeadlineSeconds: true, revisionHistoryLimit: true,
        selector: true, template: true,
      }
    case 'StatefulSet':
      return {
        replicas: true, serviceName: true, podManagementPolicy: true, volumeClaimTemplates: true, selector: true, template: true,
        // maxUnavailable is alpha behind a gate the API server drops it under: Other fields only.
        updateStrategy: { type: true, rollingUpdate: { partition: true } },
      }
    case 'DaemonSet':
      return { updateStrategy: true, minReadySeconds: true, selector: true, template: true }
    case 'Job':
      return JOB_OWNED
    case 'CronJob':
      return {
        schedule: true, timeZone: true, concurrencyPolicy: true, suspend: true, startingDeadlineSeconds: true,
        successfulJobsHistoryLimit: true, failedJobsHistoryLimit: true, jobTemplate: true,
      }
    default:
      return {}
  }
}

/** What the Pod tab's security section owns in the pod's securityContext; the rest is in Other fields. */
export const POD_SECURITY_OWNED: Owned = { runAsUser: true, runAsGroup: true, fsGroup: true, runAsNonRoot: true, seccompProfile: true }

/** What the pod's tab and the container tabs own in the pod spec. */
export const POD_SPEC_OWNED: Owned = {
  containers: true, initContainers: true, volumes: true, restartPolicy: true, serviceAccountName: true,
  imagePullSecrets: true, terminationGracePeriodSeconds: true,
  // Scheduling (the Affinity editors) and the picked node and priority class.
  nodeSelector: true, affinity: true, tolerations: true, nodeName: true, priorityClassName: true,
  securityContext: POD_SECURITY_OWNED,
}

/** What a container's security section owns in its securityContext; the rest (privileged…) is in Other fields. */
export const CONTAINER_SECURITY_OWNED: Owned = {
  runAsNonRoot: true, runAsUser: true, runAsGroup: true, readOnlyRootFilesystem: true, allowPrivilegeEscalation: true,
  capabilities: true, seccompProfile: true,
}

/** The chosen handler's parts with no hand field (host) stay reachable in Other fields. */
const CHOSEN_HANDLER_OWNED: Partial<Record<Handler, Owned>> = {
  httpGet: { path: true, port: true, scheme: true, httpHeaders: true },
  tcpSocket: { port: true },
}

/**
 * What a probe's editor owns, given its handler: every handler but the chosen
 * one — only one may be set, and the editor switches between them — and of
 * the chosen one what it draws. With no handler chosen yet, gRPC (no hand
 * editor) can be added in Other fields; with one chosen, it cannot.
 */
export function probeOwned(handler: Handler | null): Owned {
  const owned: Record<string, Owned> = {
    initialDelaySeconds: true, periodSeconds: true, timeoutSeconds: true, successThreshold: true, failureThreshold: true,
  }
  for (const other of PROBE_HANDLERS) {
    if (other === 'grpc' && (handler === null || handler === 'grpc')) continue
    owned[other] = other === handler ? CHOSEN_HANDLER_OWNED[other] ?? true : true
  }
  return owned
}

/** What a hook's editor owns, given its handler; tcpSocket (deprecated, fails at run time) is never offered. */
/** The handler a probe or hook value holds (variants.handlerOf for a value outside the form). */
export function handlerIn(value: unknown, handlers: readonly Handler[]): Handler | null {
  return typeof value === 'object' && value !== null ? handlers.find(handler => handler in value) ?? null : null
}

export function hookOwned(handler: Handler | null): Owned {
  const owned: Record<string, Owned> = {}
  for (const other of HOOK_HANDLERS) owned[other] = other === handler ? CHOSEN_HANDLER_OWNED[other] ?? true : true
  owned.tcpSocket = true
  return owned
}

export const PROBES = ['livenessProbe', 'readinessProbe', 'startupProbe'] as const
export const HOOKS = ['postStart', 'preStop'] as const

export interface ContainerRole {
  init: boolean
  /** An init container with restartPolicy: Always, on a cluster that runs them. */
  sidecar: boolean
}

/**
 * What a container's tab owns in it. Probes and hooks have Other fields of
 * their own (anchorsOf), so the container's never show them; its lifecycle
 * shows only what is not a hook (stopSignal).
 */
export function containerOwned(role: ContainerRole): Owned {
  const owned: Record<string, Owned> = {
    name: true, image: true, imagePullPolicy: true, command: true, args: true, workingDir: true,
    ports: true, env: true, envFrom: true, volumeMounts: true,
    resources: { limits: true, requests: true },
    securityContext: CONTAINER_SECURITY_OWNED,
    livenessProbe: true, readinessProbe: true, startupProbe: true,
    lifecycle: { postStart: true, preStop: true },
    // Set by the init / sidecar choice, or not allowed: never in Other fields.
    restartPolicy: true, restartPolicyRules: true,
  }
  if (role.init && !role.sidecar) {
    // An init container that runs to completion takes no probes and no hooks.
    for (const field of RUNNING_ONLY_FIELDS) owned[field] = true
  }
  return owned
}

export const PORT_OWNED: Owned = { name: true, containerPort: true, protocol: true }

/** The volume sources with a hand-made editor, and what it owns in each. */
export const VOLUME_SOURCES = {
  configMap: { name: true, items: true, defaultMode: true },
  secret: { secretName: true, items: true, defaultMode: true },
  persistentVolumeClaim: { claimName: true },
  emptyDir: { medium: true, sizeLimit: true },
} as const satisfies Record<string, Owned>

export type VolumeSource = keyof typeof VOLUME_SOURCES | 'other'

/** The source a volume uses: the hand-made one present, else "other". */
export function volumeSourceOf(volume: unknown): VolumeSource {
  if (typeof volume !== 'object' || volume === null) return 'other'
  for (const source of Object.keys(VOLUME_SOURCES) as (keyof typeof VOLUME_SOURCES)[]) {
    if (source in volume) return source
  }
  return 'other'
}

/** An "other source" volume: Other fields of the item, without its name and the hand-made sources. */
export const OTHER_VOLUME_OWNED: Owned = { name: true, configMap: true, secret: true, persistentVolumeClaim: true, emptyDir: true }

function objects(list: unknown): object[] {
  return Array.isArray(list) ? list.filter((item): item is object => typeof item === 'object' && item !== null) : []
}

/** Whether an init container is a sidecar. */
export function isSidecar(container: unknown, sidecarSupported: boolean): boolean {
  return sidecarSupported && typeof container === 'object' && container !== null
    && (container as Record<string, unknown>).restartPolicy === 'Always'
}

/** The tab of a container: by its id, so it follows the container. */
export function containerTab(container: object): TabId {
  return `container:${itemId(container)}`
}

/** Every anchor of Other fields in the object as it is now. */
export function anchorsOf(kind: WorkloadKind, object: Record<string, unknown>, sidecarSupported: boolean): Anchor[] {
  const anchors: Anchor[] = []
  if (kind.workloadSpec && kind.name !== 'Pod') anchors.push({ path: kind.workloadSpec, owned: workloadSpecOwned(kind), tab: 'kind' })
  if (kind.name === 'CronJob' && kind.jobSpec) anchors.push({ path: kind.jobSpec, owned: JOB_OWNED, tab: 'kind' })
  anchors.push({ path: kind.podSpec, owned: POD_SPEC_OWNED, tab: 'pod' })
  for (const init of [false, true]) {
    const list = containersPath(kind, init)
    objects(getAt(object, list)).forEach((container, index) => {
      const at = [...list, index]
      const tab = containerTab(container)
      const runs = !init || isSidecar(container, sidecarSupported)
      anchors.push({ path: at, owned: containerOwned({ init, sidecar: init && runs }), tab })
      const fields = container as Record<string, unknown>
      objects(fields.ports).forEach((_, p) => {
        anchors.push({ path: [...at, 'ports', p], owned: PORT_OWNED, tab })
      })
      if (!runs) return
      for (const probe of PROBES) {
        const value = fields[probe]
        if (value !== undefined) anchors.push({ path: [...at, probe], owned: probeOwned(handlerIn(value, PROBE_HANDLERS)), tab })
      }
      for (const hook of HOOKS) {
        const value = getAt(fields, ['lifecycle', hook])
        if (value !== undefined) anchors.push({ path: [...at, 'lifecycle', hook], owned: hookOwned(handlerIn(value, HOOK_HANDLERS)), tab })
      }
    })
  }
  objects(getAt(object, volumesPath(kind))).forEach((volume, index) => {
    const at = [...volumesPath(kind), index]
    const source = volumeSourceOf(volume)
    if (source === 'other') anchors.push({ path: at, owned: OTHER_VOLUME_OWNED, tab: 'pod' })
    else anchors.push({ path: [...at, source], owned: VOLUME_SOURCES[source], tab: 'pod' })
  })
  return anchors
}

export type ErrorTarget = DocTarget<TabId>

// ─── where the hand-made sections show errors ────────────────────────────────
// Each section's fields, rows and lists, as patterns (fieldPatterns.ts).

const CONTAINER_FIELDS = [
  'name', 'image', 'imagePullPolicy', 'command', 'args', 'workingDir', 'restartPolicy',
  'ports', 'ports.*', 'ports.*.containerPort', 'ports.*.name', 'ports.*.protocol',
  'env', 'env.*', 'env.*.name', 'env.*.value', 'env.*.valueFrom', 'env.*.valueFrom.*', 'env.*.valueFrom.*.name',
  'env.*.valueFrom.*.key', 'env.*.valueFrom.*.optional', 'env.*.valueFrom.fieldRef.fieldPath',
  'env.*.valueFrom.resourceFieldRef.resource', 'env.*.valueFrom.resourceFieldRef.containerName',
  'envFrom', 'envFrom.*', 'envFrom.*.prefix', 'envFrom.*.*', 'envFrom.*.*.name', 'envFrom.*.*.optional',
  // Map keys come in brackets (requests[cpu]): a cause on one lands on its group.
  'resources', 'resources.requests', 'resources.limits',
  'volumeMounts', 'volumeMounts.*', 'volumeMounts.*.name', 'volumeMounts.*.mountPath', 'volumeMounts.*.subPath',
  'volumeMounts.*.readOnly',
  // Not securityContext itself nor lifecycle: an error on one lands on its row
  // in Other fields when it is there, else on the container, naming the field.
  ...prefixed('securityContext', [
    'runAsNonRoot', 'runAsUser', 'runAsGroup', 'readOnlyRootFilesystem', 'allowPrivilegeEscalation',
    'capabilities', 'capabilities.add', 'capabilities.drop', 'seccompProfile', 'seccompProfile.type', 'seccompProfile.localhostProfile',
  ]),
]

/** A probe's or hook's handler fields, as its editor draws them. */
const HANDLER_FIELDS = [
  // A header's own error lands on the list, naming the row ("0.name: …").
  'httpGet', 'httpGet.path', 'httpGet.port', 'httpGet.scheme', 'httpGet.httpHeaders',
  'tcpSocket', 'tcpSocket.port', 'exec', 'exec.command', 'sleep', 'sleep.seconds',
]

const PROBE_FIELDS = [
  '', ...HANDLER_FIELDS,
  'initialDelaySeconds', 'periodSeconds', 'timeoutSeconds', 'successThreshold', 'failureThreshold',
]

const POD_FIELDS = [
  'restartPolicy', 'serviceAccountName', 'terminationGracePeriodSeconds',
  'imagePullSecrets', 'imagePullSecrets.*', 'imagePullSecrets.*.name',
  'volumes', 'volumes.*', 'volumes.*.name', 'volumes.*.configMap.name', 'volumes.*.secret.secretName',
  'volumes.*.persistentVolumeClaim.claimName', 'volumes.*.emptyDir.medium', 'volumes.*.emptyDir.sizeLimit',
  ...['configMap', 'secret'].flatMap(source => prefixed(`volumes.*.${source}`, [
    'items', 'items.*', 'items.*.key', 'items.*.path', 'items.*.mode', 'defaultMode',
  ])),
  // Scheduling: a cause deep in affinity lands on it and names the rest.
  // A toleration's own error lands on the list, naming the row ("0.key: …").
  'nodeSelector', 'affinity', 'tolerations', 'nodeName', 'priorityClassName',
  ...prefixed('securityContext', [
    'runAsUser', 'runAsGroup', 'fsGroup', 'runAsNonRoot', 'seccompProfile', 'seccompProfile.type', 'seccompProfile.localhostProfile',
  ]),
]

const KIND_FIELDS = [
  'spec.replicas', 'spec.serviceName', 'spec.podManagementPolicy', 'spec.minReadySeconds',
  'spec.progressDeadlineSeconds', 'spec.revisionHistoryLimit',
  'spec.strategy', 'spec.strategy.type', 'spec.strategy.rollingUpdate', 'spec.strategy.rollingUpdate.maxSurge',
  'spec.strategy.rollingUpdate.maxUnavailable',
  'spec.updateStrategy', 'spec.updateStrategy.type', 'spec.updateStrategy.rollingUpdate',
  'spec.updateStrategy.rollingUpdate.maxSurge', 'spec.updateStrategy.rollingUpdate.maxUnavailable',
  'spec.updateStrategy.rollingUpdate.partition',
  'spec.selector', 'spec.selector.matchLabels',
  'spec.volumeClaimTemplates', 'spec.volumeClaimTemplates.*', 'spec.volumeClaimTemplates.*.metadata.name',
  'spec.volumeClaimTemplates.*.spec.storageClassName', 'spec.volumeClaimTemplates.*.spec.resources.requests.storage',
  'spec.volumeClaimTemplates.*.spec.accessModes',
  'spec.schedule', 'spec.timeZone', 'spec.concurrencyPolicy', 'spec.suspend', 'spec.startingDeadlineSeconds',
  'spec.successfulJobsHistoryLimit', 'spec.failedJobsHistoryLimit',
  'spec.jobTemplate.metadata', 'spec.jobTemplate.metadata.labels', 'spec.jobTemplate.metadata.annotations',
]

const JOB_FIELDS = ['completions', 'parallelism', 'backoffLimit', 'activeDeadlineSeconds', 'ttlSecondsAfterFinished']

const TEMPLATE_FIELDS = ['metadata', 'metadata.labels', 'metadata.annotations']

// ─── required hand-made fields ───────────────────────────────────────────────
// "guard|field" patterns (fieldPatterns.ts). The page checks them before any
// call: the server does not check a StatefulSet's templates at create, and a
// half-filled row would otherwise only fail later or be dropped.

const CONTAINER_REQUIRED = [
  '|name', '|image',
  'ports.*|containerPort',
  'env.*|name',
  'env.*.valueFrom.configMapKeyRef|name', 'env.*.valueFrom.configMapKeyRef|key',
  'env.*.valueFrom.secretKeyRef|name', 'env.*.valueFrom.secretKeyRef|key',
  'env.*.valueFrom.fieldRef|fieldPath', 'env.*.valueFrom.resourceFieldRef|resource',
  'envFrom.*.configMapRef|name', 'envFrom.*.secretRef|name',
  'volumeMounts.*|name', 'volumeMounts.*|mountPath',
  'securityContext.seccompProfile|type',
  ...[...PROBES, ...HOOKS.map(hook => `lifecycle.${hook}`)].flatMap(at => [
    `${at}.httpGet|port`, `${at}.tcpSocket|port`, `${at}.exec|command`, `${at}.sleep|seconds`,
  ]),
]

const POD_REQUIRED = [
  'imagePullSecrets.*|name', 'volumes.*|name',
  'volumes.*.configMap|name', 'volumes.*.secret|secretName', 'volumes.*.persistentVolumeClaim|claimName',
  'volumes.*.configMap.items.*|key', 'volumes.*.configMap.items.*|path',
  'volumes.*.secret.items.*|key', 'volumes.*.secret.items.*|path',
  'securityContext.seccompProfile|type',
]

const KIND_REQUIRED = ['spec.volumeClaimTemplates.*|metadata.name', 'spec.volumeClaimTemplates.*|spec.resources.requests.storage']

/** The required hand-made fields left empty, as field paths. */
export function missingRequired(kind: WorkloadKind, object: Record<string, unknown>): string[] {
  const out: string[] = []
  for (const init of [false, true]) {
    const list = containersPath(kind, init)
    objects(getAt(object, list)).forEach((_, index) => missingIn(object, [...list, index], CONTAINER_REQUIRED, out))
  }
  missingIn(object, kind.podSpec, POD_REQUIRED, out)
  if (kind.name === 'StatefulSet') missingIn(object, [], KIND_REQUIRED, out)
  // A Localhost seccomp profile names its file.
  const contexts = [[...kind.podSpec, 'securityContext']]
  for (const init of [false, true]) {
    const list = containersPath(kind, init)
    objects(getAt(object, list)).forEach((_, index) => contexts.push([...list, index, 'securityContext']))
  }
  for (const context of contexts) {
    const profile = [...context, 'seccompProfile']
    if (getAt(object, [...profile, 'type']) === 'Localhost' && isBlank(getAt(object, [...profile, 'localhostProfile']))) {
      out.push(toFieldPath([...profile, 'localhostProfile']))
    }
  }
  return out
}

/**
 * Probes and hooks that were added but have no handler yet, with what to say:
 * without one the server refuses them (a probe) or they would be dropped as
 * empty (a hook).
 */
export function handlerless(kind: WorkloadKind, object: Record<string, unknown>): Record<string, string> {
  const out: Record<string, string> = {}
  for (const init of [false, true]) {
    const list = containersPath(kind, init)
    objects(getAt(object, list)).forEach((_, index) => {
      const at = [...list, index]
      for (const probe of PROBES) {
        const value = getAt(object, [...at, probe])
        if (isObject(value) && !PROBE_HANDLERS.some(h => h in value)) out[toFieldPath([...at, probe])] = 'Choose how to check'
      }
      for (const hook of HOOKS) {
        const value = getAt(object, [...at, 'lifecycle', hook])
        if (isObject(value) && !HOOK_HANDLERS.some(h => h in value)) out[toFieldPath([...at, 'lifecycle', hook])] = 'Choose what to run'
      }
    })
  }
  return out
}

function isObject(value: unknown): value is object {
  return typeof value === 'object' && value !== null
}

const push = pushTargets<TabId>

/**
 * Where a server error can land on the page apart from Other fields: every
 * field, row and list the hand-made sections draw, and the anchors of Other
 * fields themselves (an error on a field not on screen lands on its anchor).
 */
export function handTargets(kind: WorkloadKind, object: Record<string, unknown>, sidecarSupported: boolean): ErrorTarget[] {
  const out: ErrorTarget[] = []
  push(out, object, [], META_FIELDS, 'meta')
  for (const anchor of anchorsOf(kind, object, sidecarSupported)) out.push({ path: toFieldPath(anchor.path), tab: anchor.tab })
  if (kind.name !== 'Pod') push(out, object, [], KIND_FIELDS, 'kind')
  if (kind.podTemplate) push(out, object, kind.podTemplate, TEMPLATE_FIELDS, 'kind')
  if (kind.jobSpec) push(out, object, kind.jobSpec, JOB_FIELDS, 'kind')
  push(out, object, kind.podSpec, POD_FIELDS, 'pod')
  for (const init of [false, true]) {
    const list = containersPath(kind, init)
    const containers = objects(getAt(object, list))
    containers.forEach((container, index) => {
      const at = [...list, index]
      const tab = containerTab(container)
      push(out, object, at, CONTAINER_FIELDS, tab)
      for (const probe of PROBES) push(out, object, [...at, probe], PROBE_FIELDS, tab)
      for (const hook of HOOKS) push(out, object, [...at, 'lifecycle', hook], ['', ...HANDLER_FIELDS], tab)
    })
    // A "Required value" on the list itself shows on its first container's tab.
    if (containers[0]) out.push({ path: toFieldPath(list), tab: containerTab(containers[0]) })
  }
  return out
}
