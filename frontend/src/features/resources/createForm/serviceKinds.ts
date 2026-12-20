/**
 * serviceKinds.ts — the Service create page's rules: its types (Headless is
 * ClusterIP with clusterIP None), which fields each type takes and what a
 * switch removes, what the hand-made sections own (Other fields show the
 * rest, never a field the server refuses for the type), the checks before
 * any call, where a server error lands, and a Service's selector and ports
 * filled from a workload. Pure.
 *
 * The rules follow the API server's validateService: ports are required but
 * for headless and ExternalName; names are required when there are several
 * ports, DNS labels and unique; a (port, protocol) pair once; a named
 * targetPort is an IANA port name; nodePort only on NodePort and
 * LoadBalancer; healthCheckNodePort only on LoadBalancer with
 * externalTrafficPolicy Local; ExternalName takes no cluster IPs nor IP
 * families. The form also leaves out what an ExternalName ignores (a
 * selector, internalTrafficPolicy), and does not offer externalTrafficPolicy
 * to a ClusterIP with externalIPs (rare). The server fills type, protocol, targetPort,
 * sessionAffinity and the traffic policies with defaults before it checks,
 * so a field left out is fine; an empty string is a value and is never
 * written.
 */
import { getAt, toFieldPath, type Path } from './objectPath'
import { invalidInputs, removeField, writeValue, type FormDoc } from './formDoc'
import { labelNameError, looksLikeIPv4, portNameError, subdomainNameError } from './objectNames'
import { missingIn, pushTargets } from './fieldPatterns'
import type { Owned } from './schemaView'
import type { DocTarget } from '../composables/useCreateDoc'

export type ServiceType = 'ClusterIP' | 'Headless' | 'NodePort' | 'LoadBalancer' | 'ExternalName'

export const SERVICE_TYPE_OPTIONS: readonly { value: ServiceType; label: string }[] = [
  { value: 'ClusterIP', label: 'ClusterIP' },
  { value: 'Headless', label: 'Headless (no cluster IP)' },
  { value: 'NodePort', label: 'NodePort' },
  { value: 'LoadBalancer', label: 'LoadBalancer' },
  { value: 'ExternalName', label: 'ExternalName (a DNS alias)' },
]

type ServiceObject = Record<string, unknown>
const SPEC: Path = ['spec']

/** The type of the Service the object describes. */
export function serviceTypeOf(object: ServiceObject): ServiceType {
  const type = getAt(object, ['spec', 'type'])
  if (type === 'NodePort' || type === 'LoadBalancer' || type === 'ExternalName') return type
  return getAt(object, ['spec', 'clusterIP']) === 'None' ? 'Headless' : 'ClusterIP'
}

/** NodePort and LoadBalancer: node ports and an external traffic policy. */
export function takesNodePorts(type: ServiceType): boolean {
  return type === 'NodePort' || type === 'LoadBalancer'
}

/** Whether a LoadBalancer's health check port may be set: only with externalTrafficPolicy Local. */
function healthCheckAllowed(object: ServiceObject, type: ServiceType): boolean {
  return type === 'LoadBalancer' && getAt(object, ['spec', 'externalTrafficPolicy']) === 'Local'
}

const LB_FIELDS = ['loadBalancerClass', 'loadBalancerSourceRanges', 'allocateLoadBalancerNodePorts', 'loadBalancerIP'] as const
const IP_FIELDS = ['clusterIP', 'clusterIPs', 'ipFamilies', 'ipFamilyPolicy'] as const

/** The spec fields a type refuses (they are removed on a switch, and hidden from Other fields). */
function refusedBy(object: ServiceObject, type: ServiceType): string[] {
  const refused: string[] = []
  if (!takesNodePorts(type)) refused.push('externalTrafficPolicy')
  if (!healthCheckAllowed(object, type)) refused.push('healthCheckNodePort')
  if (type !== 'LoadBalancer') refused.push(...LB_FIELDS)
  if (type !== 'ExternalName') refused.push('externalName')
  if (type === 'ExternalName') refused.push(...IP_FIELDS, 'selector', 'internalTrafficPolicy')
  if (getAt(object, ['spec', 'sessionAffinity']) !== 'ClientIP') refused.push('sessionAffinityConfig')
  return refused
}

