/**
 * networkPolicyKinds.ts — the NetworkPolicy create page's rules: the state of
 * each direction, the variants of a peer, ports, the checks before any call,
 * where a server error lands, what stays empty on purpose, and the DNS rule
 * egress usually needs. Pure, over the form's object.
 *
 * A direction's state is read from the object, never kept beside it: not in
 * policyTypes — not restricted here; in it without rules — deny all; with
 * rules — allow only these. policyTypes is always written: the server sets
 * Egress only when there are egress rules, so "deny all outgoing" needs it
 * said, and an empty policyTypes counts as unset (Ingress) — the form refuses
 * one with no direction instead. An object without policyTypes (YAML) reads
 * as the server would take it.
 *
 * The rules follow ValidateNetworkPolicySpec: a peer names pods, namespaces
 * (both at once mean pods in those namespaces) or an IP block, and an IP block
 * stands alone; an exception lies strictly inside its block; a port is a
 * number or an IANA name; endPort only with a number and not below it. Empty
 * is a value here: a selector {} selects all, a rule {} allows everything —
 * those stay (keep; list elements always do).
 */
import { getAt, type Path } from './objectPath'
import { addElement, removeElement, removeField, writeValue, type FormDoc } from './formDoc'
import { pushTargets, prefixed } from './fieldPatterns'
import { portNameError } from './objectNames'
import { NAMESPACE_NAME_LABEL, SELECTOR_FIELDS, isEmptySelector, selectorErrors, selectorMatches } from './labelSelectors'
import { isAnyAddress, parseCidr, strictlyInside } from './cidr'
import type { DocTarget } from '../composables/useCreateDoc'

export type Direction = 'Ingress' | 'Egress'
export const DIRECTIONS: readonly Direction[] = ['Ingress', 'Egress']

export type DirectionState = 'open' | 'deny' | 'allow'
export const DIRECTION_STATES: readonly { value: DirectionState; label: string }[] = [
  { value: 'open', label: 'Not restricted here' },
  { value: 'deny', label: 'Deny all' },
  { value: 'allow', label: 'Allow only these' },
]

export type PeerKind = 'pods' | 'namespaces' | 'podsInNamespaces' | 'ipBlock'
export const PEER_KINDS: readonly { value: PeerKind; label: string }[] = [
  { value: 'pods', label: 'Pods in this namespace' },
  { value: 'namespaces', label: 'Namespaces' },
  { value: 'podsInNamespaces', label: 'Pods in namespaces' },
  { value: 'ipBlock', label: 'IP block' },
]

export const PROTOCOLS = [
  { value: 'TCP', label: 'TCP' },
  { value: 'UDP', label: 'UDP' },
  { value: 'SCTP', label: 'SCTP' },
] as const

/** Port ranges (endPort) are taken from this minor (beta, on by default; GA in 1.25). */
export const END_PORT_MINOR = 22

type Obj = Record<string, unknown>

const SELECTOR_KEYS = ['podSelector', 'namespaceSelector', 'ipBlock'] as const

export const rulesKey = (direction: Direction) => (direction === 'Ingress' ? 'ingress' : 'egress')
/** Where a rule's peers are: from (ingress), to (egress). */
export const peersKey = (direction: Direction) => (direction === 'Ingress' ? 'from' : 'to')
export const rulesPath = (direction: Direction): Path => ['spec', rulesKey(direction)]
const TYPES_PATH: Path = ['spec', 'policyTypes']

function obj(value: unknown): Obj | undefined {
  return typeof value === 'object' && value !== null && !Array.isArray(value) ? value as Obj : undefined
}

function list(value: unknown): Obj[] {
  return Array.isArray(value) ? value.map(item => obj(item) ?? {}) : []
}

export function rulesOf(object: Obj, direction: Direction): Obj[] {
  return list(getAt(object, rulesPath(direction)))
}

