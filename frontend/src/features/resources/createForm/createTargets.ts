/**
 * createTargets.ts — what is created where: which kinds can be created by
 * hand at all, the kinds with a form of their own (the six workloads,
 * ConfigMap, Secret, Service, Ingress, NetworkPolicy, PersistentVolumeClaim,
 * StorageClass, HorizontalPodAutoscaler, PodDisruptionBudget, Role,
 * ClusterRole and their bindings, ServiceAccount, Namespace, ResourceQuota,
 * LimitRange) — every other
 * kind gets the generic page, built from its schema — where a workload's pod
 * spec and template are, the create page's address and the pages it leaves
 * for. Kept apart from the form code with no imports of it, so a resource
 * table can route its Create button here without loading a form.
 *
 * The forms serve only the stable versions (apps/v1, batch/v1, v1,
 * networking.k8s.io/v1, storage.k8s.io/v1, autoscaling/v2, policy/v1,
 * rbac.authorization.k8s.io/v1): a cluster that serves a kind under another
 * version gets the generic page.
 */
import type { LocationQueryRaw } from 'vue-router'

/** A path into an object (objectPath.Path, repeated here to keep this module a leaf). */
type Path = readonly (string | number)[]

/** The object's type as discovery names it. */
export interface FormTarget {
  group: string
  version: string
  kind: string
  namespaced: boolean
}

/** A kind to create, with its plural (the access review, the addresses). */
export interface CreateTarget extends FormTarget {
  resource: string
}

/**
 * Built-in kinds whose objects the cluster creates itself — kubelet, controllers,
 * the API server, DRA drivers — by "group/resource": the API takes create for
 * them, a person has no reason to. Endpoints and EndpointSlices are not here:
 * people write them for a Service without a selector.
 */
const CLUSTER_CREATED = new Set([
  '/nodes',
  '/events',
  'events.k8s.io/events',
  'apps/controllerrevisions',
  'coordination.k8s.io/leases',
  'coordination.k8s.io/leasecandidates',
  'storage.k8s.io/csinodes',
  'storage.k8s.io/volumeattachments',
  'networking.k8s.io/ipaddresses',
  'resource.k8s.io/resourceslices',
])

/**
 * Whether people create this kind by hand: the verbs create and get (the page
 * opens the new object), and not a kind the cluster creates itself. The verb
 * get also leaves out the reviews that are only ever created (TokenReview,
 * SubjectAccessReview…) and core bindings. Its price: a kind people do create
 * but cannot get (OpenShift's ProjectRequest) has no Create button; Deploy
 * still creates it.
 */
export function isCreatable(resource: { group: string; name: string; verbs: readonly string[] }): boolean {
  return resource.verbs.includes('create') && resource.verbs.includes('get')
    && !CLUSTER_CREATED.has(`${resource.group}/${resource.name}`)
}

/** The create target of a discovered resource. */
export function createTargetOf(resource: {
  group: string; version: string; kind: string; namespaced: boolean; name: string
}): CreateTarget {
  return {
    group: resource.group, version: resource.version, kind: resource.kind,
    namespaced: resource.namespaced, resource: resource.name,
  }
}

/** apiVersion of a target: "v1" for core, "group/version" otherwise. */
export function apiVersionOf(target: { group: string; version: string }): string {
  return target.group ? `${target.group}/${target.version}` : target.version
}

export type WorkloadKindName = 'Pod' | 'Deployment' | 'StatefulSet' | 'DaemonSet' | 'Job' | 'CronJob'

export interface WorkloadKind {
  name: WorkloadKindName
  group: string
  version: string
  /** The pod spec: containers, volumes, restartPolicy… */
  podSpec: Path
  /** The pod template (metadata + spec); null for a Pod. */
  podTemplate: Path | null
  /** The Job spec (completions, backoffLimit…): a Job's spec, a CronJob's jobTemplate.spec. */
  jobSpec: Path | null
  /** The workload's own spec, when it is not the pod spec (all but Pod). */
  workloadSpec: Path | null
  /** Deployment, StatefulSet, DaemonSet: a label selector matching the template. */
  hasSelector: boolean
  /** The restartPolicy a new object starts with. */
  restartPolicy: 'Always' | 'Never'
  restartPolicies: readonly string[]
}

