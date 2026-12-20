/**
 * useSelectedPods.ts — the pods a selector of a create form selects now ("Selects
 * 3 pods now"): a list of the namespace's pods by labelSelector, read again
 * 300 ms after the selector last changed. The check that the selector is
 * written right, and what the warnings about other policies and budgets
 * compare against.
 *
 * At most two pages of 50: a longer answer is said as "100+". Each pod is
 * reduced at once to its labels, its controller's kind (ownerReferences) and
 * whether it counts as ready to a PodDisruptionBudget (Ready and not being
 * deleted); the objects are dropped with the answer. A selector the server
 * would refuse is not sent (its 400 would say nothing about pods). A late
 * answer — the selector changed again, the namespace or the user changed, the
 * form closed — is dropped, and on gRPC-Web the call is aborted. No
 * permission to list pods: no count, nothing said.
 */
import { computed, onScopeDispose, ref, shallowRef, watch, type Ref } from 'vue'
import { useScoutClient } from '@/services/scoutClient'
import { onIdentityChange } from '@/composables/useIdentityChange'
import { factFailure } from '@/features/clusters/lib/factFetch'
import { selectorString } from '../createForm/labelSelectors'

export const POD_PAGE_SIZE = 50
export const POD_PAGES = 2
export const SELECTOR_DELAY_MS = 300

export interface SelectedPod {
  labels: Record<string, string>
  /** The kind of the pod's controller, or null without one. */
  ownerKind: string | null
  /** Ready, and not being deleted: what a budget counts as healthy. */
  ready: boolean
}

export type SelectedStatus = 'idle' | 'invalid' | 'loading' | 'ready' | 'denied' | 'failed'

type Obj = Record<string, unknown>

/** What is kept of a pod. */
export function podFacts(item: Obj): SelectedPod {
  const metadata = (item.metadata ?? {}) as Obj
  const labels = Object.fromEntries(Object.entries((metadata.labels ?? {}) as Obj).map(([k, v]) => [k, String(v ?? '')]))
  const owners = Array.isArray(metadata.ownerReferences) ? metadata.ownerReferences as Obj[] : []
  const controller = owners.find(ref => ref?.controller === true)
  const conditions = Array.isArray((item.status as Obj | undefined)?.conditions)
    ? (item.status as { conditions: Obj[] }).conditions
    : []
  const ready = !metadata.deletionTimestamp && conditions.some(c => c?.type === 'Ready' && c.status === 'True')
  return { labels, ownerKind: typeof controller?.kind === 'string' ? controller.kind : null, ready }
}

/** The line under a selector: how many pods it selects now; '' when that is not known. */
export function selectedPodsText(status: SelectedStatus, count: number, more: boolean): string {
  if (status === 'loading') return 'Counting the pods…'
  if (status !== 'ready') return ''
  if (count === 0) return 'Selects no pods now.'
  if (more) return `Selects ${count}+ pods now.`
  return count === 1 ? 'Selects 1 pod now.' : `Selects ${count} pods now.`
}

export function useSelectedPods(
  clusterId: string, namespace: Ref<string>, selector: () => unknown, options: { delayMs?: number } = {},
) {
  const client = useScoutClient()
  const status = ref<SelectedStatus>('idle')
  const pods = shallowRef<SelectedPod[]>([])
  /** More pods than were read. */
  const more = ref(false)
  let epoch = 0
  let controller: AbortController | null = null
  let timer: ReturnType<typeof setTimeout> | null = null

  const query = computed(() => selectorString(selector()))

  function stop(): void {
    epoch++
    controller?.abort()
    controller = null
    if (timer) clearTimeout(timer)
    timer = null
  }

  async function read(ns: string, labelSelector: string): Promise<void> {
    const list = client.listResources?.bind(client)
    if (!list) {
      status.value = 'failed'
      return
    }
    const asked = epoch
    controller = new AbortController()
    const { signal } = controller
    const found: SelectedPod[] = []
    let token: string | undefined
    try {
      for (let page = 0; page < POD_PAGES; page++) {
        const answer = await list({
          clusterId, namespace: ns, resourceType: 'pods', labelSelector, limit: POD_PAGE_SIZE, continueToken: token,
        }, signal)
        if (asked !== epoch) return
        for (const item of answer.items) found.push(podFacts(item))
        token = answer.continueToken
        if (!token) break
      }
      pods.value = found
      more.value = Boolean(token)
      status.value = 'ready'
    } catch (err) {
      if (asked !== epoch) return
      pods.value = []
      more.value = false
      status.value = factFailure(err).state === 'no-access' ? 'denied' : 'failed'
    }
  }

  /** Reads again after the delay; what was read before is dropped at once. */
  function schedule(): void {
    stop()
    pods.value = []
    more.value = false
    const ns = namespace.value.trim()
    const labelSelector = query.value
    if (!ns) {
      status.value = 'idle'
      return
    }
    if (labelSelector === null) {
      status.value = 'invalid'
      return
    }
    status.value = 'loading'
    timer = setTimeout(() => {
      timer = null
      void read(ns, labelSelector)
    }, options.delayMs ?? SELECTOR_DELAY_MS)
  }

  watch([query, namespace], schedule, { immediate: true })
  onIdentityChange(schedule)
  onScopeDispose(stop)

  const text = computed(() => selectedPodsText(status.value, pods.value.length, more.value))
  /** Read, and none selected: a warning (a selector typed wrong, or a workload not running yet). */
  const none = computed(() => status.value === 'ready' && pods.value.length === 0)
  return { status, pods, more, text, none }
}
