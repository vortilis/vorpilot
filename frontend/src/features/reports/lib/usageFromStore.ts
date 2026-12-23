/**
 * usageFromStore.ts — turns a GetClusterUsage answer into what the
 * kubelet path of Cluster Dashboard already aggregates, so the CPU/RAM totals,
 * disk lists and PVC list keep one implementation:
 *   - a fully covered node (CPU+memory and disk from the store) becomes a
 *     synthetic NodeStatsResponse and is not polled from kubelet;
 *   - every other node is polled from kubelet as before;
 *   - the store's PVCs become one carrier entry that replaces the PVCs of the
 *     kubelet results (the store sees every claim; kubelet only those on the
 *     nodes polled).
 * A store that does not scrape the cluster's kubelets leaves the PVCs to
 * kubelet, which then has to visit every node — so such an answer is treated
 * as no store at all.
 *
 * When kubelet is out of reach (the caller may list nodes but not reach
 * kubelet — a viewer) nothing is polled: a node the store covers
 * only partly still shows what it has (CPU and memory without a disk), and
 * the rest stays empty.
 * Pure: no adapter, no refs.
 */
import type {
  ClusterNodeUsage,
  ClusterUsageResponse,
  MetricsStoreRef,
  NodeStatsResponse,
  UsageFamily,
} from '@/services/adapters/types-stats'

/** What the Cluster Dashboard header says about its source. */
export interface UsageSourceInfo {
  /**
   * store: every node from the store; mixed: some from kubelet; kubelet: none from the store;
   * hidden: no node data for this caller; unavailable: kubelet out of reach and no store.
   */
  kind: 'store' | 'mixed' | 'kubelet' | 'hidden' | 'unavailable'
  store?: MetricsStoreRef
  family?: UsageFamily
  /** Nodes read from kubelet this cycle. */
  kubeletNodeCount: number
  /** The PVCs came from the store (kind kubelet may still say so). */
  pvcsFromStore?: boolean
}

export interface UsagePlan {
  /** Synthetic results of the nodes the store covers. */
  covered: NodeStatsResponse[]
  /** Nodes to poll from kubelet. */
  kubeletNodes: string[]
  /** The store's PVCs as one entry, or null: PVCs come from the kubelet results. */
  pvcCarrier: NodeStatsResponse | null
  source: UsageSourceInfo
}

/**
 * Builds the cycle's plan. usage null: GetClusterUsage unavailable or failed.
 * kubeletReachable false: GetNodeStats was refused for this caller.
 */
export function planFromUsage(
  usage: ClusterUsageResponse | null,
  nodeNames: string[],
  kubeletReachable = true,
): UsagePlan {
  const kubeletOnly: UsagePlan = kubeletReachable
    ? {
        covered: [],
        kubeletNodes: nodeNames,
        pvcCarrier: null,
        source: { kind: usage?.nodesHidden ? 'hidden' : 'kubelet', kubeletNodeCount: nodeNames.length },
      }
    : { covered: [], kubeletNodes: [], pvcCarrier: null, source: { kind: 'unavailable', kubeletNodeCount: 0 } }
  if (!usage || usage.source !== 'store') return kubeletOnly

  const pvcsFromStore = usage.pvcsHidden || usage.pvcFamilyPresent
  const pvcCarrier = pvcsFromStore ? carrierOf(usage.pvcsHidden ? [] : usage.pvcs) : null

  if (usage.nodesHidden) {
    return { covered: [], kubeletNodes: [], pvcCarrier, source: { kind: 'hidden', kubeletNodeCount: 0 } }
  }
  if (!pvcsFromStore && kubeletReachable) return kubeletOnly

  const byName = new Map(usage.nodes.map(node => [node.name, node]))
  const covered: NodeStatsResponse[] = []
  const kubeletNodes: string[] = []
  for (const name of nodeNames) {
    const node = byName.get(name)
    if (node && (kubeletReachable ? isFullyCovered(node) : hasCpuMemory(node))) covered.push(syntheticNode(node))
    else if (kubeletReachable) kubeletNodes.push(name)
  }
  const kind = !kubeletReachable && covered.length === 0 ? 'unavailable'
    : kubeletNodes.length === 0 ? 'store' : covered.length === 0 ? 'kubelet' : 'mixed'
  return {
    covered,
    kubeletNodes,
    pvcCarrier,
    source: {
      kind, store: usage.store, family: usage.cpuMemoryFamily,
      kubeletNodeCount: kubeletNodes.length, pvcsFromStore: pvcCarrier !== null,
    },
  }
}

