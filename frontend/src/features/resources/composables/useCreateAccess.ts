/**
 * useCreateAccess.ts — the create button of a resource table and the access
 * check behind it, and the same check for a create page's typed namespace
 * (useAccessAnswer).
 *
 * The button is shown for the table's kind when people create it by hand
 * (createTargets.isCreatable: the verbs create and get, not a kind the
 * cluster creates itself — the create page follows the same rule); the
 * discovery store holds one cluster, so the table's cluster must be the
 * current one. Whether the user may create there is one
 * CheckCreateAccess call (a SelfSubjectAccessReview on Scout), asked only while
 * the table is active and the button visible, for the namespace of the table's
 * filter. With "all namespaces" nothing is asked: a cluster-wide review would
 * wrongly refuse a user who may create in their own namespace — the create
 * page asks again for the namespace chosen there.
 *
 * "unknown" never disables anything: an error, an adapter without the method or
 * an answer still on its way leave the decision to the server's dry-run. Only
 * permissions are kept (for the table's lifetime, dropped on a cluster or
 * identity change): a denial is asked again each time, so a permission granted
 * meanwhile enables the button on the next look. An answer that arrives after
 * its question was superseded is discarded.
 */
import { computed, ref, watch, type Ref } from 'vue'
import { watchDebounced } from '@vueuse/core'
import { useScoutClient } from '@/services/scoutClient'
import { useDiscoveryStore } from '@/stores/discoveryStore'
import { onIdentityChange } from '@/composables/useIdentityChange'
import { createTargetOf, isCreatable, type CreateTarget } from '../createForm/createTargets'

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

const ACCESS_CHECK_DELAY_MS = 400

/**
 * The answer for one kind in a namespace that follows what is being typed (a
 * create page's namespace, a new namespace's name): asked after a pause in
 * typing, while ask() holds. Any change drops the answer at once — an answer
 * for the old namespace is never shown with the new one — and one that
 * arrives after a newer question is discarded. Must be called in the form's scope.
 */
export function useAccessAnswer(clusterId: string, target: CreateTarget, namespace: () => string, ask: () => boolean) {
  const access = useCreateAccessCheck()
  const answer = ref<CreateAccess>(UNKNOWN)
  let question = 0

  async function check(): Promise<void> {
    const asked = ++question
    answer.value = UNKNOWN
    if (!ask()) return
    const found = await access.check(clusterId, target, namespace())
    if (asked === question) answer.value = found
  }

  const key = () => `${namespace()}\u0000${ask()}`
  watch(key, () => {
    question++
    answer.value = UNKNOWN
  })
  watchDebounced(key, () => void check(), { debounce: ACCESS_CHECK_DELAY_MS })
  void check()

  /** Asks again, without the kept permissions (after an identity change). */
  function recheck(): void {
    access.clear()
    void check()
  }

  return { answer, recheck }
}

/** The text of a refused create, for a tooltip or the create page. */
export function deniedMessage(kind: string, namespace: string): string {
  return namespace
    ? `You don't have permission to create ${kind} in ${namespace}`
    : `You don't have permission to create ${kind}`
}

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
    return resource && isCreatable(resource) ? createTargetOf(resource) : null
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
      if (current.namespaced && !namespace) return // all namespaces: the create page asks per namespace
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
