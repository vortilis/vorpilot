/**
 * ingressKinds.test.ts — the Ingress page's rules: path checks per path type,
 * hosts (rules and TLS), a rule or a default backend, a rule with paths, a
 * backend as a Service (name by version, a port by number or name) or a
 * resource (one of the two), the class and its annotation, ports read from a
 * Service and the warning for one it lacks, TLS hosts no rule serves, and
 * where a server error lands.
 */
import { describe, it, expect } from 'vitest'
import {
  backendKindOf, backendPortHint, backendPortText, ingressChecks, ingressTargets, initialIngress, newRule, pathError,
  servicePorts, setBackendKind, setBackendPort, tlsHostsOutsideRules,
} from '../ingressKinds'
import { createDoc } from '../formDoc'
import { longestCovering } from '../objectPath'

const ingress = (spec: Record<string, unknown>, metadata: Record<string, unknown> = {}) =>
  ({ apiVersion: 'networking.k8s.io/v1', kind: 'Ingress', metadata, spec })

const path = (p: string, backend: Record<string, unknown> = { service: { name: 'web', port: { number: 80 } } }, pathType = 'Prefix') =>
  ({ path: p, pathType, backend })

describe('Ingress paths', () => {
  it('checks Prefix and Exact as the API server does; ImplementationSpecific only for its leading slash', () => {
    expect(pathError('/', 'Prefix')).toBeNull()
    expect(pathError('/api/v1', 'Exact')).toBeNull()
    expect(pathError('api', 'Prefix')).toBe('Must start with "/"')
    expect(pathError('', 'Exact')).toBe('Must start with "/"')
    for (const bad of ['/a//b', '/a/./b', '/a/../b', '/a%2fb', '/a%2Fb']) expect(pathError(bad, 'Prefix'), bad).toContain('Must not contain')
    expect(pathError('/a/..', 'Prefix')).toBe('Must not end with "/.."')
    expect(pathError('/a/.', 'Exact')).toBe('Must not end with "/."')
    expect(pathError('', 'ImplementationSpecific')).toBeNull()
    expect(pathError('/api/(.*)', 'ImplementationSpecific')).toBeNull()
    expect(pathError('api', 'ImplementationSpecific')).toBe('Must start with "/"')
  })
})

describe('Ingress checks', () => {
  it('a new Ingress needs its backend', () => {
    expect(ingressChecks(initialIngress('a'), true)).toEqual({
      'spec.rules[0].http.paths[0].backend.service.name': 'Required',
      'spec.rules[0].http.paths[0].backend.service.port': 'Choose a port',
    })
  })

  it('needs a rule or a default backend, and paths in a rule', () => {
    expect(ingressChecks(ingress({}), true)).toEqual({ spec: 'Add a rule or a default backend' })
    expect(ingressChecks(ingress({ rules: [{ host: 'a.example.com' }] }), true))
      .toEqual({ 'spec.rules[0].http.paths': 'Add a path' })
    expect(ingressChecks(ingress({ defaultBackend: { service: { name: 'web', port: { name: 'http' } } } }), true)).toEqual({})
  })

  it('checks hosts: rules refuse an IP, TLS takes one', () => {
    const errors = ingressChecks(ingress({
      rules: [{ host: '10.0.0.1', http: { paths: [path('/')] } }, { host: '*.example.com', http: { paths: [path('/')] } }],
      tls: [{ hosts: ['10.0.0.1', 'a..b', '*.example.com'] }],
    }), true)
    expect(errors).toEqual({
      'spec.rules[0].host': 'Must be a DNS name, not an IP address or a port',
      'spec.tls[0].hosts': 'a..b: Lowercase letters, digits, "-" and "."; starts and ends with a letter or digit',
    })
  })

  it('a Service port number is 1-65535', () => {
    const object = ingress({ rules: [{ http: { paths: [path('/', { service: { name: 'web', port: { number: 0 } } })] } }] })
    expect(ingressChecks(object, true)).toEqual({ 'spec.rules[0].http.paths[0].backend.service.port': 'Must be between 1 and 65535' })
  })

  it('a Service backend: its name by cluster version, a port name as a port name; a resource needs kind and name', () => {
    const object = ingress({
      rules: [{
        http: {
          paths: [
            path('/a', { service: { name: '1web', port: { name: 'HTTP' } } }),
            path('/b', { resource: { apiGroup: 'k8s.example.com' } }),
          ],
        },
      }],
    })
    expect(ingressChecks(object, false)).toEqual({
      'spec.rules[0].http.paths[0].backend.service.name': 'Must start with a letter on this cluster version',
      'spec.rules[0].http.paths[0].backend.service.port': 'Lowercase letters, digits and "-"',
      'spec.rules[0].http.paths[1].backend.resource.kind': 'Required',
      'spec.rules[0].http.paths[1].backend.resource.name': 'Required',
    })
    expect(ingressChecks(object, true)['spec.rules[0].http.paths[0].backend.service.name']).toBeUndefined()
  })

  it('the class annotation must match the class', () => {
    const object = ingress({ ingressClassName: 'nginx', rules: [{ http: { paths: [path('/')] } }] }, { annotations: { 'kubernetes.io/ingress.class': 'traefik' } })
    expect(ingressChecks(object, true)['metadata.annotations']).toContain('must match')
  })
})

