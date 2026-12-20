/**
 * rbacRules.ts — a PolicyRule of a Role or ClusterRole as the API server
 * reads it, for the RBAC create pages. Pure.
 *
 * Matching follows the RBAC authorizer (rbac/v1 helpers): "*" in verbs,
 * apiGroups or resources matches everything; a resource "*\/sub" matches that
 * subresource of any resource. A non-resource URL "*" matches every path,
 * one ending in "*" every path with that prefix, others only themselves
 * (urlWarnings speaks to that).
 *
 * What a cluster serves comes from discovery, and Scout drops subresources
 * from it: a short table here knows the common subresources and the virtual
 * resources RBAC checks (impersonation, CSR signers), each with its group and
 * verbs. A rule naming something neither knows is left alone: the warnings
 * here only speak about what is known.
 *
 * Scope: a Role (or a RoleBinding to a ClusterRole) grants only in its
 * namespace, so a verb on a cluster-scoped resource is not granted — except
 * where the API server checks that verb against the namespace: get, update,
 * patch and delete on the namespace itself, bind on ClusterRoles (delegated
 * binding), impersonating a ServiceAccount, "use" of an OpenShift
 * SecurityContextConstraints (checked in the pod's namespace). Any other
 * non-standard verb is checked by whatever component uses it, so its scope is
 * unknown and nothing is claimed about it. verbScope decides per verb; "*" in
 * verbs is expanded over the verbs that have a known scope.
 */

/** A rule as the object holds it, each list a list of strings. */
export interface PolicyRule {
  apiGroups: string[]
  resources: string[]
  resourceNames: string[]
  nonResourceURLs: string[]
  verbs: string[]
}

function strings(value: unknown): string[] {
  return Array.isArray(value) ? value.filter((item): item is string => typeof item === 'string') : []
}

/** A rule of the object, whatever it holds. */
export function ruleOf(value: unknown): PolicyRule {
  const rule = typeof value === 'object' && value !== null ? value as Record<string, unknown> : {}
  return {
    apiGroups: strings(rule.apiGroups),
    resources: strings(rule.resources),
    resourceNames: strings(rule.resourceNames),
    nonResourceURLs: strings(rule.nonResourceURLs),
    verbs: strings(rule.verbs),
  }
}

/** The rules of a role object. */
export function rulesOf(object: Record<string, unknown>): PolicyRule[] {
  return Array.isArray(object.rules) ? object.rules.map(ruleOf) : []
}

/** A rule about non-resource URLs (it has no resources then). */
export function isUrlRule(rule: PolicyRule): boolean {
  return rule.nonResourceURLs.length > 0
}

/** The verbs of a resource request: the ones discovery and the presets speak of. */
export const STANDARD_VERBS = ['get', 'list', 'watch', 'create', 'update', 'patch', 'delete', 'deletecollection'] as const
/** The verbs of a non-resource request (the HTTP method, lowercased). */
export const URL_VERBS = ['get', 'post', 'put', 'patch', 'delete', 'head'] as const

/** Verbs some authorizer checks besides the standard ones; offered when typing a verb. */
export const SPECIAL_VERBS = [
  'escalate', 'bind', 'impersonate', 'approve', 'sign', 'attest', 'use',
  'impersonate:user-info', 'impersonate:serviceaccount', 'impersonate:arbitrary-node', 'impersonate:associated-node',
] as const

/** Paths offered for non-resource URLs. */
export const URL_SUGGESTIONS = ['/metrics', '/healthz', '/livez', '/readyz', '/version', '/api', '/api/*', '/apis', '/apis/*', '*'] as const

const isStandard = (verb: string) => (STANDARD_VERBS as readonly string[]).includes(verb)

// ─── matching, as the authorizer ────────────────────────────────────────────

export function verbMatches(rule: PolicyRule, verb: string): boolean {
  return rule.verbs.includes('*') || rule.verbs.includes(verb)
}

export function apiGroupMatches(rule: PolicyRule, group: string): boolean {
  return rule.apiGroups.includes('*') || rule.apiGroups.includes(group)
}

/** resource: "pods" or "pods/exec" (the request's resource and subresource). */
export function resourceMatches(rule: PolicyRule, resource: string): boolean {
  const slash = resource.indexOf('/')
  const sub = slash === -1 ? '' : resource.slice(slash + 1)
  return rule.resources.some(r => r === '*' || r === resource || (sub !== '' && r === `*/${sub}`))
}