/**
 * What the hand-made sections own in the spec: the fields they draw, and
 * those the type refuses (hidden, so Other fields never offer them). A
 * Headless Service owns its cluster IPs; another may set a static one in
 * Other fields.
 */
export function serviceSpecOwned(object: ServiceObject): Owned {
  const type = serviceTypeOf(object)
  const owned: Record<string, Owned> = {
    type: true, selector: true, ports: true, sessionAffinity: true, externalTrafficPolicy: true, externalName: true,
  }
  for (const field of refusedBy(object, type)) owned[field] = true
  if (type === 'Headless') owned.clusterIP = owned.clusterIPs = true
  return owned
}

/** The paths a switch to type would remove that hold something the user entered. */
export function droppedBySwitch(object: ServiceObject, type: ServiceType): string[] {
  const paths: Path[] = refusedBy(object, type).map(field => [...SPEC, field])
  // Headless replaces a static cluster IP set in Other fields.
  if (type === 'Headless') paths.push([...SPEC, 'clusterIP'], [...SPEC, 'clusterIPs'])
  if (!takesNodePorts(type)) {
    const ports = getAt(object, ['spec', 'ports'])
    if (Array.isArray(ports)) ports.forEach((_, index) => paths.push(['spec', 'ports', index, 'nodePort']))
  }
  // Headless's clusterIP: None is the type itself, not something entered.
  return paths
    .filter(path => getAt(object, path) !== undefined)
    .filter(path => !(path[1] === 'clusterIP' && getAt(object, path) === 'None'))
    .map(toFieldPath)
}

/**
 * Removes what the Service's type (and its sessionAffinity and traffic
 * policy) refuses: run after those change — a health check port goes with
 * policy Cluster, sessionAffinityConfig with affinity None. Other fields
 * never show a refused field, so nothing typed there is lost.
 */
export function pruneRefused(doc: FormDoc, type: ServiceType = serviceTypeOf(doc.object)): void {
  const object = doc.object
  for (const field of refusedBy(object, type)) {
    if (getAt(object, [...SPEC, field]) !== undefined) removeField(doc, [...SPEC, field])
  }
  if (!takesNodePorts(type)) {
    const ports = getAt(object, ['spec', 'ports'])
    if (Array.isArray(ports)) {
      ports.forEach((port, index) => {
        if (port?.nodePort !== undefined) removeField(doc, ['spec', 'ports', index, 'nodePort'])
      })
    }
  }
}

/** Switches the Service to a type: removes what it refuses, sets type and clusterIP. */
export function setServiceType(doc: FormDoc, type: ServiceType): void {
  const object = doc.object
  pruneRefused(doc, type)
  const headless = type === 'Headless'
  if (headless) {
    removeField(doc, ['spec', 'clusterIPs'])
    writeValue(doc, ['spec', 'clusterIP'], 'None')
  } else if (getAt(object, ['spec', 'clusterIP']) === 'None') {
    removeField(doc, ['spec', 'clusterIP'])
  }
  // Headless and ExternalName need no port: an untouched empty row goes (not one
  // with text being typed); the other types need one, and get an empty row back.
  const ports = portsOf(object)
  if (type === 'Headless' || type === 'ExternalName') {
    // Valid text is in the object already; text not valid yet is only a draft.
    const typing = invalidInputs(doc).some(({ path }) => path[0] === 'spec' && path[1] === 'ports')
    if (ports.length > 0 && !typing && ports.every(port => Object.keys(port).length === 0)) removeField(doc, ['spec', 'ports'])
  } else if (ports.length === 0) {
    writeValue(doc, ['spec', 'ports'], [{}])
  }
  // ClusterIP is the server's default: written only to say so in the preview.
  writeValue(doc, ['spec', 'type'], headless ? 'ClusterIP' : type)
}

/** A new Service: ClusterIP with one empty port row. */
export function initialService(namespace: string): ServiceObject {
  return {
    apiVersion: 'v1', kind: 'Service', metadata: namespace ? { namespace } : {},
    spec: { type: 'ClusterIP', ports: [{}] },
  }
}

// ─── checks ──────────────────────────────────────────────────────────────────

