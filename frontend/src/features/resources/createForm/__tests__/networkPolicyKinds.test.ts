/**
 * networkPolicyKinds.test.ts — the NetworkPolicy page's rules: CIDRs (IPv4,
 * IPv6 short forms, a bare address, bits past the prefix, leading zeros, an
 * exception strictly inside), the three states of a direction read from the
 * object and set on it ("Allow all" as [{}], no direction refused), peer
 * variants keeping the selector they share, the checks by field path, what
 * stays empty in the manifest, and the DNS warning case by case with "Allow
 * DNS" added once.
 */
import { describe, it, expect } from 'vitest'
import { reactive } from 'vue'
import { cidrHint, formatIp, isAnyAddress, parseCidr, parseIp, strictlyInside, type Cidr } from '../cidr'
import { createDoc, readRows, writeRows, type FormDoc } from '../formDoc'
import { getAt } from '../objectPath'
import { pruneObject } from '../objectBuild'
import {
  addRule, allowAll, allowDns, allowsAll, directionState, dnsWarning, initialNetworkPolicy, networkPolicyChecks,
  networkPolicyKeep, peerKindOf, policyTypesOf, setDirectionState, setPeerKind,
} from '../networkPolicyKinds'

const cidr = (text: string): Cidr => {
  const parsed = parseCidr(text)
  if (!parsed.ok) throw new Error(parsed.error)
  return parsed.cidr
}

function newDoc(spec: Record<string, unknown> = {}): FormDoc {
  const object = initialNetworkPolicy('team-a')
  object.spec = { ...(object.spec as object), ...spec }
  return reactive(createDoc(object)) as FormDoc
}

describe('cidr', () => {
  it('parses IPv4 and IPv6, short forms and an IPv4 tail', () => {
    expect(parseIp('10.1.2.3')).toEqual({ family: 4, address: 0x0a010203n })
    expect(parseIp('::')).toEqual({ family: 6, address: 0n })
    expect(parseIp('2001:db8::1')).toEqual({ family: 6, address: (0x20010db8n << 96n) | 1n })
    expect(parseIp('::ffff:1.2.3.4')).toEqual({ family: 6, address: (0xffffn << 32n) | 0x01020304n })
    expect(parseIp('1:2:3:4:5:6:7:8')).toMatchObject({ family: 6 })
    for (const bad of ['10.1.2', '256.0.0.1', '1::2::3', '1:2:3:4:5:6:7:8:9', '1.2.3.4::', 'fe80::1%eth0', 'abcde::1']) {
      expect(typeof parseIp(bad)).toBe('string')
    }
  })

  it('refuses a bare address, a prefix out of range and leading zeros', () => {
    expect(parseCidr('10.1.2.3')).toEqual({ ok: false, error: 'Add a prefix length: 10.1.2.3/32 for this one address' })
    expect(parseCidr('2001:db8::1')).toEqual({ ok: false, error: 'Add a prefix length: 2001:db8::1/128 for this one address' })
    expect(parseCidr('10.0.0.0/33')).toEqual({ ok: false, error: 'The prefix length is 0 to 32' })
    expect(parseCidr('10.0.0.0/08')).toEqual({ ok: false, error: 'The prefix length is 0 to 32' })
    expect(parseCidr('010.0.0.0/8')).toEqual({ ok: false, error: 'No leading zeros in an IPv4 address' })
    expect(parseCidr(' 10.0.0.0/8 ')).toMatchObject({ ok: true })
  })

  it('hints at the network or the one address when bits are past the prefix', () => {
    expect(cidrHint('10.1.2.3/16')).toBe('Did you mean 10.1.0.0/16 or 10.1.2.3/32?')
    expect(cidrHint('2001:db8::1/64')).toBe('Did you mean 2001:db8::/64 or 2001:db8::1/128?')
    expect(cidrHint('10.1.0.0/16')).toBeNull()
    expect(cidrHint('nonsense')).toBeNull()
  })

  it('formats IPv6 short (the longest zero run, the first of equal ones)', () => {
    expect(formatIp(6, 0n)).toBe('::')
    expect(formatIp(6, (1n << 112n) | 1n)).toBe('1::1')
    expect(formatIp(6, (1n << 112n) | (1n << 64n) | 1n)).toBe('1:0:0:1::1')
    expect(formatIp(6, (1n << 112n) | (2n << 96n) | (3n << 80n) | (4n << 64n) | (5n << 48n) | (6n << 32n) | (7n << 16n) | 8n)).toBe('1:2:3:4:5:6:7:8')
  })

  it('takes an exception only strictly inside its block', () => {
    expect(strictlyInside(cidr('10.1.2.0/24'), cidr('10.0.0.0/8'))).toBe(true)
    expect(strictlyInside(cidr('10.0.0.0/8'), cidr('10.0.0.0/8'))).toBe(false)
    expect(strictlyInside(cidr('11.0.0.0/16'), cidr('10.0.0.0/8'))).toBe(false)
    expect(strictlyInside(cidr('2001:db8::/64'), cidr('10.0.0.0/8'))).toBe(false)
    expect(isAnyAddress('0.0.0.0/0')).toBe(true)
    expect(isAnyAddress('::/0')).toBe(true)
    expect(isAnyAddress('10.0.0.0/8')).toBe(false)
  })
})