// ─── what is served ─────────────────────────────────────────────────────────

/** A resource as discovery (or the table) knows it. */
export interface ServedResource {
  namespaced: boolean
  verbs: readonly string[]
}

/** What the cluster serves: a resource of a group by its plural name, or null. */
export type Served = (group: string, resource: string) => ServedResource | null

/**
 * Served as discovery's map says (keys as discoveryStore builds them: "pods",
 * "apps.deployments"). A getter, read on every call: discovery replaces its
 * map on each snapshot (a CRD installed, a stream reopened).
 */
export function servedFrom(resources: () => ReadonlyMap<string, ServedResource>): Served {
  return (group, resource) => {
    const found = resources().get(group ? `${group}.${resource}` : resource)
    return found ? { namespaced: found.namespaced, verbs: found.verbs } : null
  }
}

export interface KnownResource {
  group: string
  /** "pods/exec"; "userextras" stands for every "userextras/<key>". */
  resource: string
  verbs: readonly string[]
  namespaced: boolean
  /** What is offered for it, when the resource alone never matches a request (an extra's key is its subresource). */
  offered?: string
}

const READ_WRITE = ['get', 'patch', 'update'] as const
const PROXY = ['create', 'delete', 'get', 'patch', 'update'] as const
const IMPERSONATE = ['impersonate'] as const
// Marks an entry as known: only standard verbs are ever checked against the table (verbWarnings).
const CONSTRAINED = ['impersonate:*'] as const
const AUTHN = 'authentication.k8s.io'

/** Subresources and virtual resources discovery does not list here, with their verbs. */
export const KNOWN_RESOURCES: readonly KnownResource[] = [
  { group: '', resource: 'pods/log', verbs: ['get'], namespaced: true },
  { group: '', resource: 'pods/exec', verbs: ['create', 'get'], namespaced: true },
  { group: '', resource: 'pods/attach', verbs: ['create', 'get'], namespaced: true },
  { group: '', resource: 'pods/portforward', verbs: ['create', 'get'], namespaced: true },
  { group: '', resource: 'pods/eviction', verbs: ['create'], namespaced: true },
  { group: '', resource: 'pods/ephemeralcontainers', verbs: READ_WRITE, namespaced: true },
  { group: '', resource: 'pods/proxy', verbs: PROXY, namespaced: true },
  { group: '', resource: 'pods/resize', verbs: READ_WRITE, namespaced: true },
  { group: '', resource: 'pods/status', verbs: READ_WRITE, namespaced: true },
  { group: '', resource: 'services/proxy', verbs: PROXY, namespaced: true },
  { group: '', resource: 'serviceaccounts/token', verbs: ['create'], namespaced: true },
  { group: '', resource: 'nodes/proxy', verbs: PROXY, namespaced: false },
  { group: '', resource: 'nodes/metrics', verbs: ['get'], namespaced: false },
  { group: '', resource: 'nodes/stats', verbs: ['get'], namespaced: false },
  { group: '', resource: 'nodes/log', verbs: ['get'], namespaced: false },
  { group: 'apps', resource: 'deployments/scale', verbs: READ_WRITE, namespaced: true },
  { group: 'apps', resource: 'statefulsets/scale', verbs: READ_WRITE, namespaced: true },
  { group: 'apps', resource: 'replicasets/scale', verbs: READ_WRITE, namespaced: true },
  { group: 'certificates.k8s.io', resource: 'certificatesigningrequests/approval', verbs: READ_WRITE, namespaced: false },
  { group: 'certificates.k8s.io', resource: 'signers', verbs: ['approve', 'sign', 'attest'], namespaced: false },
  // Impersonation: the legacy verb in core, the constrained ones (impersonate:<mode>) in authentication.k8s.io.
  { group: '', resource: 'users', verbs: IMPERSONATE, namespaced: false },
  { group: '', resource: 'groups', verbs: IMPERSONATE, namespaced: false },
  { group: AUTHN, resource: 'uids', verbs: [...IMPERSONATE, ...CONSTRAINED], namespaced: false },
  { group: AUTHN, resource: 'userextras', verbs: [...IMPERSONATE, ...CONSTRAINED], namespaced: false, offered: 'userextras/scopes' },
  { group: AUTHN, resource: 'users', verbs: CONSTRAINED, namespaced: false },
  { group: AUTHN, resource: 'groups', verbs: CONSTRAINED, namespaced: false },
  { group: AUTHN, resource: 'serviceaccounts', verbs: CONSTRAINED, namespaced: true },
  { group: AUTHN, resource: 'nodes', verbs: CONSTRAINED, namespaced: false },
]