/** A new NetworkPolicy: every pod of the namespace, incoming traffic denied. */
export function initialNetworkPolicy(namespace: string): Obj {
  return {
    apiVersion: 'networking.k8s.io/v1', kind: 'NetworkPolicy', metadata: namespace ? { namespace } : {},
    spec: { podSelector: {}, policyTypes: ['Ingress'] },
  }
}

// ─── directions ──────────────────────────────────────────────────────────────

/** The directions the policy restricts: policyTypes, or the server's default when it is not set. */
export function policyTypesOf(object: Obj): Direction[] {
  const types = getAt(object, TYPES_PATH)
  if (Array.isArray(types)) return DIRECTIONS.filter(d => types.includes(d))
  return rulesOf(object, 'Egress').length > 0 ? ['Ingress', 'Egress'] : ['Ingress']
}

export function directionState(object: Obj, direction: Direction): DirectionState {
  if (!policyTypesOf(object).includes(direction)) return 'open'
  return rulesOf(object, direction).length > 0 ? 'allow' : 'deny'
}

function setRestricted(doc: FormDoc, direction: Direction, restricted: boolean): void {
  const types = new Set(policyTypesOf(doc.object))
  if (restricted) types.add(direction)
  else types.delete(direction)
  writeValue(doc, TYPES_PATH, DIRECTIONS.filter(d => types.has(d)))
}

/** A new rule: from (or to) the pods of this namespace, all ports. */
function newRule(direction: Direction): Obj {
  return { [peersKey(direction)]: [{ podSelector: {} }] }
}

/** Puts a direction in a state; "allow" starts with one rule when there is none. Rules go with the others. */
export function setDirectionState(doc: FormDoc, direction: Direction, state: DirectionState): void {
  setRestricted(doc, direction, state !== 'open')
  if (state !== 'allow') removeField(doc, rulesPath(direction))
  else if (rulesOf(doc.object, direction).length === 0) addElement(doc, rulesPath(direction), newRule(direction))
}

/** "Allow all": one empty rule, from (to) anywhere on every port. */
export function allowAll(doc: FormDoc, direction: Direction): void {
  setRestricted(doc, direction, true)
  removeField(doc, rulesPath(direction))
  writeValue(doc, rulesPath(direction), [{}])
}

/** Whether a direction is the one empty rule of "Allow all". */
export function allowsAll(object: Obj, direction: Direction): boolean {
  const rules = rulesOf(object, direction)
  return rules.length === 1 && Object.keys(rules[0]).length === 0
}

export function addRule(doc: FormDoc, direction: Direction): void {
  setRestricted(doc, direction, true)
  addElement(doc, rulesPath(direction), newRule(direction))
}

/** Removes a rule; without rules the direction is "deny all". */
export function removeRule(doc: FormDoc, direction: Direction, index: number): void {
  removeElement(doc, rulesPath(direction), index)
}

// ─── peers and ports ─────────────────────────────────────────────────────────

export function peerKindOf(peer: unknown): PeerKind {
  const p = obj(peer) ?? {}
  if ('ipBlock' in p) return 'ipBlock'
  if ('namespaceSelector' in p) return 'podSelector' in p ? 'podsInNamespaces' : 'namespaces'
  return 'pods'
}

/**
 * Switches a peer to another variant. A selector both variants have stays
 * (pods ↔ pods in namespaces keeps the pod selector, namespaces ↔ pods in
 * namespaces the namespace selector); the others go with their drafts, and a
 * new one starts empty.
 */
export function setPeerKind(doc: FormDoc, path: Path, kind: PeerKind): void {
  const peer = obj(getAt(doc.object, path)) ?? {}
  if (peerKindOf(peer) === kind) return
  const wanted: Record<(typeof SELECTOR_KEYS)[number], boolean> = {
    podSelector: kind === 'pods' || kind === 'podsInNamespaces',
    namespaceSelector: kind === 'namespaces' || kind === 'podsInNamespaces',
    ipBlock: kind === 'ipBlock',
  }
  for (const key of SELECTOR_KEYS) if (!wanted[key] && key in peer) removeField(doc, [...path, key])
  for (const key of SELECTOR_KEYS) if (wanted[key] && !(key in peer)) writeValue(doc, [...path, key], {})
}

