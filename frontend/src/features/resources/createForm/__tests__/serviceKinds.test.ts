/**
 * serviceKinds.test.ts — the Service page's rules: the type read from the
 * object (Headless is ClusterIP + None), what a switch removes and what it
 * reports as entered, what Other fields may show per type, the checks before
 * any call (ports, names, pairs, targetPort names, ExternalName), where a
 * server error lands, the fill from a workload (selector, sidecars, one port
 * per pair, a name target only when unambiguous, unique names), and the name
 * rules the page uses (Service name by version, hosts, port names).
 */
import { describe, it, expect } from 'vitest'
import {
  applyFill, droppedBySwitch, fillReplaces, initialService, pruneRefused, serviceChecks, serviceSpecOwned, serviceTargets,
  serviceTypeOf, setServiceType, workloadFacts,
} from '../serviceKinds'
import { createDoc, writeText } from '../formDoc'
import { hostNameError, portNameError, serviceNameError, subdomainNameError } from '../objectNames'
import { getAt, longestCovering } from '../objectPath'
import { isOwnedPath } from '../schemaView'

const service = (spec: Record<string, unknown>) => ({ apiVersion: 'v1', kind: 'Service', metadata: {}, spec })

describe('Service types', () => {
  it('reads the type, Headless being ClusterIP without a cluster IP', () => {
    expect(serviceTypeOf(service({}))).toBe('ClusterIP')
    expect(serviceTypeOf(service({ clusterIP: 'None' }))).toBe('Headless')
    expect(serviceTypeOf(service({ type: 'LoadBalancer' }))).toBe('LoadBalancer')
  })

  it('a switch removes what the type refuses and reports only what was entered', () => {
    const object = service({
      type: 'LoadBalancer', externalTrafficPolicy: 'Local', healthCheckNodePort: 31000, loadBalancerClass: 'x',
      selector: { app: 'web' }, ports: [{ port: 80, nodePort: 30080 }],
    })
    expect(droppedBySwitch(object, 'ClusterIP')).toEqual([
      'spec.externalTrafficPolicy', 'spec.healthCheckNodePort', 'spec.loadBalancerClass', 'spec.ports[0].nodePort',
    ])
    expect(droppedBySwitch(object, 'ExternalName')).toContain('spec.selector')
    const doc = createDoc(object)
    setServiceType(doc, 'Headless')
    expect(doc.object.spec).toEqual({ type: 'ClusterIP', clusterIP: 'None', selector: { app: 'web' }, ports: [{ port: 80 }] })
    expect(droppedBySwitch(doc.object, 'Headless')).toEqual([])
    setServiceType(doc, 'ClusterIP')
    expect(getAt(doc.object, ['spec', 'clusterIP'])).toBeUndefined()
  })

  it('Headless and ExternalName drop the empty port row a new Service starts with; the others get it back', () => {
    const doc = createDoc(initialService('a'))
    setServiceType(doc, 'ExternalName')
    expect(doc.object.spec).toEqual({ type: 'ExternalName' })
    setServiceType(doc, 'ClusterIP')
    expect(doc.object.spec).toEqual({ type: 'ClusterIP', ports: [{}] })
    // Text not valid yet in the row is not lost.
    writeText(doc, ['spec', 'ports', 0, 'port'], 'integer', '8o')
    setServiceType(doc, 'Headless')
    expect(getAt(doc.object, ['spec', 'ports'])).toEqual([{}])
  })

  it('a switch to Headless reports a static cluster IP it replaces', () => {
    const object = service({ clusterIP: '10.43.0.50', clusterIPs: ['10.43.0.50'] })
    expect(droppedBySwitch(object, 'Headless')).toEqual(['spec.clusterIP', 'spec.clusterIPs'])
  })

  it('a health check port needs LoadBalancer with policy Local; affinity None takes no config', () => {
    const doc = createDoc(service({
      type: 'LoadBalancer', externalTrafficPolicy: 'Cluster', healthCheckNodePort: 31000,
      sessionAffinity: 'None', sessionAffinityConfig: { clientIP: { timeoutSeconds: 10 } },
    }))
    pruneRefused(doc)
    expect(doc.object.spec).toEqual({ type: 'LoadBalancer', externalTrafficPolicy: 'Cluster', sessionAffinity: 'None' })
  })

  it('Other fields never offer what the type refuses', () => {
    const owned = serviceSpecOwned(service({ type: 'ClusterIP' }))
    for (const field of ['loadBalancerClass', 'externalTrafficPolicy', 'healthCheckNodePort', 'sessionAffinityConfig']) {
      expect(isOwnedPath(owned, [field]), field).toBe(true)
    }
    expect(isOwnedPath(owned, ['clusterIP'])).toBe(false)
    expect(isOwnedPath(serviceSpecOwned(service({ clusterIP: 'None' })), ['clusterIP'])).toBe(true)
    const lb = serviceSpecOwned(service({ type: 'LoadBalancer', externalTrafficPolicy: 'Local' }))
    expect(isOwnedPath(lb, ['loadBalancerClass'])).toBe(false)
    expect(isOwnedPath(lb, ['healthCheckNodePort'])).toBe(false)
    expect(isOwnedPath(serviceSpecOwned(service({ type: 'ExternalName' })), ['ipFamilies'])).toBe(true)
  })
})

