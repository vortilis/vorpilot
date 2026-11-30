/**
 * useCreateAccess.ts — the create button of a resource table and the access
 * check behind it.
 *
 * The button is shown for the table's kind when discovery serves it with the
 * verb create (the discovery store holds one cluster: the table's cluster must
 * be the current one), unless the cluster's own components create its objects
 * (CLUSTER_CREATED: nodes, events, leases…): the API takes create for them,
 * a person has no reason to. Whether the user may create there is one
 * CheckCreateAccess call (a SelfSubjectAccessReview on Scout), asked only while
 * the table is active and the button visible, for the namespace of the table's
 * filter. With "all namespaces" nothing is asked: a cluster-wide review would
 * wrongly refuse a user who may create in their own namespace — the dialog asks
 * again for the namespace chosen there.
 *
 * "unknown" never disables anything: an error, an adapter without the method or
 * an answer still on its way leave the decision to the server's dry-run. Only
 * permissions are kept (for the table's lifetime, dropped on a cluster or
 * identity change): a denial is asked again each time, so a permission granted
 * meanwhile enables the button on the next look. An answer that arrives after
 * its question was superseded is discarded.
 */
import { computed, ref, watch, type Ref } from 'vue'
import { useScoutClient } from '@/services/scoutClient'
import { useDiscoveryStore } from '@/stores/discoveryStore'
import { onIdentityChange } from '@/composables/useIdentityChange'
import type { CreateTarget } from '../createForm/dialogContext'

export type CreateAccessState = 'unknown' | 'allowed' | 'denied'

export interface CreateAccess {
  state: CreateAccessState
  reason: string
}

const UNKNOWN: CreateAccess = { state: 'unknown', reason: '' }

/** A cache of answers per cluster/group/resource/namespace, cleared on demand. */
export function useCreateAccessCheck() {
  const client = useScoutClient()
  const answers = new Map<string, CreateAccess>()

  onIdentityChange(() => answers.clear())

  async function check(clusterId: string, target: CreateTarget, namespace: string): Promise<CreateAccess> {
    const key = `${clusterId}\u0000${target.group}\u0000${target.resource}\u0000${namespace}`
    const known = answers.get(key)
    if (known) return known
    if (!client.checkCreateAccess) return UNKNOWN
    try {
      const response = await client.checkCreateAccess({
        clusterId, group: target.group, resource: target.resource, namespace,
      })
      const access: CreateAccess = { state: response.allowed ? 'allowed' : 'denied', reason: response.reason }
      if (response.allowed) answers.set(key, access)
      return access
    } catch {
      return UNKNOWN // undecided, or a hub without the method: the dry-run decides
    }
  }

  return { check, clear: () => answers.clear() }
}

/** The text of a refused create, for a tooltip or the dialog. */
export function deniedMessage(kind: string, namespace: string): string {
  return namespace
    ? `You don't have permission to create ${kind} in ${namespace}`
    : `You don't have permission to create ${kind}`
}

/**
 * Built-in kinds whose objects the cluster creates itself — kubelet, controllers,
 * the API server, DRA drivers — by "group/resource". Endpoints and
 * EndpointSlices are not here: people write them for a Service without a
 * selector.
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

export function useCreateButton(options: {
  clusterId: Ref<string>
  resourceType: Ref<string>
  /** The table filter's namespace; null = all namespaces. */
  namespace: Ref<string | null>
  /** KeepAlive: false while the table is cached and hidden. */
  active: Ref<boolean>
  /** Embedded tables have no create button. */
  embedded: Ref<boolean>
}) {
  const discovery = useDiscoveryStore()
  const access = useCreateAccessCheck()

  const target = computed<CreateTarget | null>(() => {
    if (options.embedded.value || discovery.currentClusterId !== options.clusterId.value) return null
    const resource = discovery.getResource(options.resourceType.value)
    if (!resource || !resource.verbs.includes('create')) return null
    if (CLUSTER_CREATED.has(`${resource.group}/${resource.name}`)) return null
    return {
      group: resource.group, version: resource.version, kind: resource.kind,
      namespaced: resource.namespaced, resource: resource.name,
    }
  })

  const visible = computed(() => target.value !== null)
  const tableAccess = ref<CreateAccess>(UNKNOWN)
  let question = 0

  watch(() => options.clusterId.value, () => access.clear())

  watch(
    [target, () => options.namespace.value, () => options.active.value],
    async ([current, namespace, active]) => {
      const asked = ++question
      tableAccess.value = UNKNOWN
      if (!current || !active) return
      if (current.namespaced && !namespace) return // all namespaces: the dialog asks per namespace
      const answer = await access.check(options.clusterId.value, current, current.namespaced ? namespace ?? '' : '')
      if (asked === question) tableAccess.value = answer
    },
    { immediate: true },
  )

  const disabledReason = computed(() => {
    if (tableAccess.value.state !== 'denied' || !target.value) return ''
    return deniedMessage(target.value.kind, target.value.namespaced ? options.namespace.value ?? '' : '')
  })

  return { target, visible, disabledReason }
}
