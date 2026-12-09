/**
 * nodeFacts.ts — what a cluster's nodes say about it, folded page by page:
 * how many there are and are Ready, their architectures, operating systems,
 * container runtimes and kubelet versions, the regions and zones they run in
 * and the cloud their provider IDs name.
 *
 * Built for paged lists: addNodes folds one page into counters and keeps no
 * node object, so a cluster with thousands of nodes costs a few small maps.
 */

export interface NodeFacts {
  total: number
  ready: number
  architectures: Record<string, number>
  operatingSystems: Record<string, number>
  runtimes: Record<string, number>
  kubeletVersions: Record<string, number>
  regions: Record<string, number>
  zones: Record<string, number>
  /** Cloud names from spec.providerID ("Google Cloud", "AWS", …). */
  clouds: Record<string, number>
}

export function emptyNodeFacts(): NodeFacts {
  return { total: 0, ready: 0, architectures: {}, operatingSystems: {}, runtimes: {}, kubeletVersions: {}, regions: {}, zones: {}, clouds: {} }
}

const CLOUDS: Record<string, string> = {
  gce: 'Google Cloud',
  aws: 'AWS',
  azure: 'Azure',
  digitalocean: 'DigitalOcean',
  oci: 'Oracle Cloud',
  yandex: 'Yandex Cloud',
  hcloud: 'Hetzner Cloud',
  linode: 'Akamai (Linode)',
  openstack: 'OpenStack',
  vsphere: 'vSphere',
  kind: 'kind',
  k3s: 'k3s',
}

type Obj = Record<string, unknown>

function obj(value: unknown): Obj | undefined {
  return value && typeof value === 'object' && !Array.isArray(value) ? value as Obj : undefined
}

function str(value: unknown): string | undefined {
  return typeof value === 'string' && value !== '' ? value : undefined
}

function count(map: Record<string, number>, key: string | undefined): void {
  if (key) map[key] = (map[key] ?? 0) + 1
}

function isReady(status: Obj | undefined): boolean {
  const conditions = status?.conditions
  if (!Array.isArray(conditions)) return false
  return conditions.some(c => obj(c)?.type === 'Ready' && obj(c)?.status === 'True')
}

/** The runtime's name and version without the build: "containerd://1.7.13-k3s1" → "containerd 1.7.13". */
function runtimeName(version: string | undefined): string | undefined {
  if (!version) return undefined
  const match = /^([a-z0-9-]+):\/\/v?(\d+\.\d+(?:\.\d+)?)/i.exec(version)
  return match ? `${match[1]} ${match[2]}` : version
}

/** Folds one page of node objects (as ListResources returns them) into facts. */
export function addNodes(facts: NodeFacts, nodes: readonly unknown[]): void {
  for (const raw of nodes) {
    const node = obj(raw)
    if (!node) continue
    const metadata = obj(node.metadata)
    const labels = obj(metadata?.labels) ?? {}
    const status = obj(node.status)
    const info = obj(status?.nodeInfo)
    facts.total++
    if (isReady(status)) facts.ready++
    count(facts.architectures, str(info?.architecture) ?? str(labels['kubernetes.io/arch']))
    count(facts.operatingSystems, str(info?.osImage) ?? str(info?.operatingSystem))
    count(facts.runtimes, runtimeName(str(info?.containerRuntimeVersion)))
    count(facts.kubeletVersions, str(info?.kubeletVersion))
    count(facts.regions, str(labels['topology.kubernetes.io/region']) ?? str(labels['failure-domain.beta.kubernetes.io/region']))
    count(facts.zones, str(labels['topology.kubernetes.io/zone']) ?? str(labels['failure-domain.beta.kubernetes.io/zone']))
    const scheme = str(obj(node.spec)?.providerID)?.split('://')[0]
    if (scheme) count(facts.clouds, CLOUDS[scheme] ?? scheme)
  }
}

/** Keys of a counter, most frequent first. */
export function byFrequency(map: Record<string, number>): string[] {
  return Object.keys(map).sort((a, b) => map[b] - map[a] || a.localeCompare(b))
}

/** Minor version of "v1.30.4-gke.1", or undefined. */
export function minorOf(version: string | undefined): number | undefined {
  const match = /^v?(\d+)\.(\d+)/.exec(version ?? '')
  return match && match[1] === '1' ? Number(match[2]) : undefined
}

/** Kubelet versions older than the API server by more than this are outside the supported skew. */
export const SUPPORTED_KUBELET_SKEW = 3

/**
 * How many minor versions the oldest kubelet is behind the API server, or
 * undefined when either version is unknown.
 */
export function kubeletSkew(apiVersion: string | undefined, facts: NodeFacts): number | undefined {
  const api = minorOf(apiVersion)
  const kubelets = Object.keys(facts.kubeletVersions).map(minorOf).filter((m): m is number => m !== undefined)
  if (api === undefined || kubelets.length === 0) return undefined
  return api - Math.min(...kubelets)
}
