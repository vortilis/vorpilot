/**
 * usePickerList.ts — the names of one kind of object a create form offers to
 * pick (a ConfigMap, a PVC, a ServiceAccount…), read once when the picker is
 * first opened (useOneTimeList: no subscription, the cap, late answers). A
 * namespace change (for a namespaced kind) or an identity change drops it,
 * and the next opening reads again.
 *
 * Each page is reduced to names (and a short mark, spec.note: the default
 * IngressClass or StorageClass, a clone's source not bound, a volume's claim, a
 * ReplicaSet's owner, an autoscaler's target) at once and the page dropped: nothing else of
 * an object — a Secret's data, a ConfigMap's body, managedFields — is kept.
 * ConfigMaps and Secrets come in small pages (one answer of a Wails call is at
 * most 4 MiB, and one ConfigMap may hold 1 MiB), others in larger ones; at
 * most MAX_NAMES are kept, and a longer list says so. A refusal or another
 * failure leaves typing the name by hand, with a plain hint (never the raw
 * error). A late answer — the form closed, the namespace changed — is
 * dropped; on gRPC-Web the call is also aborted.
 */
import { computed, type Ref } from 'vue'
import { useOneTimeList, type ListStatus } from './useOneTimeList'

export const MAX_NAMES = 200

export interface PickerSpec {
  /** Plural resource name: configmaps, secrets, persistentvolumeclaims… */
  resourceType: string
  namespaced: boolean
  /** One selector, or several read one after another (field selectors have no OR). */
  fieldSelector?: string | readonly string[]
  /** Items per call; small for kinds whose objects can be large. */
  pageSize: number
  /** Order of an item in the list (lower first), before the name: headless Services first, idle ReplicaSets last. */
  rank?: (item: Record<string, unknown>) => number
  /** A short mark shown with the name ("default" for the cluster's default IngressClass). */
  note?: (item: Record<string, unknown>) => string | undefined
}

export type PickerStatus = ListStatus

/** The hint under a picker whose list could not be read. */
export function pickerProblem(status: PickerStatus): string {
  if (status === 'denied') return "You don't have permission to list these; type the name."
  if (status === 'failed') return 'The list could not be read; type the name.'
  return ''
}

export const PICKERS = {
  configMaps: { resourceType: 'configmaps', namespaced: true, pageSize: 25 },
  // Helm keeps every release revision in a Secret: never a pick, and large.
  secrets: { resourceType: 'secrets', namespaced: true, pageSize: 25, fieldSelector: 'type!=helm.sh/release.v1' },
  pvcs: { resourceType: 'persistentvolumeclaims', namespaced: true, pageSize: 200 },
  // The source of a clone: one not bound yet is marked (it cannot be cloned until it is).
  cloneSources: { resourceType: 'persistentvolumeclaims', namespaced: true, pageSize: 200, note: item => unlessPhase(item, 'Bound') },
  serviceAccounts: { resourceType: 'serviceaccounts', namespaced: true, pageSize: 200 },
  // A StatefulSet's governing Service is headless: those come first.
  services: {
    resourceType: 'services', namespaced: true, pageSize: 200,
    rank: item => ((item.spec as { clusterIP?: unknown } | undefined)?.clusterIP === 'None' ? 0 : 1),
  },
  storageClasses: {
    resourceType: 'storageclasses', namespaced: false, pageSize: 200,
    note: item => (isDefaultStorageClass(item) ? 'default' : undefined),
  },
  priorityClasses: { resourceType: 'priorityclasses', namespaced: false, pageSize: 200 },
  // Image pull Secrets: the two registry-credential types only.
  pullSecrets: {
    resourceType: 'secrets', namespaced: true, pageSize: 25,
    fieldSelector: ['type=kubernetes.io/dockerconfigjson', 'type=kubernetes.io/dockercfg'],
  },
  // An Ingress backend: any Service, by name (no headless-first order).
  backendServices: { resourceType: 'services', namespaced: true, pageSize: 200 },
  tlsSecrets: { resourceType: 'secrets', namespaced: true, pageSize: 25, fieldSelector: 'type=kubernetes.io/tls' },
  ingressClasses: {
    resourceType: 'ingressclasses', namespaced: false, pageSize: 200,
    note: item => (annotationOf(item, 'ingressclass.kubernetes.io/is-default-class') === 'true' ? 'default' : undefined),
  },
  // Workloads carry their pod templates: pages of 50 keep one answer well under the 4 MiB a Wails call returns.
  deployments: { resourceType: 'deployments', namespaced: true, pageSize: 50 },
  statefulSets: { resourceType: 'statefulsets', namespaced: true, pageSize: 50 },
  daemonSets: { resourceType: 'daemonsets', namespaced: true, pageSize: 50 },
  // A Deployment keeps its old ReplicaSets (ten by default): those come last, the idle ones after them.
  replicaSets: {
    resourceType: 'replicasets', namespaced: true, pageSize: 50,
    rank: item => {
      if (!controllerOf(item)) return 0
      return Number((item.spec as { replicas?: unknown } | undefined)?.replicas ?? 1) > 0 ? 1 : 2
    },
    note: item => {
      const owner = controllerOf(item)
      return owner ? `${owner.kind} ${owner.name}` : undefined
    },
  },
  // A volume reserved or bound to a claim says to which.
  persistentVolumes: { resourceType: 'persistentvolumes', namespaced: false, pageSize: 200, note: volumeNote },
  // By group and resource: another group may serve "volumesnapshots" too.
  volumeSnapshots: {
    resourceType: 'snapshot.storage.k8s.io.volumesnapshots', namespaced: true, pageSize: 200,
    note: item => ((item.status as { readyToUse?: unknown } | undefined)?.readyToUse === true ? undefined : 'not ready'),
  },
  // By group and resource: OpenShift serves "roles" in another group too.
  roles: { resourceType: 'rbac.authorization.k8s.io.roles', namespaced: true, pageSize: 200 },
  clusterRoles: { resourceType: 'rbac.authorization.k8s.io.clusterroles', namespaced: false, pageSize: 200 },
  // The autoscalers of a namespace with their targets ("Deployment/web"): to find a second one on a target.
  autoscalers: {
    resourceType: 'horizontalpodautoscalers', namespaced: true, pageSize: 200,
    note: item => {
      const ref = (item.spec as { scaleTargetRef?: { kind?: unknown; name?: unknown } } | undefined)?.scaleTargetRef
      return typeof ref?.kind === 'string' && typeof ref.name === 'string' ? `${ref.kind}/${ref.name}` : undefined
    },
  },
} as const satisfies Record<string, PickerSpec>