const TEMPLATE: Path = ['spec', 'template']
const POD_SPEC_IN_TEMPLATE: Path = ['spec', 'template', 'spec']

export const WORKLOAD_KINDS: Record<WorkloadKindName, WorkloadKind> = {
  Pod: {
    name: 'Pod', group: '', version: 'v1', podSpec: ['spec'], podTemplate: null, jobSpec: null, workloadSpec: null,
    hasSelector: false, restartPolicy: 'Always', restartPolicies: ['Always', 'OnFailure', 'Never'],
  },
  Deployment: {
    name: 'Deployment', group: 'apps', version: 'v1', podSpec: POD_SPEC_IN_TEMPLATE, podTemplate: TEMPLATE, jobSpec: null,
    workloadSpec: ['spec'], hasSelector: true, restartPolicy: 'Always', restartPolicies: ['Always'],
  },
  StatefulSet: {
    name: 'StatefulSet', group: 'apps', version: 'v1', podSpec: POD_SPEC_IN_TEMPLATE, podTemplate: TEMPLATE, jobSpec: null,
    workloadSpec: ['spec'], hasSelector: true, restartPolicy: 'Always', restartPolicies: ['Always'],
  },
  DaemonSet: {
    name: 'DaemonSet', group: 'apps', version: 'v1', podSpec: POD_SPEC_IN_TEMPLATE, podTemplate: TEMPLATE, jobSpec: null,
    workloadSpec: ['spec'], hasSelector: true, restartPolicy: 'Always', restartPolicies: ['Always'],
  },
  Job: {
    name: 'Job', group: 'batch', version: 'v1', podSpec: POD_SPEC_IN_TEMPLATE, podTemplate: TEMPLATE, jobSpec: ['spec'],
    workloadSpec: ['spec'], hasSelector: false, restartPolicy: 'Never', restartPolicies: ['Never', 'OnFailure'],
  },
  CronJob: {
    name: 'CronJob', group: 'batch', version: 'v1',
    podSpec: ['spec', 'jobTemplate', 'spec', 'template', 'spec'],
    podTemplate: ['spec', 'jobTemplate', 'spec', 'template'],
    jobSpec: ['spec', 'jobTemplate', 'spec'],
    workloadSpec: ['spec'], hasSelector: false, restartPolicy: 'Never', restartPolicies: ['Never', 'OnFailure'],
  },
}

/** The workload kind a create target is, when the page serves it under this version. */
export function workloadFor(target: { group: string; version: string; kind: string }): WorkloadKind | null {
  const kind = WORKLOAD_KINDS[target.kind as WorkloadKindName]
  if (!kind || kind.group !== target.group || kind.version !== target.version) return null
  return kind
}

/** The kinds with a page of their own, beside the workloads. */
export type PageKindName =
  | 'ConfigMap' | 'Secret' | 'Service' | 'Ingress' | 'NetworkPolicy'
  | 'PersistentVolumeClaim' | 'StorageClass' | 'HorizontalPodAutoscaler' | 'PodDisruptionBudget'
  | 'Role' | 'ClusterRole' | 'RoleBinding' | 'ClusterRoleBinding' | 'ServiceAccount' | 'Namespace' | 'ResourceQuota'
  | 'LimitRange'

/**
 * What a page's kind is about: its data (keys and values), networking,
 * storage, scaling, access (RBAC, identities) or tenancy (namespaces and what
 * bounds them).
 */
export type PageFamily = 'data' | 'network' | 'storage' | 'scaling' | 'access' | 'tenancy'