describe('directions', () => {
  it('reads the three states from the object, and the server default without policyTypes', () => {
    const doc = newDoc({ policyTypes: ['Ingress', 'Egress'], egress: [{ to: [] }] })
    expect(directionState(doc.object, 'Ingress')).toBe('deny')
    expect(directionState(doc.object, 'Egress')).toBe('allow')
    expect(policyTypesOf({ spec: {} })).toEqual(['Ingress'])
    expect(policyTypesOf({ spec: { egress: [{}] } })).toEqual(['Ingress', 'Egress'])
    expect(directionState({ spec: { policyTypes: ['Egress'] } }, 'Ingress')).toBe('open')
  })

  it('sets a state: allow starts a rule, deny and open remove the rules', () => {
    const doc = newDoc()
    setDirectionState(doc, 'Egress', 'allow')
    expect(doc.object.spec).toMatchObject({ policyTypes: ['Ingress', 'Egress'], egress: [{ to: [{ podSelector: {} }] }] })
    setDirectionState(doc, 'Egress', 'deny')
    expect(doc.object.spec).toEqual({ podSelector: {}, policyTypes: ['Ingress', 'Egress'] })
    setDirectionState(doc, 'Ingress', 'open')
    expect((doc.object.spec as { policyTypes: unknown }).policyTypes).toEqual(['Egress'])
  })

  it('writes "Allow all" as one empty rule, kept in the manifest', () => {
    const doc = newDoc()
    addRule(doc, 'Ingress')
    allowAll(doc, 'Ingress')
    expect(allowsAll(doc.object, 'Ingress')).toBe(true)
    expect(directionState(doc.object, 'Ingress')).toBe('allow')
    expect(pruneObject(doc.object, path => networkPolicyKeep(path)).spec).toEqual({
      podSelector: {}, policyTypes: ['Ingress'], ingress: [{}],
    })
  })

  it('refuses no direction at all, and keeps it in the manifest', () => {
    const doc = newDoc()
    setDirectionState(doc, 'Ingress', 'open')
    expect(networkPolicyChecks(doc.object)).toEqual({ 'spec.policyTypes': 'Choose at least one direction' })
    expect(pruneObject(doc.object, path => networkPolicyKeep(path)).spec).toEqual({ podSelector: {}, policyTypes: [] })
  })
})