/** Subresources of any resource, offered in every group. */
export const ANY_SUBRESOURCES = ['*/status', '*/scale'] as const

function knownEntry(group: string, resource: string): KnownResource | undefined {
  return KNOWN_RESOURCES.find(k => k.group === group && (k.resource === resource || resource.startsWith(`${k.resource}/`)))
}

/**
 * A resource of a group as the cluster serves it (discovery), or as the table
 * knows it; a subresource the table lacks takes its parent's scope with no
 * known verbs. null: not known here.
 */
export function servedIn(served: Served, group: string, resource: string): ServedResource | null {
  const known = knownEntry(group, resource)
  if (known) return { namespaced: known.namespaced, verbs: known.verbs }
  const slash = resource.indexOf('/')
  if (slash === -1) return served(group, resource)
  const parent = served(group, resource.slice(0, slash))
  return parent ? { namespaced: parent.namespaced, verbs: [] } : null
}

// ─── scope ──────────────────────────────────────────────────────────────────

/**
 * What a verb on a resource grants in a Role or a RoleBinding of namespace X:
 * in X (a namespaced resource), on X itself, binding in X, in the pods of X,
 * nothing (cluster-wide), or unknown (a non-standard verb on a cluster-scoped
 * resource nobody here knows).
 */
export type VerbScope = 'namespace' | 'this-namespace' | 'bind-here' | 'pod-namespace' | 'cluster' | 'unknown'

const NAMESPACE_ITSELF = ['get', 'update', 'patch', 'delete']
const NAMESPACE_RESOURCES = ['namespaces', 'namespaces/status', 'namespaces/finalize']

export function verbScope(group: string, resource: string, verb: string, namespaced: boolean): VerbScope {
  // impersonate-on:<mode>:<verb> is checked on the impersonated request's own
  // resource (KEP-5284), so it reaches as far as that verb would.
  const on = /^impersonate-on:[^:]+:(.+)$/.exec(verb)
  if (on) return verbScope(group, resource, on[1], namespaced)
  const impersonates = verb === 'impersonate' || verb.startsWith('impersonate:')
  if (impersonates && resource === 'serviceaccounts') return 'namespace'
  if (namespaced) return 'namespace'
  if (group === '' && NAMESPACE_RESOURCES.includes(resource)) {
    if (NAMESPACE_ITSELF.includes(verb)) return 'this-namespace'
    return isStandard(verb) ? 'cluster' : 'unknown'
  }
  if (group === 'rbac.authorization.k8s.io' && resource === 'clusterroles') {
    if (verb === 'bind') return 'bind-here'
    return isStandard(verb) || verb === 'escalate' ? 'cluster' : 'unknown'
  }
  if (group === 'security.openshift.io' && resource === 'securitycontextconstraints' && verb === 'use') return 'pod-namespace'
  if (impersonates) return 'cluster'
  if (group === 'certificates.k8s.io' && resource === 'signers') return 'cluster'
  return isStandard(verb) ? 'cluster' : 'unknown'
}

/** The verbs "*" stands for on a resource, as far as their scope is known. */
function expandVerbs(rule: PolicyRule, group: string, resource: string): string[] {
  if (!rule.verbs.includes('*')) return rule.verbs
  const extra = SPECIAL_SCOPED_VERBS[`${group}/${resource}`] ?? []
  return [...STANDARD_VERBS, ...extra]
}

/** The non-standard verbs with a known scope that "*" stands for on a cluster-scoped resource. */
const SPECIAL_SCOPED_VERBS: Record<string, readonly string[]> = {
  'rbac.authorization.k8s.io/clusterroles': ['bind', 'escalate'],
  'security.openshift.io/securitycontextconstraints': ['use'],
  '/users': ['impersonate'],
  '/groups': ['impersonate'],
  'certificates.k8s.io/signers': ['approve', 'sign', 'attest'],
}

/** What a rule does not grant in a namespace, and what it grants in an unusual way there. */
export interface NamespaceScope {
  /**
   * Cluster-wide verbs on a resource: not granted. all: every verb of the rule
   * on it. inHint: a hint says it already ("*" on clusterroles: only bind applies).
   */
  notGranted: { group: string; resource: string; verbs: string[]; all: boolean; inHint: boolean }[]
  /** Hints about what is granted in an unusual way, or might be. */
  hints: string[]
}