const PORT_REQUIRED = ['spec.ports.*|port']

function portsOf(object: ServiceObject): Record<string, unknown>[] {
  const ports = getAt(object, ['spec', 'ports'])
  return Array.isArray(ports) ? ports.map(port => (typeof port === 'object' && port !== null ? port as Record<string, unknown> : {})) : []
}

/**
 * The checks before any call, by field path: a port where one is needed,
 * each port's number, names (several ports), a (port, protocol) pair once, a
 * named targetPort, an ExternalName's name.
 */
export function serviceChecks(object: ServiceObject): Record<string, string> {
  const errors: Record<string, string> = {}
  const type = serviceTypeOf(object)
  const ports = portsOf(object)
  if (ports.length === 0 && type !== 'Headless' && type !== 'ExternalName') errors['spec.ports'] = 'Add a port'
  const missing: string[] = []
  missingIn(object, [], PORT_REQUIRED, missing)
  for (const path of missing) errors[path] = 'Required'
  const names = new Set<string>()
  const pairs = new Set<string>()
  ports.forEach((port, index) => {
    const at = `spec.ports[${index}]`
    const name = typeof port.name === 'string' ? port.name : ''
    if (!name && ports.length > 1) errors[`${at}.name`] ??= 'Required when there are several ports'
    else if (name) {
      const bad = labelNameError(name)
      if (bad) errors[`${at}.name`] ??= bad
      else if (names.has(name)) errors[`${at}.name`] ??= 'Used twice'
      names.add(name)
    }
    if (typeof port.targetPort === 'string') {
      const bad = portNameError(port.targetPort)
      if (bad) errors[`${at}.targetPort`] ??= bad
    }
    if (typeof port.port === 'number') {
      const pair = `${port.port}/${typeof port.protocol === 'string' ? port.protocol : 'TCP'}`
      if (pairs.has(pair)) errors[at] ??= `Port ${pair} is used twice`
      pairs.add(pair)
    }
  })
  if (type === 'ExternalName') {
    const external = String(getAt(object, ['spec', 'externalName']) ?? '').trim()
    if (!external) errors['spec.externalName'] = 'Required'
    else {
      const bad = subdomainNameError(external.replace(/\.$/, ''))
      if (bad) errors['spec.externalName'] = bad
    }
  }
  return errors
}

/** A hint when an ExternalName looks like an IP address: it is a DNS name, the alias would not resolve. */
export function externalNameHint(object: ServiceObject): string | null {
  const external = String(getAt(object, ['spec', 'externalName']) ?? '')
  return looksLikeIPv4(external) ? 'This is an IP address; ExternalName takes a DNS name.' : null
}

// ─── where a server error lands ──────────────────────────────────────────────

const SPEC_FIELDS = ['', 'type', 'selector', 'ports', 'sessionAffinity', 'externalTrafficPolicy', 'externalName']
// A Headless Service's cluster IPs are its type's; another's are Other fields (they show their own errors).
const HEADLESS_FIELDS = ['clusterIP', 'clusterIPs', 'clusterIPs.*']
const PORT_FIELDS = ['', 'name', 'port', 'targetPort', 'protocol', 'appProtocol', 'nodePort']

/** Every field, row and list the page draws, with the spec (the anchor of Other fields) itself. */
export function serviceTargets<Tab extends string>(object: ServiceObject, tab: Tab): DocTarget<Tab>[] {
  const out: DocTarget<Tab>[] = []
  pushTargets(out, object, SPEC, SPEC_FIELDS, tab)
  if (serviceTypeOf(object) === 'Headless') pushTargets(out, object, SPEC, HEADLESS_FIELDS, tab)
  pushTargets(out, object, ['spec', 'ports'], PORT_FIELDS.map(field => (field ? `*.${field}` : '*')), tab)
  return out
}

// ─── filled from a workload ──────────────────────────────────────────────────

export interface WorkloadPort {
  name?: string
  port: number
  targetPort: number | string
  protocol: string
}

/** What a Service needs of a workload (reduced at read: the pod template is not kept). */
export interface WorkloadFacts {
  selector: Record<string, string>
  /** The selector has matchExpressions: a Service cannot take them. */
  hasExpressions: boolean
  ports: WorkloadPort[]
  /** A StatefulSet's governing Service name. */
  serviceName?: string
}

