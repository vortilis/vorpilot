/**
 * useOneTimeList.ts — one kind of object read once for a create form, each
 * item reduced at once to what the form needs (a name and a mark, a
 * ClusterRole's labels and selectors) and the page dropped: nothing else of an
 * object is kept. The base of usePickerList, and of the lists the RBAC pages
 * read without a picker.
 *
 * No subscription: the list lives with the form. A namespace change (for a
 * namespaced kind) or an identity change drops it; a lazy list reads again on
 * the next open(), an eager one at once. At most `max` items are read,
 * counted by items read and not items kept, so a list that repeats itself
 * still ends; a longer list says so (truncated). A late answer — the form
 * closed, the namespace changed — is dropped; on gRPC-Web the call is also
 * aborted. status says why there is no list (denied, failed); whether that is
 * said is the caller's choice.
 */
import { onScopeDispose, ref, shallowRef, watch, type Ref } from 'vue'
import { useScoutClient } from '@/services/scoutClient'
import { onIdentityChange } from '@/composables/useIdentityChange'
import { factFailure } from '@/features/clusters/lib/factFetch'

export type ListStatus = 'idle' | 'loading' | 'ready' | 'denied' | 'failed'

export interface OneTimeListSpec {
  /** Plural resource name, or group and resource ("rbac.authorization.k8s.io.clusterroles"). */
  resourceType: string
  namespaced: boolean
  /** One selector, or several read one after another (field selectors have no OR). */
  fieldSelector?: string | readonly string[]
  /** Items per call; small for kinds whose objects can be large. */
  pageSize: number
  /** Items read at most. */
  max: number
  /** Read when the form opens and after every drop; otherwise on open(). */
  eager?: boolean
}

export function useOneTimeList<T>(
  clusterId: string, namespace: Ref<string>, spec: OneTimeListSpec, reduce: (item: Record<string, unknown>) => T | null,
) {
  const client = useScoutClient()
  const items = shallowRef<T[]>([])
  const status = ref<ListStatus>('idle')
  const truncated = ref(false)
  let epoch = 0
  let controller: AbortController | null = null

  function reset(): void {
    epoch++
    controller?.abort()
    controller = null
    items.value = []
    truncated.value = false
    status.value = 'idle'
  }

  async function read(): Promise<void> {
    const list = client.listResources?.bind(client)
    const ns = spec.namespaced ? namespace.value.trim() : ''
    if (!list || (spec.namespaced && !ns)) {
      status.value = list ? 'idle' : 'failed'
      return
    }
    const asked = ++epoch
    controller = new AbortController()
    const { signal } = controller
    status.value = 'loading'
    const found: T[] = []
    let count = 0
    let cut = false
    const selectors = Array.isArray(spec.fieldSelector) ? spec.fieldSelector : [spec.fieldSelector as string | undefined]
    try {
      for (const fieldSelector of selectors) {
        if (count >= spec.max) {
          cut = true
          break
        }
        let token: string | undefined
        do {
          const page = await list({
            clusterId, namespace: ns, resourceType: spec.resourceType, fieldSelector, limit: spec.pageSize, continueToken: token,
          }, signal)
          if (asked !== epoch) return
          for (const item of page.items) {
            if (count < spec.max) {
              const reduced = reduce(item)
              if (reduced !== null) found.push(reduced)
            }
            count++
          }
          token = page.continueToken
        } while (token && count < spec.max)
        // More pages, or items past the cap dropped from the last one.
        if (token || count > spec.max) cut = true
      }
      items.value = found
      truncated.value = cut
      status.value = 'ready'
    } catch (err) {
      if (asked !== epoch) return
      status.value = factFailure(err).state === 'no-access' ? 'denied' : 'failed'
    }
  }

  /** Reads the list when it has not been read since the last drop. */
  function open(): void {
    if (status.value === 'idle') void read()
  }

  function drop(): void {
    reset()
    if (spec.eager) open()
  }

  if (spec.namespaced) watch(namespace, drop)
  onIdentityChange(drop)
  onScopeDispose(() => {
    epoch++
    controller?.abort()
  })
  if (spec.eager) open()

  return { items, status, truncated, open }
}