/** The kind a page creates: a workload with its paths, one of the other page kinds, or any other kind (generic). */
export type PageKind =
  | { family: 'workload'; workload: WorkloadKind }
  | { family: 'generic' }
  | { family: PageFamily; name: PageKindName }

const PAGE_KINDS: Record<PageKindName, { group: string; version: string; family: PageFamily }> = {
  ConfigMap: { group: '', version: 'v1', family: 'data' },
  Secret: { group: '', version: 'v1', family: 'data' },
  Service: { group: '', version: 'v1', family: 'network' },
  Ingress: { group: 'networking.k8s.io', version: 'v1', family: 'network' },
  NetworkPolicy: { group: 'networking.k8s.io', version: 'v1', family: 'network' },
  PersistentVolumeClaim: { group: '', version: 'v1', family: 'storage' },
  StorageClass: { group: 'storage.k8s.io', version: 'v1', family: 'storage' },
  // A cluster serving only autoscaling/v1 gets the generic page.
  HorizontalPodAutoscaler: { group: 'autoscaling', version: 'v2', family: 'scaling' },
  // policy/v1beta1 (gone in 1.25) gets the generic page.
  PodDisruptionBudget: { group: 'policy', version: 'v1', family: 'scaling' },
  Role: { group: 'rbac.authorization.k8s.io', version: 'v1', family: 'access' },
  ClusterRole: { group: 'rbac.authorization.k8s.io', version: 'v1', family: 'access' },
  RoleBinding: { group: 'rbac.authorization.k8s.io', version: 'v1', family: 'access' },
  ClusterRoleBinding: { group: 'rbac.authorization.k8s.io', version: 'v1', family: 'access' },
  ServiceAccount: { group: '', version: 'v1', family: 'access' },
  Namespace: { group: '', version: 'v1', family: 'tenancy' },
  ResourceQuota: { group: '', version: 'v1', family: 'tenancy' },
  LimitRange: { group: '', version: 'v1', family: 'tenancy' },
}

/** The page a create target gets: its own form when one serves it under this version, else the generic page. */
export function pageKindFor(target: { group: string; version: string; kind: string }): PageKind {
  const workload = workloadFor(target)
  if (workload) return { family: 'workload', workload }
  if (!Object.hasOwn(PAGE_KINDS, target.kind)) return { family: 'generic' }
  const page = PAGE_KINDS[target.kind as PageKindName]
  if (page.group !== target.group || page.version !== target.version) return { family: 'generic' }
  return { family: page.family, name: target.kind as PageKindName }
}

/**
 * A kind's key as the resource tables and discovery spell it: "group.plural",
 * the plural alone for core (discoveryStore.buildResourceKey, repeated here to
 * keep this module a leaf). A bare plural resolves to the first group that
 * serves it, so addresses use the key.
 */
export function resourceKeyOf(target: { group: string; resource: string }): string {
  return target.group ? `${target.group}.${target.resource}` : target.resource
}

type Location = { path: string; query?: LocationQueryRaw }

function withNamespace(path: string, namespace: string | null): Location {
  return namespace ? { path, query: { ns: namespace } } : { path }
}

/** The create page of a kind, starting in a namespace when one is given. */
export function createPageLocation(
  clusterId: string, target: { group: string; resource: string }, namespace: string | null,
): Location {
  return withNamespace(`/c/${encodeURIComponent(clusterId)}/create/${encodeURIComponent(resourceKeyOf(target))}`, namespace)
}

/**
 * Where the create page leaves for without a create: a kind's list (by its
 * key, or the address's type when no kind was found) or, with none, the
 * cluster's start page. A namespace goes along as ?ns= — the caller's choice:
 * the one the page was opened with, or the sidebar's — since a page reached
 * without it sets the sidebar to all namespaces.
 */
export function leaveLocation(clusterId: string, resourceType: string | null, namespace: string | null): Location {
  const cluster = `/c/${encodeURIComponent(clusterId)}`
  return withNamespace(resourceType ? `${cluster}/${encodeURIComponent(resourceType)}` : cluster, namespace)
}