interface ContainerPort {
  name?: unknown
  containerPort?: unknown
  protocol?: unknown
}

/**
 * A workload's selector and the ports its containers declare (sidecars too:
 * init containers that keep running). A port is taken once per (port,
 * protocol). The target is the port's name only when that name and protocol
 * are one port in the pod: EndpointSlices resolve a name to the first match,
 * so an ambiguous one would send the traffic elsewhere; otherwise the number.
 * Service port names follow the container's, or port-<number>, made unique.
 */
export function workloadFacts(object: Record<string, unknown>): WorkloadFacts {
  const matchLabels = getAt(object, ['spec', 'selector', 'matchLabels'])
  const expressions = getAt(object, ['spec', 'selector', 'matchExpressions'])
  const pod = getAt(object, ['spec', 'template', 'spec']) as Record<string, unknown> | undefined
  const containers = [
    ...(Array.isArray(pod?.containers) ? pod.containers : []),
    ...(Array.isArray(pod?.initContainers) ? pod.initContainers.filter(c => c?.restartPolicy === 'Always') : []),
  ] as { ports?: ContainerPort[] }[]
  const all = containers.flatMap(container => (Array.isArray(container.ports) ? container.ports : []))
    .filter(port => typeof port.containerPort === 'number')
  const protocolOf = (port: ContainerPort) => (typeof port.protocol === 'string' ? port.protocol : 'TCP')
  const nameCount = new Map<string, number>()
  for (const port of all) {
    if (typeof port.name === 'string' && port.name) {
      const key = `${port.name}/${protocolOf(port)}`
      nameCount.set(key, (nameCount.get(key) ?? 0) + 1)
    }
  }
  const seen = new Set<string>()
  const names = new Set<string>()
  const ports: WorkloadPort[] = []
  for (const port of all) {
    const number = port.containerPort as number
    const protocol = protocolOf(port)
    if (seen.has(`${number}/${protocol}`)) continue
    seen.add(`${number}/${protocol}`)
    const named = typeof port.name === 'string' && port.name ? port.name : ''
    const target = named && nameCount.get(`${named}/${protocol}`) === 1 ? named : number
    let name = named || `port-${number}`
    for (let n = 2; names.has(name); n++) name = `${named || `port-${number}`}-${n}`
    names.add(name)
    ports.push({ name, port: number, targetPort: target, protocol })
  }
  const serviceName = getAt(object, ['spec', 'serviceName'])
  return {
    selector: typeof matchLabels === 'object' && matchLabels !== null ? { ...(matchLabels as Record<string, string>) } : {},
    hasExpressions: Array.isArray(expressions) && expressions.length > 0,
    ports,
    serviceName: typeof serviceName === 'string' && serviceName ? serviceName : undefined,
  }
}

/**
 * What a fill from these facts would replace that was entered: the selector
 * (always written), the ports (only when the workload declares some).
 */
export function fillReplaces(object: ServiceObject, facts: WorkloadFacts): { selector: boolean; ports: boolean } {
  const selector = getAt(object, ['spec', 'selector'])
  return {
    selector: typeof selector === 'object' && selector !== null && Object.keys(selector).length > 0,
    ports: facts.ports.length > 0 && portsOf(object).some(port => Object.keys(port).length > 0),
  }
}

/** Writes a workload's selector and ports (replacing the ports entered). */
export function applyFill(doc: FormDoc, facts: WorkloadFacts): void {
  writeValue(doc, ['spec', 'selector'], Object.keys(facts.selector).length > 0 ? facts.selector : undefined)
  if (facts.ports.length === 0) return
  // Removed first: the old rows' drafts, shown fields and errors go with them.
  removeField(doc, ['spec', 'ports'])
  const ports = facts.ports.map(port => {
    const out: Record<string, unknown> = { name: port.name, port: port.port }
    // TCP and a targetPort equal to the port are the server's defaults.
    if (port.protocol !== 'TCP') out.protocol = port.protocol
    if (port.targetPort !== port.port) out.targetPort = port.targetPort
    return out
  })
  writeValue(doc, ['spec', 'ports'], ports)
}
