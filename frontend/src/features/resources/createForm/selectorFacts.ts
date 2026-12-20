/**
 * selectorFacts.ts — what the NetworkPolicy and PodDisruptionBudget pages take
 * of a workload when they fill a selector from it: its whole selector
 * (matchLabels and matchExpressions — both can be written here, unlike a
 * Service's selector), its replicas, and the ports its containers declare.
 * Reduced at read (useObjectRead): the pod template is not kept. Pure.
 *
 * Replicas: a DaemonSet has none (one pod per node), a Deployment or
 * StatefulSet without the field has 1. Ports keep their real names only —
 * no made-up "port-8080": a policy's named port must be a container's.
 */
import { getAt } from './objectPath'

export interface WorkloadPortFact {
  port: number
  protocol: string
  /** The container's name of the port, when it has one. */
  name?: string
}

export interface SelectorFacts {
  selector: { matchLabels?: Record<string, string>; matchExpressions?: Record<string, unknown>[] }
  /** Undefined for a DaemonSet. */
  replicas?: number
  ports: WorkloadPortFact[]
}

type Obj = Record<string, unknown>

/** The facts of a workload object (resourceType: its plural, "daemonsets"). */
export function selectorFacts(resourceType: string, object: Obj): SelectorFacts {
  const selector: SelectorFacts['selector'] = {}
  const labels = getAt(object, ['spec', 'selector', 'matchLabels'])
  if (typeof labels === 'object' && labels !== null && !Array.isArray(labels) && Object.keys(labels).length > 0) {
    selector.matchLabels = Object.fromEntries(Object.entries(labels).map(([k, v]) => [k, String(v ?? '')]))
  }
  const expressions = getAt(object, ['spec', 'selector', 'matchExpressions'])
  if (Array.isArray(expressions) && expressions.length > 0) {
    selector.matchExpressions = expressions.map(e => {
      const { key, operator, values } = (e ?? {}) as Obj
      return Array.isArray(values) ? { key, operator, values: values.map(String) } : { key, operator }
    })
  }
  const replicas = getAt(object, ['spec', 'replicas'])
  const pod = getAt(object, ['spec', 'template', 'spec']) as Obj | undefined
  // Sidecars (init containers that keep running) serve too.
  const containers = [
    ...(Array.isArray(pod?.containers) ? pod.containers : []),
    ...(Array.isArray(pod?.initContainers) ? pod.initContainers.filter(c => c?.restartPolicy === 'Always') : []),
  ] as { ports?: unknown }[]
  const seen = new Set<string>()
  const ports: WorkloadPortFact[] = []
  for (const container of containers) {
    for (const raw of Array.isArray(container.ports) ? container.ports as Obj[] : []) {
      if (typeof raw?.containerPort !== 'number') continue
      const protocol = typeof raw.protocol === 'string' ? raw.protocol : 'TCP'
      const id = `${raw.containerPort}/${protocol}`
      if (seen.has(id)) continue
      seen.add(id)
      const port: WorkloadPortFact = { port: raw.containerPort, protocol }
      if (typeof raw.name === 'string' && raw.name) port.name = raw.name
      ports.push(port)
    }
  }
  return {
    selector,
    replicas: resourceType === 'daemonsets' ? undefined : typeof replicas === 'number' ? replicas : 1,
    ports,
  }
}