describe('Service checks', () => {
  it('needs a port but for Headless and ExternalName', () => {
    expect(serviceChecks(service({}))['spec.ports']).toBe('Add a port')
    expect(serviceChecks(service({ clusterIP: 'None' }))['spec.ports']).toBeUndefined()
    expect(serviceChecks(service({ type: 'ExternalName', externalName: 'db.example.com' }))).toEqual({})
  })

  it('names ports when there are several, as unique DNS labels; a pair once; named targets as port names', () => {
    const errors = serviceChecks(service({
      ports: [
        { port: 53, protocol: 'UDP', name: 'dns' }, { port: 53, name: 'dns' }, { port: 80 },
        { port: 80, protocol: 'TCP', name: 'Web', targetPort: 'http--x' }, {},
      ],
    }))
    expect(errors).toEqual({
      'spec.ports[1].name': 'Used twice',
      'spec.ports[2].name': 'Required when there are several ports',
      'spec.ports[3].name': 'Lowercase letters, digits and "-"; starts and ends with a letter or digit',
      'spec.ports[3].targetPort': 'No "-" at the start or end, no "--"',
      'spec.ports[3]': 'Port 80/TCP is used twice',
      'spec.ports[4].name': 'Required when there are several ports',
      'spec.ports[4].port': 'Required',
    })
  })

  it('takes an ExternalName as a DNS name with one trailing dot', () => {
    expect(serviceChecks(service({ type: 'ExternalName', externalName: 'db.example.com.' }))).toEqual({})
    expect(serviceChecks(service({ type: 'ExternalName' }))['spec.externalName']).toBe('Required')
    expect(serviceChecks(service({ type: 'ExternalName', externalName: 'a..b' }))['spec.externalName']).toContain('Lowercase')
  })

  it('puts server causes on the page’s fields and rows', () => {
    const object = service({ ports: [{ port: 80 }, { port: 443 }] })
    const targets = serviceTargets(object, 'main')
    const land = (cause: string) => longestCovering(targets, cause)?.path
    expect(land('spec.ports[1].nodePort')).toBe('spec.ports[1].nodePort')
    expect(land('spec.ports[1]')).toBe('spec.ports[1]')
    // Another type's cluster IPs are Other fields: their causes land there, or on the spec above them.
    expect(land('spec.clusterIPs[0]')).toBe('spec')
    expect(land('spec.selector[app]')).toBe('spec.selector')
    expect(land('spec.LoadBalancerSourceRanges')).toBe('spec')
    const headless = serviceTargets(service({ clusterIP: 'None', clusterIPs: ['None'] }), 'main')
    expect(longestCovering(headless, 'spec.clusterIPs[0]')?.path).toBe('spec.clusterIPs[0]')
  })
})