export function addPeer(doc: FormDoc, rule: Path, direction: Direction): void {
  addElement(doc, [...rule, peersKey(direction)], { podSelector: {} })
}

export function addPort(doc: FormDoc, rule: Path): void {
  addElement(doc, [...rule, 'ports'], { protocol: 'TCP' })
}

// ─── checks ──────────────────────────────────────────────────────────────────

function peerErrors(peer: Obj, at: string, errors: Record<string, string>): void {
  const keys = SELECTOR_KEYS.filter(key => key in peer)
  if (keys.length === 0) errors[at] = 'Choose pods, namespaces or an IP block'
  if ('ipBlock' in peer && keys.length > 1) errors[at] = 'An IP block takes no selectors'
  Object.assign(errors, selectorErrors(peer.podSelector, `${at}.podSelector`))
  Object.assign(errors, selectorErrors(peer.namespaceSelector, `${at}.namespaceSelector`))
  const block = obj(peer.ipBlock)
  if (!block) return
  const cidr = typeof block.cidr === 'string' ? block.cidr.trim() : ''
  const parsed = cidr ? parseCidr(cidr) : null
  if (!parsed) errors[`${at}.ipBlock.cidr`] = 'Required'
  else if (!parsed.ok) errors[`${at}.ipBlock.cidr`] = parsed.error
  const exceptions = Array.isArray(block.except) ? block.except.map(String) : []
  for (const item of exceptions) {
    const inner = parseCidr(item)
    const message = !inner.ok
      ? inner.error
      : parsed?.ok && !strictlyInside(inner.cidr, parsed.cidr) ? 'must lie inside the block, with a longer prefix' : null
    if (message) {
      errors[`${at}.ipBlock.except`] ??= `${item}: ${message.charAt(0).toLowerCase()}${message.slice(1)}`
    }
  }
}

function portErrors(port: Obj, at: string, errors: Record<string, string>): void {
  if (typeof port.port === 'string') {
    const bad = portNameError(port.port)
    if (bad) errors[`${at}.port`] = bad
  }
  if (port.endPort === undefined) return
  if (typeof port.port !== 'number') errors[`${at}.endPort`] = 'A range needs a port number as its start'
  else if (typeof port.endPort === 'number' && port.endPort < port.port) errors[`${at}.endPort`] = 'Must be at least the port'
}

/** The checks before any call, by field path. */
export function networkPolicyChecks(object: Obj): Record<string, string> {
  const errors: Record<string, string> = {}
  const types = getAt(object, TYPES_PATH)
  if (Array.isArray(types) && types.length === 0) errors['spec.policyTypes'] = 'Choose at least one direction'
  Object.assign(errors, selectorErrors(getAt(object, ['spec', 'podSelector']), 'spec.podSelector'))
  for (const direction of DIRECTIONS) {
    rulesOf(object, direction).forEach((rule, i) => {
      const base = `spec.${rulesKey(direction)}[${i}]`
      list(rule[peersKey(direction)]).forEach((peer, j) => peerErrors(peer, `${base}.${peersKey(direction)}[${j}]`, errors))
      list(rule.ports).forEach((port, k) => portErrors(port, `${base}.ports[${k}]`, errors))
    })
  }
  return errors
}

// ─── where a server error lands, what stays empty ────────────────────────────

