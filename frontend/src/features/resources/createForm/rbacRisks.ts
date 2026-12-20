/**
 * rbacRisks.ts — what is dangerous in a set of RBAC rules, one short line per
 * risk, for the Role and ClusterRole page (its own rules) and the binding
 * page (the rules of the role it binds). Pure.
 *
 * A risk is found by what the rules grant, as the authorizer matches them
 * (rbacRules.ts: "*", "*\/sub", the API group), never by the literal text:
 * "*" on core resources reads Secrets too, pods in metrics.k8s.io are not
 * pods. A rule with resourceNames never grants create or deletecollection of
 * the resource itself (the request has no name), so those risks skip it.
 *
 * Every line has a severity group, and lists are sorted by it:
 *   1 full control; 2 raising one's own permissions; 3 a wide circle of
 *   holders; 4 running code and reading Secrets; 5 the rest.
 * The summary at Create shows the first line of each group and expands to
 * all of them.
 *
 * Labels: rbac.authorization.k8s.io/aggregate-to-<role> labels pour a
 * ClusterRole's rules into every aggregating ClusterRole whose selector
 * matches them — and on from there, when that role's own labels are selected
 * by another. The built-in view, edit and admin are such roles (view flows
 * into edit, edit into admin), and have lines of their own.
 */
import {
  apiGroupMatches, isUrlRule, resourceMatches, verbMatches, type PolicyRule,
} from './rbacRules'
import { isEmptySelector, selectorMatches } from './labelSelectors'

export type Severity = 1 | 2 | 3 | 4 | 5

export interface Risk {
  severity: Severity
  text: string
}

const CORE = ''
const RBAC = 'rbac.authorization.k8s.io'
const AUTHN = 'authentication.k8s.io'
const ADMISSION = 'admissionregistration.k8s.io'
const CERTIFICATES = 'certificates.k8s.io'

const CREATE_OR_CHANGE = ['create', 'update', 'patch'] as const
const CHANGE = ['update', 'patch'] as const
const READ = ['get', 'list', 'watch'] as const
/** Any verb at all: a rule with verbs grants one. */
const ANY = null

/** The resources of one API group a risk is about. */
interface Target {
  group: string
  resources: readonly string[]
}

interface RiskRow {
  severity: Severity
  text: string
  /** Said instead when every rule that grants it names its objects. */
  named?: string
  targets: readonly Target[]
  /** Verbs that grant it (any of them); ANY: whatever the verbs. "impersonate:" matches every constrained mode. */
  verbs: readonly string[] | null
}

const CONTROLLERS: readonly Target[] = [
  { group: CORE, resources: ['pods', 'replicationcontrollers'] },
  { group: 'apps', resources: ['deployments', 'replicasets', 'statefulsets', 'daemonsets'] },
  { group: 'batch', resources: ['jobs', 'cronjobs'] },
]
const WORKLOAD_CONTROLLERS: readonly Target[] = [
  { group: CORE, resources: ['replicationcontrollers'] },
  ...CONTROLLERS.slice(1),
]

const RAISE = 'Lets the holder raise their own permissions'