/** The concrete groups and resources of a rule ("*" and "*\/sub" stand for many, so they are skipped). */
function concretePairs(rule: PolicyRule): { group: string; resource: string }[] {
  if (rule.apiGroups.includes('*')) return []
  return rule.apiGroups.flatMap(group => rule.resources
    .filter(resource => resource !== '*' && !resource.startsWith('*/'))
    .map(resource => ({ group, resource })))
}

/**
 * The scope of a rule in a namespace (a Role, or a RoleBinding to a
 * ClusterRole): per verb on each cluster-scoped resource the rule names.
 */
export function namespaceScope(rule: PolicyRule, served: Served): NamespaceScope {
  const out: NamespaceScope = { notGranted: [], hints: [] }
  if (isUrlRule(rule)) return out
  const hint = (text: string) => { if (!out.hints.includes(text)) out.hints.push(text) }
  for (const { group, resource } of concretePairs(rule)) {
    const info = servedIn(served, group, resource)
    if (!info || info.namespaced) continue
    const verbs = expandVerbs(rule, group, resource)
    const scopes = verbs.map(verb => ({ verb, scope: verbScope(group, resource, verb, false) }))
    const has = (scope: VerbScope) => scopes.some(s => s.scope === scope)
    const starBind = rule.verbs.includes('*') && has('bind-here')
    const cluster = scopes.filter(s => s.scope === 'cluster').map(s => s.verb)
    if (cluster.length > 0 && !out.notGranted.some(n => n.group === group && n.resource === resource)) {
      out.notGranted.push({ group, resource, verbs: cluster, all: cluster.length === verbs.length, inHint: starBind })
    }
    if (starBind) {
      hint('bind on clusterroles applies here; the rest is cluster-wide')
    } else if (has('bind-here')) {
      hint('Lets the holder bind these ClusterRoles in this namespace')
    }
    if (has('this-namespace')) hint('Applies to this namespace itself (get, update, patch, delete)')
    for (const { verb } of scopes.filter(s => s.scope === 'unknown')) {
      hint(`${verb} on ${resource}: checked by the component that uses this verb; it may apply in this namespace`)
    }
  }
  return out
}

/** "nodes is cluster-wide…" for each part of a rule a namespace does not get. */
export function notGrantedText(part: NamespaceScope['notGranted'][number], what: string): string {
  if (part.all) return `${part.resource} is cluster-wide: ${what} can't grant it`
  return `${part.verbs.join(', ')} on ${part.resource} ${part.verbs.length === 1 ? 'is' : 'are'} cluster-wide`
}

// ─── the rule's own warnings ────────────────────────────────────────────────

/** "core" for the core group, "all groups" for "*". */
export function groupLabel(group: string): string {
  if (group === '') return 'core'
  return group === '*' ? 'all groups' : group
}

/**
 * Resources none of the rule's groups serves ("deployments is not served in
 * core"). A subresource whose parent is served is never one (the table is
 * short); "*" in groups or resources says nothing.
 */
export function unservedWarnings(rule: PolicyRule, served: Served): string[] {
  if (isUrlRule(rule) || rule.apiGroups.length === 0 || rule.apiGroups.includes('*')) return []
  const out: string[] = []
  for (const resource of rule.resources) {
    if (resource === '*' || resource.startsWith('*/')) continue
    if (rule.apiGroups.some(group => servedIn(served, group, resource) !== null)) continue
    out.push(`${resource} is not served in ${rule.apiGroups.map(groupLabel).join(', ')}`)
  }
  return out
}

/**
 * Standard verbs none of the rule's resources supports, when every resource
 * is known; special verbs, "*" and unknown resources say nothing.
 */
export function verbWarnings(rule: PolicyRule, served: Served): string[] {
  if (isUrlRule(rule) || rule.resources.length === 0 || rule.apiGroups.includes('*')) return []
  const infos = rule.resources.map(resource => {
    if (resource === '*' || resource.startsWith('*/')) return null
    const found = rule.apiGroups.map(group => servedIn(served, group, resource)).filter((info): info is ServedResource => info !== null)
    // A subresource the table lacks has no known verbs: unknown, not "supports nothing".
    return found.length > 0 && found.some(info => info.verbs.length > 0) ? found : null
  })
  if (infos.some(info => info === null)) return []
  const missing = rule.verbs.filter(verb => isStandard(verb)
    && !infos.some(found => found!.some(info => info.verbs.includes(verb))))
  if (missing.length === 0) return []
  const verbs = missing.join(', ')
  return rule.resources.length === 1
    ? [`${rule.resources[0]} does not support ${verbs}`]
    : [`None of these resources supports ${verbs}`]
}

