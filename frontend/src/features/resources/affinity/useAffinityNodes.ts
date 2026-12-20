/**
 * useAffinityNodes — the cluster's nodes for the Affinity dialog's
 * suggestions and its "pods can run on N of M nodes": one paged unary
 * ListResources read when the dialog opens (no subscription), each node cut
 * down to its name, labels, taints and cordon. Without permission to list
 * nodes the dialog works on typed values alone ('no-access'). A read the dialog
 * left behind (closed, another workload, unmounted) is dropped, and aborted on
 * gRPC-Web. The workload create page uses it for its Scheduling section too.
 */
import { getCurrentScope, onScopeDispose, shallowRef, watch } from 'vue'
import { useScoutClient } from '@/services/scoutClient'
import { factFailure } from '@/features/clusters/lib/factFetch'
import { nodeInfoOf, type NodeInfo } from './nodeScheduling'

const PAGE_LIMIT = 200

export type NodesState = 'idle' | 'loading' | 'ready' | 'no-access' | 'unavailable'

export function useAffinityNodes(clusterId: () => string, open: () => boolean) {
  const client = useScoutClient()
  const nodes = shallowRef<NodeInfo[]>([])
  const state = shallowRef<NodesState>('idle')
  let epoch = 0
  let controller: AbortController | null = null

  /** Leaves the read in flight behind: its pages are dropped, and on gRPC-Web it is aborted. */
  function drop(): void {
    epoch++
    controller?.abort()
    controller = null
  }

  async function load(id: string): Promise<void> {
    drop()
    const my = epoch
    controller = new AbortController()
    const { signal } = controller
    nodes.value = []
    if (!client.listResources) {
      state.value = 'unavailable'
      return
    }
    state.value = 'loading'
    const read: NodeInfo[] = []
    let continueToken: string | undefined
    try {
      do {
        const page = await client.listResources(
          { clusterId: id, namespace: '', resourceType: 'nodes', limit: PAGE_LIMIT, continueToken }, signal,
        )
        if (my !== epoch) return
        for (const raw of page.items) {
          const node = nodeInfoOf(raw)
          if (node) read.push(node)
        }
        continueToken = page.continueToken || undefined
      } while (continueToken)
      nodes.value = read
      state.value = 'ready'
    } catch (err) {
      if (my !== epoch) return
      state.value = factFailure(err).state === 'no-access' ? 'no-access' : 'unavailable'
    }
  }

  watch([clusterId, open], ([id, isOpen]) => {
    if (isOpen && id) void load(id)
    else {
      drop()
      nodes.value = []
      state.value = 'idle'
    }
  }, { immediate: true })
  // The dialog or page is gone: stop paging into it.
  if (getCurrentScope()) onScopeDispose(drop)

  return { nodes, state }
}