function annotationOf(item: Record<string, unknown>, key: string): unknown {
  return (item.metadata as { annotations?: Record<string, unknown> } | undefined)?.annotations?.[key]
}

/** A StorageClass marked the cluster's default (the beta annotation is still honoured). */
function isDefaultStorageClass(item: Record<string, unknown>): boolean {
  return annotationOf(item, 'storageclass.kubernetes.io/is-default-class') === 'true'
    || annotationOf(item, 'storageclass.beta.kubernetes.io/is-default-class') === 'true'
}

/** The phase as a mark, unless it is the expected one. */
function unlessPhase(item: Record<string, unknown>, expected: string): string | undefined {
  const phase = (item.status as { phase?: unknown } | undefined)?.phase
  return typeof phase === 'string' && phase !== expected ? phase : undefined
}

/** An object's controller (ownerReferences with controller: true). */
function controllerOf(item: Record<string, unknown>): { kind: string; name: string } | null {
  const refs = (item.metadata as { ownerReferences?: unknown } | undefined)?.ownerReferences
  if (!Array.isArray(refs)) return null
  const ref = refs.find(r => r?.controller === true)
  return ref && typeof ref.kind === 'string' && typeof ref.name === 'string' ? { kind: ref.kind, name: ref.name } : null
}

/** A PersistentVolume's mark: whom it is bound or reserved to, or its phase when not Available. */
function volumeNote(item: Record<string, unknown>): string | undefined {
  const phase = (item.status as { phase?: unknown } | undefined)?.phase
  const ref = (item.spec as { claimRef?: { namespace?: unknown; name?: unknown } } | undefined)?.claimRef
  const claim = ref && typeof ref.name === 'string' ? `${String(ref.namespace ?? '')}/${ref.name}` : ''
  if (phase === 'Bound' && claim) return `bound to ${claim}`
  if (phase === 'Available') return claim ? `reserved for ${claim}` : undefined
  return typeof phase === 'string' ? phase : undefined
}

function nameOf(item: Record<string, unknown>): string | null {
  const metadata = item.metadata as { name?: unknown } | undefined
  return typeof metadata?.name === 'string' ? metadata.name : null
}

interface PickedName {
  name: string
  rank: number
  note: string | undefined
}

export function usePickerList(clusterId: string, namespace: Ref<string>, spec: PickerSpec) {
  // Read on the first opening (and after a drop): a picker nobody opens costs nothing.
  const list = useOneTimeList<PickedName>(
    clusterId, namespace,
    { resourceType: spec.resourceType, namespaced: spec.namespaced, fieldSelector: spec.fieldSelector, pageSize: spec.pageSize, max: MAX_NAMES },
    item => {
      const name = nameOf(item)
      return name ? { name, rank: spec.rank?.(item) ?? 0, note: spec.note?.(item) } : null
    },
  )

  /** Sorted by rank, then name; a name read twice (two field selectors) once: the last rank, any mark. */
  const picked = computed(() => {
    const found = new Map<string, PickedName>()
    for (const item of list.items.value) found.set(item.name, { ...item, note: item.note ?? found.get(item.name)?.note })
    return [...found.values()].sort((a, b) => a.rank - b.rank || a.name.localeCompare(b.name))
  })
  const names = computed(() => picked.value.map(item => item.name))
  /** The marks of the names that have one (spec.note). */
  const notes = computed(() => {
    const marks: Record<string, string> = {}
    for (const item of picked.value) if (item.note) marks[item.name] = item.note
    return marks
  })

  return { names, notes, status: list.status, truncated: list.truncated, open: list.open }
}

export type PickerList = ReturnType<typeof usePickerList>
