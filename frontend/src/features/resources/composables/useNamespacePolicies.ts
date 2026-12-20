/**
 * useNamespacePolicies.ts — the NetworkPolicies or PodDisruptionBudgets that
 * already live in the form's namespace, each reduced at once to its name and
 * pod selector: what the pages compare the pods they select against ("Also
 * applies to these pods", "already covers some of these pods").
 *
 * Read once per namespace, when it is first known, at most MAX_POLICIES; a
 * namespace or identity change reads again. No subscription: a policy added
 * meanwhile is not seen until then. A refusal or a failure is silent — the
 * lines they feed are hints. A late answer is dropped, and on gRPC-Web the
 * call is aborted.
 */
import { onScopeDispose, shallowRef, watch, type Ref } from 'vue'
import { useScoutClient } from '@/services/scoutClient'
import { onIdentityChange } from '@/composables/useIdentityChange'

export const MAX_POLICIES = 200

export interface NamespacePolicy {
  name: string
  /** The pod selector as the object holds it; undefined when it has none. */
  selector: unknown
}

export interface PolicyKind {
  resourceType: 'networkpolicies' | 'poddisruptionbudgets'
  /** Where the pod selector sits in the spec. */
  selectorField: 'podSelector' | 'selector'
}

export const NETWORK_POLICIES: PolicyKind = { resourceType: 'networkpolicies', selectorField: 'podSelector' }
export const DISRUPTION_BUDGETS: PolicyKind = { resourceType: 'poddisruptionbudgets', selectorField: 'selector' }

export function useNamespacePolicies(clusterId: string, namespace: Ref<string>, kind: PolicyKind) {
  const client = useScoutClient()
  const items = shallowRef<NamespacePolicy[]>([])
  let epoch = 0
  let controller: AbortController | null = null

  async function read(): Promise<void> {
    epoch++
    controller?.abort()
    controller = null
    items.value = []
    const list = client.listResources?.bind(client)
    const ns = namespace.value.trim()
    if (!list || !ns) return
    const asked = epoch
    controller = new AbortController()
    const { signal } = controller
    const found: NamespacePolicy[] = []
    let token: string | undefined
    try {
      do {
        const page = await list({ clusterId, namespace: ns, resourceType: kind.resourceType, limit: 100, continueToken: token }, signal)
        if (asked !== epoch) return
        for (const item of page.items) {
          const name = (item.metadata as { name?: unknown } | undefined)?.name
          if (typeof name !== 'string' || found.length >= MAX_POLICIES) continue
          found.push({ name, selector: (item.spec as Record<string, unknown> | undefined)?.[kind.selectorField] })
        }
        token = page.continueToken
      } while (token && found.length < MAX_POLICIES)
      items.value = found
    } catch {
      // A hint only: nothing is said when the list cannot be read.
    }
  }

  watch(namespace, () => void read(), { immediate: true })
  onIdentityChange(() => void read())
  onScopeDispose(() => {
    epoch++
    controller?.abort()
  })

  return { items }
}