describe('Ingress backends', () => {
  it('is a Service or a resource, never both', () => {
    const doc = createDoc(initialIngress('a'))
    const at = ['spec', 'rules', 0, 'http', 'paths', 0, 'backend']
    expect(backendKindOf(doc, at)).toBe('service')
    setBackendKind(doc, at, 'resource')
    expect(backendKindOf(doc, at)).toBe('resource')
    expect(Object.keys((doc.object.spec as { rules: { http: { paths: { backend: object }[] } }[] }).rules[0].http.paths[0].backend)).toEqual(['resource'])
  })

  it('writes a port as a number or a name', () => {
    const doc = createDoc(initialIngress('a'))
    const at = ['spec', 'rules', 0, 'http', 'paths', 0, 'backend']
    setBackendPort(doc, at, '8080')
    expect(backendPortText(doc.object, at)).toBe('8080')
    setBackendPort(doc, at, 'http')
    expect(backendPortText(doc.object, at)).toBe('http')
    setBackendPort(doc, at, '')
    expect(backendPortText(doc.object, at)).toBe('')
  })

  it('offers the Service’s ports and warns about one it lacks', () => {
    const ports = servicePorts({ spec: { ports: [{ port: 80, name: 'http' }, { port: 443 }] } })
    expect(ports).toEqual([{ port: 80, name: 'http' }, { port: 443 }])
    expect(backendPortHint(ports, '80')).toBeNull()
    expect(backendPortHint(ports, 'http')).toBeNull()
    expect(backendPortHint(ports, '8080')).toContain('503')
    expect(backendPortHint(null, '8080')).toBeNull()
  })

  it('points out TLS hosts no rule serves; a rule without a host serves all, wildcards one label', () => {
    expect(tlsHostsOutsideRules(ingress({ rules: [{ host: 'a.example.com' }], tls: [{ hosts: ['a.example.com', 'b.example.com'] }] })))
      .toEqual(['b.example.com'])
    expect(tlsHostsOutsideRules(ingress({ rules: [{}], tls: [{ hosts: ['a.example.com'] }] }))).toEqual([])
    expect(tlsHostsOutsideRules(ingress({ rules: [{ host: '*.example.com' }], tls: [{ hosts: ['a.example.com', 'a.b.example.com'] }] })))
      .toEqual(['a.b.example.com'])
    expect(tlsHostsOutsideRules(ingress({ rules: [{ host: 'a.example.com' }], tls: [{ hosts: ['*.example.com'] }] }))).toEqual([])
  })

  it('a new rule routes "/" by prefix to a Service', () => {
    expect(newRule()).toEqual({ http: { paths: [{ path: '/', pathType: 'Prefix', backend: { service: {} } }] } })
  })
})

describe('Ingress server errors', () => {
  it('land on the page’s fields, blocks and rows', () => {
    const object = ingress({ rules: [{ http: { paths: [path('/')] } }], tls: [{ hosts: ['a.example.com'] }], defaultBackend: { service: {} } })
    const targets = ingressTargets(object, 'main')
    const land = (cause: string) => longestCovering(targets, cause)?.path
    expect(land('spec')).toBe('spec')
    expect(land('spec.rules[0].http.paths[0].backend')).toBe('spec.rules[0].http.paths[0].backend')
    expect(land('spec.rules[0].http.paths[0].backend.service.port.number')).toBe('spec.rules[0].http.paths[0].backend.service.port.number')
    expect(land('spec.rules[0].http.paths')).toBe('spec.rules[0].http.paths')
    expect(land('spec.defaultBackend.service.name')).toBe('spec.defaultBackend.service.name')
    expect(land('spec.tls[0].hosts[0]')).toBe('spec.tls[0].hosts')
    expect(land('spec.ingressClassName')).toBe('spec.ingressClassName')
  })
})