const ROWS: readonly RiskRow[] = [
  { severity: 2, text: RAISE, targets: [{ group: RBAC, resources: ['roles', 'clusterroles'] }], verbs: ['escalate', 'bind'] },
  {
    severity: 2, text: RAISE, verbs: ['impersonate'],
    targets: [{ group: CORE, resources: ['users', 'groups', 'serviceaccounts'] }, { group: AUTHN, resources: ['uids', 'userextras/'] }],
  },
  {
    severity: 2, text: RAISE, verbs: ['impersonate:'],
    targets: [{ group: AUTHN, resources: ['users', 'groups', 'uids', 'userextras/', 'serviceaccounts', 'nodes'] }],
  },
  {
    severity: 2, text: 'Can issue certificates for any identity', verbs: CHANGE,
    targets: [{ group: CERTIFICATES, resources: ['certificatesigningrequests/approval'] }],
  },
  { severity: 2, text: 'Can issue certificates for any identity', verbs: ['approve'], targets: [{ group: CERTIFICATES, resources: ['signers'] }] },
  {
    severity: 2, text: 'Can intercept or change every request', verbs: CREATE_OR_CHANGE,
    targets: [{
      group: ADMISSION,
      resources: ['validatingwebhookconfigurations', 'mutatingwebhookconfigurations', 'mutatingadmissionpolicies', 'mutatingadmissionpolicybindings'],
    }],
  },
  { severity: 2, text: 'Can mint tokens for ServiceAccounts', verbs: ['create'], targets: [{ group: CORE, resources: ['serviceaccounts/token'] }] },
  { severity: 2, text: 'Can mount any host path', verbs: ['create'], targets: [{ group: CORE, resources: ['persistentvolumes'] }] },
  {
    severity: 2, text: 'Lets pods here use these SecurityContextConstraints', verbs: ['use'],
    targets: [{ group: 'security.openshift.io', resources: ['securitycontextconstraints'] }],
  },
  { severity: 4, text: 'Can read every Secret value', named: 'Can read these Secrets', verbs: READ, targets: [{ group: CORE, resources: ['secrets'] }] },
  { severity: 4, text: 'Can run pods as any ServiceAccount here', verbs: ['create'], targets: CONTROLLERS },
  { severity: 4, text: 'Can run pods as any ServiceAccount here', verbs: CHANGE, targets: WORKLOAD_CONTROLLERS },
  { severity: 4, text: 'Can change what pods run', verbs: CHANGE, targets: [{ group: CORE, resources: ['pods'] }] },
  // get too: before 1.35 a WebSocket exec needs only get.
  { severity: 4, text: 'Can run commands in pods', verbs: ['create', 'get'], targets: [{ group: CORE, resources: ['pods/exec', 'pods/attach'] }] },
  {
    severity: 4, text: 'Can connect to pod ports', verbs: ANY,
    targets: [{ group: CORE, resources: ['pods/portforward', 'pods/proxy', 'services/proxy'] }],
  },
  { severity: 4, text: 'Can add debug containers to pods', verbs: CHANGE, targets: [{ group: CORE, resources: ['pods/ephemeralcontainers'] }] },
  { severity: 4, text: 'Can run commands in any pod on these nodes', verbs: ANY, targets: [{ group: CORE, resources: ['nodes/proxy'] }] },
  { severity: 5, text: 'Can relax Pod Security of a namespace', verbs: CHANGE, targets: [{ group: CORE, resources: ['namespaces'] }] },
]

/** A target resource: "userextras/" stands for every extra key. */
function grantsResource(rule: PolicyRule, resource: string): boolean {
  if (!resource.endsWith('/')) return resourceMatches(rule, resource)
  return rule.resources.some(r => r === '*' || r.startsWith('*/') || r.startsWith(resource))
}

/** Whether a rule grants the verb; with names, never create or deletecollection of a resource itself. */
function grantsVerb(rule: PolicyRule, verb: string, resource: string): boolean {
  if (rule.resourceNames.length > 0 && (verb === 'create' || verb === 'deletecollection') && !resource.includes('/')) return false
  if (verb.endsWith(':')) return rule.verbs.includes('*') || rule.verbs.some(v => v.startsWith(verb))
  return verbMatches(rule, verb)
}

function grantsRow(rule: PolicyRule, row: RiskRow): boolean {
  if (isUrlRule(rule) || rule.verbs.length === 0) return false
  return row.targets.some(target => apiGroupMatches(rule, target.group) && target.resources.some(resource =>
    // ANY rows are about subresources, where names never hold a verb back.
    grantsResource(rule, resource) && (row.verbs === ANY || row.verbs.some(verb => grantsVerb(rule, verb, resource)))))
}

/** A rule with "*" verbs on "*" resources. */
function isFullControl(rule: PolicyRule): boolean {
  return !isUrlRule(rule) && rule.verbs.includes('*') && rule.resources.includes('*')
}