/** Every field, row and list the page draws. */
export function networkPolicyTargets<Tab extends string>(object: Obj, tab: Tab): DocTarget<Tab>[] {
  const out: DocTarget<Tab>[] = []
  pushTargets(out, object, ['spec'], ['', 'podSelector', 'policyTypes', 'ingress', 'egress'], tab)
  pushTargets(out, object, ['spec', 'podSelector'], SELECTOR_FIELDS, tab)
  for (const direction of DIRECTIONS) {
    const peers = `*.${peersKey(direction)}`
    pushTargets(out, object, rulesPath(direction), [
      '*', peers, `${peers}.*`, `${peers}.*.ipBlock`, `${peers}.*.ipBlock.cidr`, `${peers}.*.ipBlock.except`,
      ...prefixed(`${peers}.*.podSelector`, SELECTOR_FIELDS),
      ...prefixed(`${peers}.*.namespaceSelector`, SELECTOR_FIELDS),
      '*.ports', '*.ports.*', '*.ports.*.protocol', '*.ports.*.port', '*.ports.*.endPort',
    ], tab)
  }
  return out
}

/**
 * Empty values that mean something: the policy's pod selector ({}: every pod
 * of the namespace), no direction at all (refused by the checks, kept so
 * Open in YAML shows it), and a peer's selectors and IP block ({}: all; an IP
 * block not filled in yet stays chosen).
 */
export function networkPolicyKeep(path: Path): boolean {
  if (path.length === 2 && path[0] === 'spec') return path[1] === 'podSelector' || path[1] === 'policyTypes'
  return path.length === 6 && path[0] === 'spec'
    && (path[1] === 'ingress' || path[1] === 'egress') && typeof path[2] === 'number'
    && (path[3] === 'from' || path[3] === 'to') && typeof path[4] === 'number'
    && (SELECTOR_KEYS as readonly unknown[]).includes(path[5])
}

// ─── DNS ─────────────────────────────────────────────────────────────────────

/** The rule "Allow DNS" adds: UDP and TCP port 53 to any address. */
export const DNS_RULE: Readonly<Obj> = { ports: [{ protocol: 'UDP', port: 53 }, { protocol: 'TCP', port: 53 }] }

/** Whether a rule's ports let DNS (UDP 53) through; null when a named port leaves it unknown. */
function portsCoverDns(rule: Obj): boolean | null {
  const ports = list(rule.ports)
  if (ports.length === 0) return true
  let unknown = false
  for (const port of ports) {
    // No protocol is TCP: the server's default. A TCP or SCTP port is never DNS, named or not.
    if (port.protocol !== 'UDP') continue
    if (typeof port.port === 'string') {
      unknown = true
      continue
    }
    if (port.port === undefined || port.port === 53) return true
    if (typeof port.port === 'number' && typeof port.endPort === 'number' && port.port <= 53 && port.endPort >= 53) return true
  }
  return unknown ? null : false
}

/**
 * Whether a rule's destinations take in the cluster's DNS: anywhere, every
 * namespace or kube-system by name (with no narrower pod selector), or an IP
 * block of every address. kube-system counts though NodeLocal DNSCache answers
 * from elsewhere: the warning errs on the quiet side.
 */
function peersCoverDns(rule: Obj): boolean {
  const peers = list(rule.to)
  if (peers.length === 0) return true
  return peers.some(peer => {
    const block = obj(peer.ipBlock)
    if (block) return typeof block.cidr === 'string' && isAnyAddress(block.cidr)
    if (!('namespaceSelector' in peer) || !isEmptySelector(peer.podSelector)) return false
    return selectorMatches(peer.namespaceSelector, { [NAMESPACE_NAME_LABEL]: 'kube-system' })
  })
}

/** Egress is restricted and no rule lets DNS through (as far as can be told). */
export function dnsWarning(object: Obj): boolean {
  if (!policyTypesOf(object).includes('Egress')) return false
  return !rulesOf(object, 'Egress').some(rule => portsCoverDns(rule) !== false && peersCoverDns(rule))
}

/** Adds the DNS rule to egress (restricting it, when it was not); a second press adds nothing. */
export function allowDns(doc: FormDoc): void {
  setRestricted(doc, 'Egress', true)
  const same = JSON.stringify(DNS_RULE)
  if (rulesOf(doc.object, 'Egress').some(rule => JSON.stringify(rule) === same)) return
  addElement(doc, rulesPath('Egress'), JSON.parse(same))
}
