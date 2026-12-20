/**
 * ingressKinds.ts — the Ingress create page's rules: a new Ingress, a
 * backend as a Service or a resource (one of the two, never both), the
 * checks before any call, where a server error lands, and the hints the page
 * shows. Pure.
 *
 * The checks follow the API server's networking validation: a rule or a
 * default backend; a host is a DNS name or "*." and one, not an IP, no port;
 * a Prefix or Exact path starts with "/" and holds no "//", "/./", "/../",
 * "%2f" nor ends with "/.." or "/."; an ImplementationSpecific path starts
 * with "/" when set; a Service backend names a Service and one port, by
 * number or name; an ingressClassName is a DNS subdomain. One check the
 * server does not make: a rule without paths (the server takes a rule whose
 * empty http was left out, and routes nothing).
 */
import { getAt, toFieldPath, type Path } from './objectPath'
import { removeField, writeValue, type FormDoc } from './formDoc'
import { hostNameError, portNameError, serviceNameError, subdomainNameError } from './objectNames'

import { pushTargets } from './fieldPatterns'
import type { DocTarget } from '../composables/useCreateDoc'

type IngressObject = Record<string, unknown>

export const PATH_TYPES = [
  { value: 'Prefix', label: 'Prefix' },
  { value: 'Exact', label: 'Exact' },
  { value: 'ImplementationSpecific', label: 'Controller-specific' },
] as const

/** A new path: the whole site, to a Service. */
export function newPath(): Record<string, unknown> {
  return { path: '/', pathType: 'Prefix', backend: { service: {} } }
}

/** A new rule: any host, one path. */
export function newRule(): Record<string, unknown> {
  return { http: { paths: [newPath()] } }
}

/** A new Ingress: one rule with one path. */
export function initialIngress(namespace: string): IngressObject {
  return {
    apiVersion: 'networking.k8s.io/v1', kind: 'Ingress', metadata: namespace ? { namespace } : {},
    spec: { rules: [newRule()] },
  }
}

// ─── backends ────────────────────────────────────────────────────────────────

export type BackendKind = 'service' | 'resource'

/** Which kind a backend is: a resource when it holds one, a Service otherwise. */
export function backendKindOf(doc: FormDoc, path: Path): BackendKind {
  return getAt(doc.object, [...path, 'resource']) !== undefined ? 'resource' : 'service'
}

/** Switches a backend's kind: the other one goes (the server refuses both). */
export function setBackendKind(doc: FormDoc, path: Path, kind: BackendKind): void {
  removeField(doc, [...path, kind === 'service' ? 'resource' : 'service'])
  writeValue(doc, [...path, kind], {})
}

/** A backend port as the page edits it: one text, a number or a port name. */
export function backendPortText(object: IngressObject, path: Path): string {
  const port = getAt(object, [...path, 'service', 'port']) as { number?: unknown; name?: unknown } | undefined
  if (typeof port?.number === 'number') return String(port.number)
  return typeof port?.name === 'string' ? port.name : ''
}

/** Writes a backend port: digits as its number, anything else as its name; empty removes it. */
export function setBackendPort(doc: FormDoc, path: Path, text: string): void {
  const value = text.trim()
  const portPath = [...path, 'service', 'port']
  if (!value) writeValue(doc, portPath, undefined)
  else writeValue(doc, portPath, /^\d+$/.test(value) ? { number: Number(value) } : { name: value })
}

/** A Service's ports, as an Ingress backend offers them. */
export interface ServicePortFact {
  port: number
  name?: string
}

/** The ports of a Service object (reduced at read). */
export function servicePorts(object: Record<string, unknown>): ServicePortFact[] {
  const ports = getAt(object, ['spec', 'ports'])
  if (!Array.isArray(ports)) return []
  return ports.flatMap(port => (typeof port?.port === 'number'
    ? [{ port: port.port, ...(typeof port.name === 'string' && port.name ? { name: port.name } : {}) }]
    : []))
}

/** A warning when the backend's port is not one of its Service's: the server takes it, the controller answers 503. */
export function backendPortHint(ports: readonly ServicePortFact[] | null, text: string): string | null {
  if (!ports || !text) return null
  const found = /^\d+$/.test(text) ? ports.some(p => p.port === Number(text)) : ports.some(p => p.name === text)
  return found ? null : 'This Service has no such port: the controller will answer 503.'
}

// ─── checks ──────────────────────────────────────────────────────────────────

/** What is wrong with a path for its type, or null. */
export function pathError(path: string, pathType: unknown): string | null {
  if (pathType === 'ImplementationSpecific') return path && !path.startsWith('/') ? 'Must start with "/"' : null
  if (!path.startsWith('/')) return 'Must start with "/"'
  for (const bad of ['//', '/./', '/../', '%2f', '%2F']) if (path.includes(bad)) return `Must not contain "${bad}"`
  for (const bad of ['/..', '/.']) if (path.endsWith(bad)) return `Must not end with "${bad}"`
  return null
}

function list(value: unknown): Record<string, unknown>[] {
  return Array.isArray(value) ? value.map(item => (typeof item === 'object' && item !== null ? item as Record<string, unknown> : {})) : []
}