/** Warnings about the paths of a non-resource rule (the server takes any text). */
export function urlWarnings(rule: PolicyRule): string[] {
  const out: string[] = []
  for (const url of rule.nonResourceURLs) {
    if (url === '*') continue
    if (!url.startsWith('/')) out.push(`${url}: never matches, paths start with /`)
    if (url.slice(0, -1).includes('*')) out.push(`${url}: * works only at the end`)
  }
  return out
}

/**
 * Resources that never match a request: "*" is a wildcard only alone or as
 * "*\/sub", so "pods/*" names a subresource called "*"; an extra's request is
 * always "userextras/<key>", so a bare "userextras" matches none.
 */
export function literalWarnings(rule: PolicyRule): string[] {
  if (isUrlRule(rule)) return []
  const out: string[] = []
  for (const resource of rule.resources) {
    if (resource !== '*' && !resource.startsWith('*/') && resource.includes('*')) {
      out.push(`${resource}: * here is literal; use * or */exec`)
    }
  }
  const authn = rule.apiGroups.includes('authentication.k8s.io') || rule.apiGroups.includes('*')
  if (authn && rule.resources.includes('userextras')) out.push('userextras needs a key: userextras/<key>')
  return out
}

/**
 * The part of a rule a namespace gets (a Role, or a RoleBinding to a
 * ClusterRole): non-resource URLs go, and on a cluster-scoped resource only
 * the verbs whose scope is not cluster-wide stay ("*" expanded). What is
 * not known stays: nothing is taken away on a guess. The result feeds the
 * risks, so they never name what the same card calls not granted.
 */
export function namespaceGrants(rule: PolicyRule, served: Served): PolicyRule[] {
  if (isUrlRule(rule)) return []
  if (rule.apiGroups.includes('*')) return [rule]
  const out: PolicyRule[] = []
  for (const group of rule.apiGroups) {
    const kept: string[] = []
    for (const resource of rule.resources) {
      const info = resource === '*' || resource.startsWith('*/') ? null : servedIn(served, group, resource)
      if (!info || info.namespaced) {
        kept.push(resource)
        continue
      }
      const verbs = expandVerbs(rule, group, resource).filter(verb => verbScope(group, resource, verb, false) !== 'cluster')
      if (verbs.length > 0) out.push({ ...rule, apiGroups: [group], resources: [resource], verbs })
    }
    if (kept.length > 0) out.push({ ...rule, apiGroups: [group], resources: kept })
  }
  return out
}

/** The hint and warning about resource names. */
export function resourceNameNotes(rule: PolicyRule): { hint: string | null; warnings: string[] } {
  if (rule.resourceNames.length === 0) return { hint: null, warnings: [] }
  return {
    hint: 'With names, this rule never allows create or deletecollection (it does on subresources like pods/exec). list and watch need a metadata.name field selector.',
    warnings: rule.resourceNames.includes('*') ? ['* here is a literal name, not a wildcard'] : [],
  }
}

// ─── the summary line ───────────────────────────────────────────────────────

function listText(values: readonly string[], all: string, none: string): string {
  if (values.includes('*')) return all
  return values.length > 0 ? values.join(', ') : none
}

/**
 * "get, list, watch on pods, services (core)"; "get on /metrics". urls: the
 * rule is about non-resource URLs even with none yet (a card being filled).
 */
export function ruleSummary(rule: PolicyRule, urls = isUrlRule(rule)): string {
  const verbs = listText(rule.verbs, 'all verbs', 'no verbs')
  if (urls) return `${verbs} on ${listText(rule.nonResourceURLs, 'every non-resource URL', 'no paths')}`
  const resources = listText(rule.resources, 'all resources', 'no resources')
  const groups = rule.apiGroups.length > 0 ? ` (${rule.apiGroups.map(groupLabel).join(', ')})` : ''
  const names = rule.resourceNames.length > 0 ? ` named ${rule.resourceNames.join(', ')}` : ''
  return `${verbs} on ${resources}${groups}${names}`
}