describe('fill from a workload', () => {
  const deployment = {
    spec: {
      selector: { matchLabels: { app: 'web' }, matchExpressions: [{ key: 'tier', operator: 'Exists' }] },
      template: {
        spec: {
          containers: [
            { ports: [{ name: 'http', containerPort: 8080 }, { name: 'metrics', containerPort: 9090 }, { containerPort: 53, protocol: 'UDP' }] },
            { ports: [{ name: 'http', containerPort: 8080 }] },
          ],
          initContainers: [
            { restartPolicy: 'Always', ports: [{ name: 'metrics', containerPort: 9091 }] },
            { ports: [{ name: 'setup', containerPort: 7000 }] },
          ],
        },
      },
    },
  }

  it('takes the selector and one port per pair, sidecars too; a name target only when unambiguous', () => {
    const facts = workloadFacts(deployment)
    expect(facts.selector).toEqual({ app: 'web' })
    expect(facts.hasExpressions).toBe(true)
    expect(facts.ports).toEqual([
      { name: 'http', port: 8080, targetPort: 8080, protocol: 'TCP' },
      { name: 'metrics', port: 9090, targetPort: 9090, protocol: 'TCP' },
      { name: 'port-53', port: 53, targetPort: 53, protocol: 'UDP' },
      { name: 'metrics-2', port: 9091, targetPort: 9091, protocol: 'TCP' },
    ])
  })

  it('targets a port by name when only one port in the pod has it', () => {
    const facts = workloadFacts({ spec: { template: { spec: { containers: [{ ports: [{ name: 'http', containerPort: 8080 }] }] } } } })
    expect(facts.ports).toEqual([{ name: 'http', port: 8080, targetPort: 'http', protocol: 'TCP' }])
  })

  it('replaces the ports and the selector; knows when that would replace something entered', () => {
    const facts = workloadFacts({
      spec: { selector: { matchLabels: { app: 'web' } }, template: { spec: { containers: [{ ports: [{ name: 'http', containerPort: 8080 }, { containerPort: 53, protocol: 'UDP' }] }] } } },
    })
    const doc = createDoc(initialService('a'))
    expect(fillReplaces(doc.object, facts)).toEqual({ selector: false, ports: false })
    writeText(doc, ['spec', 'ports', 0, 'port'], 'integer', 'x')
    expect(fillReplaces(doc.object, facts).ports).toBe(false)
    writeText(doc, ['spec', 'ports', 0, 'port'], 'integer', '81')
    expect(fillReplaces(doc.object, facts).ports).toBe(true)
    // A workload without ports leaves the ports: nothing of them is replaced.
    expect(fillReplaces(doc.object, { ...facts, ports: [] }).ports).toBe(false)
    applyFill(doc, facts)
    expect(doc.object.spec).toEqual({
      type: 'ClusterIP', selector: { app: 'web' },
      ports: [{ name: 'http', port: 8080, targetPort: 'http' }, { name: 'port-53', port: 53, protocol: 'UDP' }],
    })
    expect(doc.drafts.size).toBe(0)
  })
})

describe('name rules', () => {
  it('a Service name is a DNS label from 1.36, before it also starts with a letter', () => {
    expect(serviceNameError('1web', true)).toBeNull()
    expect(serviceNameError('1web', false)).toBe('Must start with a letter on this cluster version')
    expect(serviceNameError('web.a', true)).toContain('Lowercase')
  })

  it('a DNS subdomain is checked label by label', () => {
    expect(subdomainNameError('a.b-c.d')).toBeNull()
    for (const bad of ['a..b', 'a.-b', '-a', 'a.', 'A']) expect(subdomainNameError(bad), bad).not.toBeNull()
  })

  it('an Ingress host is a DNS name or a wildcard one, not an IP or a port', () => {
    expect(hostNameError('app.example.com')).toBeNull()
    expect(hostNameError('*.example.com')).toBeNull()
    expect(hostNameError('10.0.0.1')).toContain('not an IP')
    expect(hostNameError('app.example.com:80')).toContain('not an IP address or a port')
    expect(hostNameError('a.*.example.com')).toContain('first label')
  })

  it('a port name is IANA_SVC_NAME', () => {
    expect(portNameError('http')).toBeNull()
    expect(portNameError('8080')).toBe('Needs at least one letter')
    expect(portNameError('-http')).toContain('No "-"')
    expect(portNameError('a'.repeat(16))).toBe('At most 15 characters')
    expect(portNameError('Http')).toBe('Lowercase letters, digits and "-"')
  })
})