function backendChecks(object: IngressObject, at: Path, relaxedNames: boolean, errors: Record<string, string>): void {
  const field = (...rest: string[]) => toFieldPath([...at, ...rest])
  if (getAt(object, [...at, 'resource']) !== undefined) {
    for (const key of ['kind', 'name']) {
      if (!String(getAt(object, [...at, 'resource', key]) ?? '').trim()) errors[field('resource', key)] ??= 'Required'
    }
    return
  }
  const name = String(getAt(object, [...at, 'service', 'name']) ?? '').trim()
  if (!name) errors[field('service', 'name')] ??= 'Required'
  else {
    const bad = serviceNameError(name, relaxedNames)
    if (bad) errors[field('service', 'name')] ??= bad
  }
  const port = getAt(object, [...at, 'service', 'port']) as { name?: unknown; number?: unknown } | undefined
  if (!port) errors[field('service', 'port')] ??= 'Choose a port'
  else if (typeof port.number === 'number') {
    if (port.number < 1 || port.number > 65535) errors[field('service', 'port')] ??= 'Must be between 1 and 65535'
  } else if (typeof port.name === 'string') {
    const bad = portNameError(port.name)
    if (bad) errors[field('service', 'port')] ??= bad
  }
}

/** The checks before any call, by field path. relaxedNames: Service names as DNS labels (1.36+). */
export function ingressChecks(object: IngressObject, relaxedNames: boolean): Record<string, string> {
  const errors: Record<string, string> = {}
  const rules = list(getAt(object, ['spec', 'rules']))
  const defaultBackend = getAt(object, ['spec', 'defaultBackend'])
  if (rules.length === 0 && defaultBackend === undefined) errors.spec = 'Add a rule or a default backend'
  rules.forEach((rule, i) => {
    const host = typeof rule.host === 'string' ? rule.host : ''
    if (host) {
      const bad = hostNameError(host)
      if (bad) errors[`spec.rules[${i}].host`] = bad
    }
    const paths = list(getAt(rule, ['http', 'paths']))
    if (paths.length === 0) errors[`spec.rules[${i}].http.paths`] = 'Add a path'
    paths.forEach((path, j) => {
      const at = `spec.rules[${i}].http.paths[${j}]`
      if (!path.pathType) errors[`${at}.pathType`] = 'Required'
      const bad = pathError(typeof path.path === 'string' ? path.path : '', path.pathType)
      if (bad) errors[`${at}.path`] = bad
      backendChecks(object, ['spec', 'rules', i, 'http', 'paths', j, 'backend'], relaxedNames, errors)
    })
  })
  if (defaultBackend !== undefined) backendChecks(object, ['spec', 'defaultBackend'], relaxedNames, errors)
  // One error on the list, naming the host: the list field shows its own path only.
  list(getAt(object, ['spec', 'tls'])).forEach((tls, i) => {
    const hosts = Array.isArray(tls.hosts) ? tls.hosts : []
    for (const host of hosts) {
      const bad = typeof host === 'string' ? hostNameError(host, true) : null
      if (bad) {
        errors[`spec.tls[${i}].hosts`] ??= `${host}: ${bad}`
        break
      }
    }
  })
  const className = getAt(object, ['spec', 'ingressClassName'])
  if (typeof className === 'string' && className) {
    const bad = subdomainNameError(className)
    if (bad) errors['spec.ingressClassName'] = bad
    const annotation = getAt(object, ['metadata', 'annotations', 'kubernetes.io/ingress.class'])
    if (typeof annotation === 'string' && annotation !== className) {
      errors['metadata.annotations'] = `The annotation kubernetes.io/ingress.class names "${annotation}", the class is "${className}": they must match.`
    }
  }
  return errors
}

/** Whether two hosts can meet: equal, or one is "*.d" and the other one label under d. */
function hostsMeet(a: string, b: string): boolean {
  if (a === b) return true
  const under = (wildcard: string, host: string) =>
    wildcard.startsWith('*.') && host.endsWith(wildcard.slice(1)) && !host.slice(0, -wildcard.length + 1).includes('.')
  return under(a, b) || under(b, a)
}

/**
 * TLS hosts no rule serves: the certificate would cover a host nothing
 * routes. A rule without a host serves every host; wildcards match one label.
 */
export function tlsHostsOutsideRules(object: IngressObject): string[] {
  const rules = list(getAt(object, ['spec', 'rules']))
  if (rules.some(rule => typeof rule.host !== 'string' || rule.host === '')) return []
  const ruleHosts = rules.map(rule => rule.host as string)
  return list(getAt(object, ['spec', 'tls']))
    .flatMap(tls => (Array.isArray(tls.hosts) ? tls.hosts : []))
    .filter((host): host is string => typeof host === 'string' && host !== '' && !ruleHosts.some(rule => hostsMeet(rule, host)))
}

// ─── where a server error lands ──────────────────────────────────────────────

const BACKEND_FIELDS = [
  '', 'service', 'service.name', 'service.port', 'service.port.number', 'service.port.name',
  'resource', 'resource.apiGroup', 'resource.kind', 'resource.name',
]

/** Every field, row and list the page draws, the spec itself included ("a rule or a default backend"). */
export function ingressTargets<Tab extends string>(object: IngressObject, tab: Tab): DocTarget<Tab>[] {
  const out: DocTarget<Tab>[] = []
  pushTargets(out, object, ['spec'], ['', 'ingressClassName', 'rules', 'tls', 'defaultBackend'], tab)
  pushTargets(out, object, ['spec', 'rules'], ['*', '*.host', '*.http', '*.http.paths', '*.http.paths.*', '*.http.paths.*.path', '*.http.paths.*.pathType'], tab)
  pushTargets(out, object, ['spec', 'rules'], BACKEND_FIELDS.map(field => (field ? `*.http.paths.*.backend.${field}` : '*.http.paths.*.backend')), tab)
  pushTargets(out, object, ['spec', 'defaultBackend'], BACKEND_FIELDS, tab)
  // A host's own cause lands on its list, naming the row ("0: …"): the list field shows that path only.
  pushTargets(out, object, ['spec', 'tls'], ['*', '*.hosts', '*.secretName'], tab)
  return out
}