describe('peers', () => {
  const peer = ['spec', 'ingress', 0, 'from', 0]

  const peerOf = (doc: FormDoc) => getAt(doc.object, peer)

  it('keeps the selector two variants share, and drops the other with its drafts', () => {
    const doc = newDoc({ ingress: [{ from: [{ podSelector: {} }] }] })
    writeRows(doc, [...peer, 'podSelector', 'matchLabels'], [{ id: 1, key: 'app', value: 'web' }, { id: 2, key: '', value: '' }])
    setPeerKind(doc, peer, 'podsInNamespaces')
    expect(peerOf(doc)).toEqual({ podSelector: { matchLabels: { app: 'web' } }, namespaceSelector: {} })
    expect(peerKindOf(peerOf(doc))).toBe('podsInNamespaces')
    // Pods in namespaces → pods keeps the pod selector, its rows too.
    setPeerKind(doc, peer, 'pods')
    expect(peerOf(doc)).toEqual({ podSelector: { matchLabels: { app: 'web' } } })
    expect(readRows(doc, [...peer, 'podSelector', 'matchLabels'])).toHaveLength(2)
    // Namespaces ↔ pods in namespaces keeps the namespace selector.
    setPeerKind(doc, peer, 'namespaces')
    expect(peerOf(doc)).toEqual({ namespaceSelector: {} })
    expect(doc.drafts.size).toBe(0)
    writeRows(doc, [...peer, 'namespaceSelector', 'matchLabels'], [{ id: 3, key: 'team', value: 'a' }])
    setPeerKind(doc, peer, 'podsInNamespaces')
    expect(peerOf(doc)).toEqual({ namespaceSelector: { matchLabels: { team: 'a' } }, podSelector: {} })
    setPeerKind(doc, peer, 'namespaces')
    expect(peerOf(doc)).toEqual({ namespaceSelector: { matchLabels: { team: 'a' } } })
    setPeerKind(doc, peer, 'ipBlock')
    expect(peerOf(doc)).toEqual({ ipBlock: {} })
    expect(doc.drafts.size).toBe(0)
  })

  it('keeps empty selectors and a chosen IP block in the manifest', () => {
    const object = { spec: { podSelector: {}, policyTypes: ['Ingress'], ingress: [{ from: [{ namespaceSelector: {}, podSelector: {} }, { ipBlock: {} }] }] } }
    expect(pruneObject(object, path => networkPolicyKeep(path))).toEqual(object)
  })
})

describe('checks', () => {
  it('names each problem where it is', () => {
    const object = {
      spec: {
        podSelector: { matchExpressions: [{ key: 'tier', operator: 'In' }] },
        policyTypes: ['Ingress', 'Egress'],
        ingress: [{
          from: [{}, { ipBlock: { cidr: '10.0.0.0/8', except: ['10.1.0.0/16', '11.0.0.0/16'] } }, { ipBlock: {} }, { ipBlock: { cidr: '10.0.0.1' } }],
          ports: [{ port: 'Bad_Name' }, { port: 'http', endPort: 90 }, { port: 100, endPort: 90 }, { port: 80, endPort: 90 }],
        }],
        egress: [{ to: [{ podSelector: {}, ipBlock: { cidr: '0.0.0.0/0' } }] }],
      },
    }
    expect(networkPolicyChecks(object)).toEqual({
      'spec.podSelector.matchExpressions[0].values': 'Required for In and NotIn',
      'spec.ingress[0].from[0]': 'Choose pods, namespaces or an IP block',
      'spec.ingress[0].from[1].ipBlock.except': '11.0.0.0/16: must lie inside the block, with a longer prefix',
      'spec.ingress[0].from[2].ipBlock.cidr': 'Required',
      'spec.ingress[0].from[3].ipBlock.cidr': 'Add a prefix length: 10.0.0.1/32 for this one address',
      'spec.ingress[0].ports[0].port': 'Lowercase letters, digits and "-"',
      'spec.ingress[0].ports[1].endPort': 'A range needs a port number as its start',
      'spec.ingress[0].ports[2].endPort': 'Must be at least the port',
      'spec.egress[0].to[0]': 'An IP block takes no selectors',
    })
  })
})