/** Puts risks in severity order, each text once. */
export function sortRisks(risks: readonly Risk[]): Risk[] {
  const seen = new Set<string>()
  const out: Risk[] = []
  for (const risk of [...risks].sort((a, b) => a.severity - b.severity)) {
    if (seen.has(risk.text)) continue
    seen.add(risk.text)
    out.push(risk)
  }
  return out
}

/** The risks of a set of rules, in severity order. */
export function ruleRisks(rules: readonly PolicyRule[]): Risk[] {
  const out: Risk[] = []
  if (rules.some(isFullControl)) out.push({ severity: 1, text: 'Full control of these resources' })
  for (const row of ROWS) {
    const granting = rules.filter(rule => grantsRow(rule, row))
    if (granting.length === 0) continue
    const named = row.named && granting.every(rule => rule.resourceNames.length > 0)
    out.push({ severity: row.severity, text: named ? row.named! : row.text })
  }
  if (rules.some(rule => !isUrlRule(rule) && rule.verbs.length > 0 && rule.apiGroups.includes('*'))) {
    out.push({ severity: 5, text: 'Includes API groups added later' })
  }
  if (rules.some(rule => !isUrlRule(rule) && rule.verbs.length > 0 && rule.resources.includes('*'))) {
    out.push({ severity: 5, text: 'Includes every subresource (exec, token, proxy)' })
  }
  return sortRisks(out)
}

/** The collapsed summary: the first line of each severity group. */
export function collapsedRisks(risks: readonly Risk[]): Risk[] {
  const sorted = sortRisks(risks)
  return sorted.filter((risk, index) => index === 0 || sorted[index - 1].severity !== risk.severity)
}

// ─── labels and aggregation ─────────────────────────────────────────────────

const AGGREGATE_LABEL_PREFIX = 'rbac.authorization.k8s.io/aggregate-to-'
export const BUILT_IN_AGGREGATORS = ['view', 'edit', 'admin'] as const
export type BuiltInAggregator = typeof BUILT_IN_AGGREGATORS[number]

export const aggregateLabel = (role: BuiltInAggregator) => `${AGGREGATE_LABEL_PREFIX}${role}`

/** A ClusterRole as the pages read it: its labels, its aggregation selectors, whether it grants full control. */
export interface ClusterRoleFacts {
  name: string
  labels: Record<string, string>
  /** aggregationRule.clusterRoleSelectors; null: not an aggregating role. */
  selectors: unknown[] | null
  fullControl: boolean
}

/** The facts of a ClusterRole object. */
export function clusterRoleFacts(item: Record<string, unknown>): ClusterRoleFacts | null {
  const metadata = (item.metadata ?? {}) as { name?: unknown; labels?: unknown }
  if (typeof metadata.name !== 'string') return null
  const labels: Record<string, string> = {}
  if (typeof metadata.labels === 'object' && metadata.labels !== null) {
    for (const [key, value] of Object.entries(metadata.labels)) labels[key] = String(value ?? '')
  }
  const rule = (item.aggregationRule ?? null) as { clusterRoleSelectors?: unknown } | null
  const selectors = rule && Array.isArray(rule.clusterRoleSelectors) ? rule.clusterRoleSelectors : null
  const rules = Array.isArray(item.rules) ? item.rules : []
  const fullControl = rules.some(r => {
    const raw = (r ?? {}) as { verbs?: unknown; resources?: unknown }
    return Array.isArray(raw.verbs) && raw.verbs.includes('*') && Array.isArray(raw.resources) && raw.resources.includes('*')
  })
  return { name: metadata.name, labels, selectors, fullControl }
}

/** The ClusterRoles any of the selectors selects now (an aggregating role collects from them). */
export function selectedRoles(selectors: readonly unknown[], roles: readonly ClusterRoleFacts[], self = ''): ClusterRoleFacts[] {
  return roles.filter(role => role.name !== self && selectors.some(selector => selectorMatches(selector, role.labels)))
}

