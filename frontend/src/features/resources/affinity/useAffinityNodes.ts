/**
 * useAffinityNodes — the cluster's nodes for the Affinity dialog's
 * suggestions and its "pods can run on N of M nodes": one paged unary
 * ListResources read when the dialog opens (no subscription), each node cut
 * down to its name, labels, taints and cordon. Without permission to list
 * nodes the dialog works on typed values alone ('no-access'). A read the dialog
 * left behind (closed, another workload) is dropped.
 */
import { shallowRef, watch } from 'vue'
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

  async function load(id: string): Promise<void> {
    const my = ++epoch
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
        const page = await client.listResources({ clusterId: id, namespace: '', resourceType: 'nodes', limit: PAGE_LIMIT, continueToken })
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
      epoch++
      nodes.value = []
      state.value = 'idle'
    }
  }, { immediate: true })

  return { nodes, state }
}