describe('DNS', () => {
  const egress = (rules: unknown[]) => ({ spec: { podSelector: {}, policyTypes: ['Egress'], egress: rules } })
  const kubeSystem = { namespaceSelector: { matchLabels: { 'kubernetes.io/metadata.name': 'kube-system' } } }

  it('warns only where egress is restricted', () => {
    expect(dnsWarning({ spec: { podSelector: {}, policyTypes: ['Ingress'] } })).toBe(false)
    expect(dnsWarning(egress([]))).toBe(true)
  })

  it('takes ports: none, UDP 53, a UDP range over 53, UDP without a number', () => {
    expect(dnsWarning(egress([{}]))).toBe(false)
    expect(dnsWarning(egress([{ ports: [{ protocol: 'UDP', port: 53 }] }]))).toBe(false)
    expect(dnsWarning(egress([{ ports: [{ protocol: 'UDP', port: 50, endPort: 60 }] }]))).toBe(false)
    expect(dnsWarning(egress([{ ports: [{ protocol: 'UDP' }] }]))).toBe(false)
  })

  it('does not take TCP only, 53 without a protocol, a range missing 53', () => {
    expect(dnsWarning(egress([{ ports: [{ protocol: 'TCP', port: 53 }] }]))).toBe(true)
    expect(dnsWarning(egress([{ ports: [{ port: 53 }] }]))).toBe(true)
    expect(dnsWarning(egress([{ ports: [{ protocol: 'UDP', port: 54, endPort: 60 }] }]))).toBe(true)
  })

  it('says nothing about a named UDP port it cannot read, but a named TCP port is no DNS', () => {
    expect(dnsWarning(egress([{ ports: [{ protocol: 'UDP', port: 'dns' }] }]))).toBe(false)
    expect(dnsWarning(egress([{ ports: [{ protocol: 'TCP', port: 'https' }] }]))).toBe(true)
    expect(dnsWarning(egress([{ ports: [{ port: 'https' }] }]))).toBe(true)
  })

  it('takes destinations: anywhere, every namespace, kube-system by name, every address', () => {
    const udp = { ports: [{ protocol: 'UDP', port: 53 }] }
    expect(dnsWarning(egress([{ ...udp, to: [{ namespaceSelector: {} }] }]))).toBe(false)
    expect(dnsWarning(egress([{ ...udp, to: [kubeSystem] }]))).toBe(false)
    expect(dnsWarning(egress([{ ...udp, to: [{ ...kubeSystem, podSelector: {} }] }]))).toBe(false)
    expect(dnsWarning(egress([{ ...udp, to: [{ ipBlock: { cidr: '0.0.0.0/0' } }] }]))).toBe(false)
    expect(dnsWarning(egress([{ ...udp, to: [{ ipBlock: { cidr: '::/0' } }] }]))).toBe(false)
  })

  it('does not take this namespace\'s pods, a narrower pod selector or a narrower block', () => {
    const udp = { ports: [{ protocol: 'UDP', port: 53 }] }
    expect(dnsWarning(egress([{ ...udp, to: [{ podSelector: {} }] }]))).toBe(true)
    expect(dnsWarning(egress([{ ...udp, to: [{ ...kubeSystem, podSelector: { matchLabels: { app: 'x' } } }] }]))).toBe(true)
    expect(dnsWarning(egress([{ ...udp, to: [{ ipBlock: { cidr: '10.0.0.0/8' } }] }]))).toBe(true)
  })

  it('adds the DNS rule once, restricting egress when it was not', () => {
    const doc = newDoc()
    allowDns(doc)
    allowDns(doc)
    expect(doc.object.spec).toEqual({
      podSelector: {}, policyTypes: ['Ingress', 'Egress'],
      egress: [{ ports: [{ protocol: 'UDP', port: 53 }, { protocol: 'TCP', port: 53 }] }],
    })
    expect(dnsWarning(doc.object)).toBe(false)
  })
})