/**
 * The aggregating ClusterRoles that take in a role with these labels, on
 * through roles that take in those: each pass adds the aggregators whose
 * selectors match a role already taken in, so the depth is bounded by the
 * roles read.
 */
export function joinedAggregators(labels: Readonly<Record<string, string>>, roles: readonly ClusterRoleFacts[], self = ''): string[] {
  const aggregators = roles.filter(role => role.selectors !== null && role.name !== self)
  const joined: ClusterRoleFacts[] = []
  let frontier: Readonly<Record<string, string>>[] = [labels]
  while (frontier.length > 0) {
    const next = aggregators.filter(role => !joined.includes(role)
      && frontier.some(taken => role.selectors!.some(selector => selectorMatches(selector, taken))))
    joined.push(...next)
    frontier = next.map(role => role.labels)
  }
  return joined.map(role => role.name)
}

export interface AggregationInput {
  /** The object's labels. */
  labels: Readonly<Record<string, string>>
  /** The object's name (it does not take in itself). */
  name: string
  /** The object's own rules (Own rules), or null when it aggregates. */
  rules: readonly PolicyRule[] | null
  /** Its aggregation selectors, when it aggregates. */
  selectors: readonly unknown[] | null
  /** The cluster's ClusterRoles, or null when they could not be read. */
  roles: readonly ClusterRoleFacts[] | null
  /** The list stopped at its cap. */
  truncated: boolean
}

const NAMES_SHOWN = 5

/** "a, b, c, d, e and 2 more". */
export function namesText(names: readonly string[]): string {
  const head = names.slice(0, NAMES_SHOWN).join(', ')
  return names.length > NAMES_SHOWN ? `${head} and ${names.length - NAMES_SHOWN} more` : head
}

/** Every verb that changes objects: "Every viewer can change these". */
const ANY_WRITE = ['create', 'update', 'patch', 'delete', 'deletecollection']

/** What the object's labels and aggregation add: where its rules flow, and what an empty selector collects. */
export function aggregationRisks(input: AggregationInput): Risk[] {
  const out: Risk[] = []
  const emptySelector = input.selectors?.some(isEmptySelector) ?? false
  if (emptySelector) out.push({ severity: 1, text: 'Collects every ClusterRole, cluster-admin included' })

  const builtIn = BUILT_IN_AGGREGATORS.filter(role => input.labels[aggregateLabel(role)] === 'true')
  for (const role of builtIn) {
    const holders = role === 'view' ? 'Every viewer' : `Everyone bound to ${role}`
    if (input.selectors) {
      out.push({ severity: emptySelector ? 1 : 3, text: `${holders} gets whatever this role collects` })
      continue
    }
    if (role !== 'view' || !input.rules) continue
    const rules = input.rules.filter(rule => !isUrlRule(rule))
    if (rules.some(rule => ANY_WRITE.some(verb => verbMatches(rule, verb)))) {
      out.push({ severity: 3, text: 'Every viewer can change these' })
    }
    if (rules.some(rule => apiGroupMatches(rule, CORE) && resourceMatches(rule, 'secrets') && READ.some(verb => verbMatches(rule, verb)))) {
      out.push({ severity: 3, text: 'Every viewer can read Secret values' })
    }
  }

  // Without labels a role is still taken in by a selector that is empty or
  // only excludes (NotIn, DoesNotExist); "can't check" is said only about labels.
  const labelled = Object.keys(input.labels).length > 0
  const cantCheck = { severity: 2 as const, text: "Can't check which aggregating ClusterRoles these labels join" }
  if (!input.roles) return sortRisks(labelled ? [...out, cantCheck] : out)
  const joined = joinedAggregators(input.labels, input.roles, input.name)
  if (joined.length > 0) {
    const lead = labelled ? 'These labels add the rules to' : 'Its rules are added to'
    out.push({ severity: 2, text: `${lead}${input.truncated ? ' at least' : ''}: ${namesText(joined)}` })
  } else if (input.truncated && labelled) {
    out.push(cantCheck)
  }
  return sortRisks(out)
}
