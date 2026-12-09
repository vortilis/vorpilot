/**
 * addonGroups.ts — what a cluster's API groups (DiscoveryService.GetApiGroups)
 * say is installed: known add-ons recognised by their groups (exact or by
 * suffix: `source.toolkit.fluxcd.io`, `networking.istio.io`), whether
 * metrics-server serves `metrics.k8s.io`, and the other groups beyond
 * Kubernetes' own.
 */
import type { ApiGroup } from '@/services/adapters/types'

/** An add-on and the groups that name it: exact names, or `.suffix` for any subdomain. */
const ADDONS: { name: string; groups: string[] }[] = [
  { name: 'cert-manager', groups: ['cert-manager.io', '.cert-manager.io'] },
  { name: 'Argo', groups: ['argoproj.io'] },
  { name: 'Flux', groups: ['.toolkit.fluxcd.io'] },
  { name: 'Prometheus Operator', groups: ['monitoring.coreos.com'] },
  { name: 'Gateway API', groups: ['gateway.networking.k8s.io'] },
  { name: 'KEDA', groups: ['keda.sh', '.keda.sh'] },
  { name: 'Istio', groups: ['.istio.io'] },
  { name: 'Linkerd', groups: ['.linkerd.io'] },
  { name: 'Cilium', groups: ['cilium.io'] },
  { name: 'Calico', groups: ['projectcalico.org', '.projectcalico.org'] },
  { name: 'Velero', groups: ['velero.io'] },
  { name: 'External Secrets', groups: ['external-secrets.io', '.external-secrets.io'] },
  { name: 'Kyverno', groups: ['kyverno.io', '.kyverno.io'] },
  { name: 'Crossplane', groups: ['crossplane.io', '.crossplane.io'] },
  { name: 'Knative', groups: ['.knative.dev'] },
  { name: 'Traefik', groups: ['traefik.io', 'traefik.containo.us'] },
  { name: 'Karpenter', groups: ['karpenter.sh', '.karpenter.sh', 'karpenter.k8s.aws'] },
  { name: 'Snapshot controller', groups: ['snapshot.storage.k8s.io'] },
]

/** Groups Kubernetes itself serves (and the aggregated metrics API, reported apart). */
const BUILT_IN = new Set([
  '', 'apps', 'batch', 'autoscaling', 'policy', 'networking.k8s.io', 'rbac.authorization.k8s.io',
  'storage.k8s.io', 'apiextensions.k8s.io', 'apiregistration.k8s.io', 'admissionregistration.k8s.io',
  'authentication.k8s.io', 'authorization.k8s.io', 'certificates.k8s.io', 'coordination.k8s.io',
  'discovery.k8s.io', 'events.k8s.io', 'flowcontrol.apiserver.k8s.io', 'node.k8s.io', 'scheduling.k8s.io',
  'resource.k8s.io', 'internal.apiserver.k8s.io', 'storagemigration.k8s.io', 'metrics.k8s.io',
])

const METRICS_GROUP = 'metrics.k8s.io'

export interface ApiGroupFacts {
  /** Recognised add-ons, in the order of the list above. */
  addons: string[]
  /** metrics-server (or another metrics API) serves metrics.k8s.io. */
  metricsServer: boolean
  /** Other groups beyond Kubernetes' own, sorted. */
  otherGroups: string[]
}

function matches(group: string, pattern: string): boolean {
  return pattern.startsWith('.') ? group.endsWith(pattern) : group === pattern
}

export function apiGroupFacts(groups: readonly ApiGroup[]): ApiGroupFacts {
  const names = groups.map(g => g.name)
  const claimed = new Set<string>()
  const addons: string[] = []
  for (const addon of ADDONS) {
    const own = names.filter(name => addon.groups.some(p => matches(name, p)))
    if (own.length === 0) continue
    addons.push(addon.name)
    own.forEach(name => claimed.add(name))
  }
  return {
    addons,
    metricsServer: names.includes(METRICS_GROUP),
    otherGroups: names.filter(name => !BUILT_IN.has(name) && !claimed.has(name)).sort(),
  }
}