const STORE_NAMES: Record<string, string> = {
  prometheus: 'Prometheus',
  victoriametrics: 'VictoriaMetrics',
  thanos: 'Thanos',
  mimir: 'Mimir',
}

const FAMILY_NAMES: Record<string, string> = {
  cadvisor: 'cAdvisor',
  node_exporter: 'node_exporter',
}

/**
 * The header line naming the source, or null when there is nothing to say
 * (a caller who may not list nodes is not told about the store).
 */
export function describeUsageSource(info: UsageSourceInfo): string | null {
  if (info.kind === 'hidden') return null
  if (info.kind === 'unavailable') return 'Node usage needs access to kubelet or a metrics store in the cluster'
  if (!info.store) return 'Source: kubelet'
  const name = STORE_NAMES[info.store.kind] ?? info.store.kind
  const where = `${info.store.namespace}/${info.store.service}`
  if (info.kind === 'kubelet') {
    return info.pvcsFromStore ? `Source: kubelet · PVCs from ${name} · ${where}` : 'Source: kubelet'
  }
  const family = info.family ? ` (${FAMILY_NAMES[info.family] ?? info.family})` : ''
  const rest = info.kind === 'mixed'
    ? ` + kubelet for ${info.kubeletNodeCount} ${info.kubeletNodeCount === 1 ? 'node' : 'nodes'}`
    : ''
  return `Source: ${name}${family} · ${where}${rest}`
}

function hasCpuMemory(node: ClusterNodeUsage): boolean {
  return node.cpuNanoCores !== undefined && node.memoryBytes !== undefined
}

function isFullyCovered(node: ClusterNodeUsage): boolean {
  return hasCpuMemory(node) && node.fsUsedBytes !== undefined && node.fsCapacityBytes !== undefined
}

function syntheticNode(node: ClusterNodeUsage): NodeStatsResponse {
  const capacity = node.fsCapacityBytes ?? 0
  const used = node.fsUsedBytes ?? 0
  return {
    nodeName: node.name,
    cpu: { usageNanoCores: node.cpuNanoCores ?? 0 },
    memory: { workingSetBytes: node.memoryBytes ?? 0, availableBytes: 0 },
    fs: { usedBytes: used, capacityBytes: capacity, availableBytes: Math.max(capacity - used, 0) },
    pods: [],
  }
}

/** One entry holding the PVCs as volumes, the shape deduplicatePvcs reads. */
function carrierOf(pvcs: ClusterUsageResponse['pvcs']): NodeStatsResponse {
  return {
    nodeName: '',
    cpu: { usageNanoCores: 0 },
    memory: { workingSetBytes: 0, availableBytes: 0 },
    fs: { usedBytes: 0, capacityBytes: 0, availableBytes: 0 },
    pods: [{
      name: '',
      namespace: '',
      uid: '',
      cpu: { usageNanoCores: 0 },
      memory: { workingSetBytes: 0, availableBytes: 0 },
      volumes: pvcs.map(pvc => ({
        name: pvc.name,
        pvcName: pvc.name,
        pvcNamespace: pvc.namespace,
        fs: {
          usedBytes: pvc.usedBytes,
          capacityBytes: pvc.capacityBytes,
          availableBytes: Math.max(pvc.capacityBytes - pvc.usedBytes, 0),
        },
      })),
    }],
  }
}
