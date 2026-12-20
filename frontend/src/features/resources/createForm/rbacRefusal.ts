/**
 * rbacRefusal.ts — the API server's RBAC refusals of a create, read into
 * plain text for the RBAC create pages. Pure.
 *
 * Escalation: a Role, ClusterRole or binding that would grant more than its
 * creator holds through RBAC is refused (403) before any validation, with
 *
 *   user "<name>" (groups=["a" "b"]) is attempting to grant RBAC permissions not currently held:
 *   {APIGroups:[""], Resources:["nodes"], Verbs:["get"]}
 *   {NonResourceURLs:["/metrics"], Verbs:["get"]}; resolution errors: [...]
 *
 * (rbac validation's CompactString: each key optional, values Go %q strings
 * joined by spaces). Scout prefixes it ("failed to create resource: …"). The
 * account is the one the server names — Scout's ServiceAccount on Server CE,
 * the signed-in user where Scout impersonates — so the text never guesses it.
 * The groups and resolution errors are left out; at most MAX_MISSING rules
 * are listed.
 *
 * Aggregation: a ClusterRole with an aggregationRule needs full permissions to
 * create. A binding to a role that is not there is refused NotFound, unless
 * the creator may bind that role (bind on it, even by name) or is in
 * system:masters; that lands on the role's name. Anything else
 * (an admission webhook, another 403, a missing namespace) is shown as the
 * server said it.
 */
import { ruleOf, ruleSummary } from './rbacRules'

const ESCALATION = 'is attempting to grant RBAC permissions not currently held:'
const AGGREGATION = 'must have cluster-admin privileges to use the aggregationRule'
export const MAX_MISSING = 10

/** A Go %q string ("…" with escapes) as text; the raw text when it cannot be read. */
function unquote(quoted: string): string {
  const json = quoted.replace(/\\x([0-9a-fA-F]{2})/g, '\\u00$1').replace(/\\U([0-9a-fA-F]{8})/g, (_, hex: string) =>
    String.fromCodePoint(parseInt(hex, 16)))
  try {
    const value = JSON.parse(json) as unknown
    return typeof value === 'string' ? value : quoted.slice(1, -1)
  } catch {
    return quoted.slice(1, -1)
  }
}

/** The %q strings of a text, in order. */
function quotedStrings(text: string): string[] {
  return [...text.matchAll(/"(?:[^"\\]|\\.)*"/g)].map(match => unquote(match[0]))
}

const KEYS: Record<string, 'apiGroups' | 'resources' | 'nonResourceURLs' | 'resourceNames' | 'verbs'> = {
  APIGroups: 'apiGroups', Resources: 'resources', NonResourceURLs: 'nonResourceURLs', ResourceNames: 'resourceNames', Verbs: 'verbs',
}

/** One CompactString line as a rule, or null when it is not one. */
export function parseCompactRule(line: string): Record<string, string[]> | null {
  const text = line.trim()
  if (!text.startsWith('{') || !text.endsWith('}')) return null
  const rule: Record<string, string[]> = {}
  // Key:[…], where the values are %q strings: a "]" inside one does not end the list.
  const pattern = /(APIGroups|Resources|NonResourceURLs|ResourceNames|Verbs):\[((?:"(?:[^"\\]|\\.)*"|[^\]"])*)\]/g
  for (const match of text.matchAll(pattern)) rule[KEYS[match[1]]] = quotedStrings(match[2])
  return Object.keys(rule).length > 0 ? rule : null
}

export interface EscalationRefusal {
  account: string
  /** The rules the account lacks, as summary lines. */
  missing: string[]
}

/** An escalation refusal's account and missing rules, or null when the message is not one. */
export function parseEscalation(message: string): EscalationRefusal | null {
  const at = message.indexOf(ESCALATION)
  if (at === -1) return null
  // The account is the %q right before " (groups=": an object's name may hold 'user "…"' itself.
  const user = /user ("(?:[^"\\]|\\.)*") \(groups=/.exec(message.slice(0, at))
  const account = user ? unquote(user[1]) : 'the account'
  let body = message.slice(at + ESCALATION.length)
  const tail = body.indexOf('; resolution errors:')
  if (tail !== -1) body = body.slice(0, tail)
  const missing = body.split('\n').map(parseCompactRule).filter((rule): rule is Record<string, string[]> => rule !== null)
    .map(rule => ruleSummary(ruleOf(rule)))
  return { account, missing }
}

/** The plain text of an escalation refusal; binding: the creator might bind the role instead. */
export function escalationText(refusal: EscalationRefusal, binding: boolean): string {
  const lead = binding
    ? `Refused: ${refusal.account} can grant only permissions its RBAC roles give it, or it needs permission to bind this role.`
    : `Refused: ${refusal.account} can grant only permissions its RBAC roles give it.`
  if (refusal.missing.length === 0) return lead
  const shown = refusal.missing.slice(0, MAX_MISSING).map(line => `• ${line}`)
  const more = refusal.missing.length - MAX_MISSING
  if (more > 0) shown.push(`and ${more} more`)
  return [`${lead} Missing:`, ...shown].join('\n')
}

/**
 * A general error of a role's create, rewritten when it is an RBAC refusal.
 * An escalation whose rules could not be read (the format drifted) keeps the
 * server's text under the plain line, so what is missing is never lost.
 */
export function roleRefusalText(message: string, binding = false): string {
  const escalation = parseEscalation(message)
  if (escalation?.missing.length === 0) return `${escalationText(escalation, binding)}\n${message}`
  if (escalation) return escalationText(escalation, binding)
  if (message.includes(AGGREGATION)) return 'Refused: creating an aggregated ClusterRole needs full cluster admin permissions.'
  return message
}

/**
 * Whether a refusal says the bound role (roleName) is not there, not a
 * missing namespace. The API server names it with the binding's resource
 * ('rolebindings.rbac.authorization.k8s.io "view" not found', seen on k3s
 * 1.35) or the role's: either way the quoted name is the role's.
 */
export function isRoleNotFound(message: string, roleName: string): boolean {
  if (!roleName) return false
  const quoted = JSON.stringify(roleName).replace(/[.*+?^${}()|[\]\\]/g, '\\$&')
  return new RegExp(`\\b(cluster)?role(binding)?s\\.rbac\\.authorization\\.k8s\\.io ${quoted} not found`).test(message)
}
