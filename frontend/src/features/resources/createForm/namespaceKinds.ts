/**
 * namespaceKinds.ts — the Namespace create page's rules: the new object, the
 * NetworkPolicies its boxes make after it (dependents.ts) and what the page
 * says around them. Pure.
 *
 * "Deny incoming traffic" makes default-deny-ingress: every pod of the
 * namespace selected, Ingress listed, no rule — nothing may reach the pods.
 * "Allow traffic between its pods" (only under it) adds allow-same-namespace:
 * every pod may be reached from the pods of this namespace. Any policy that
 * selects a pod for Ingress isolates it, so allow-same-namespace alone still
 * keeps out every other namespace; the notification of a partial create says
 * so instead of calling the traffic open.
 */
import type { Dependents, DependentObject } from './dependents'

export const DENY_POLICY = 'default-deny-ingress'
export const ALLOW_POLICY = 'allow-same-namespace'

/** The boxes of the page; both start unticked. */
export interface PolicyChoice {
  deny: boolean
  allowSameNamespace: boolean
}

/** A new Namespace: no namespace of its own, whatever the address's ?ns= says. */
export function initialNamespace(): Record<string, unknown> {
  return { apiVersion: 'v1', kind: 'Namespace', metadata: {} }
}

function policy(name: string, namespace: string, spec: Record<string, unknown>): DependentObject {
  return {
    kind: 'NetworkPolicy',
    name,
    namespace,
    object: { apiVersion: 'networking.k8s.io/v1', kind: 'NetworkPolicy', metadata: { name, namespace }, spec },
  }
}

/** The policies the boxes ask for in a namespace, in the order they are created. */
export function policyObjects(choice: PolicyChoice, namespace: string): DependentObject[] {
  if (!choice.deny) return []
  const out = [policy(DENY_POLICY, namespace, { podSelector: {}, policyTypes: ['Ingress'] })]
  if (choice.allowSameNamespace) {
    out.push(policy(ALLOW_POLICY, namespace, { podSelector: {}, policyTypes: ['Ingress'], ingress: [{ from: [{ podSelector: {} }] }] }))
  }
  return out
}

/**
 * What follows when only some of the policies were created (by name): said
 * after the failures, from the set that exists now.
 */
export function policyConsequence(choice: PolicyChoice, namespace: string, created: readonly string[]): string | null {
  const deny = created.includes(DENY_POLICY)
  const allow = created.includes(ALLOW_POLICY)
  if (deny && choice.allowSameNamespace && !allow) return `Pods in ${namespace} can't reach each other.`
  if (!deny && allow) return `${ALLOW_POLICY} alone still keeps out traffic from other namespaces.`
  if (!deny && !allow) return `Incoming traffic to pods in ${namespace} is not restricted.`
  return null
}

/** The page's dependents for a namespace name, or null when no box is ticked. */
export function namespaceDependents(choice: PolicyChoice, namespace: string): Dependents | null {
  // A copy: the consequence is read after the second call, and the boxes may have changed by then.
  const fixed = { ...choice }
  const objects = policyObjects(fixed, namespace)
  if (objects.length === 0) return null
  return { objects, consequence: created => policyConsequence(fixed, namespace, created) }
}

/** Why Create is blocked while the box is ticked and NetworkPolicies may not be created there. */
export function policyDeniedText(namespace: string): string {
  return `You don't have permission to create NetworkPolicies in ${namespace}. Uncheck to create the namespace without them.`
}

export type NamespaceCheck = 'missing' | 'exists' | 'unknown'

/**
 * The question before Open in YAML with policies ticked: Deploy applies to
 * whatever is there, so a namespace that exists gets the policies (and the
 * form's labels). null: nothing to ask (the namespace is not there).
 */
export function openInYamlQuestion(
  check: NamespaceCheck, namespace: string, setsLabels: boolean,
): { title: string; message: string } | null {
  if (check === 'missing') return null
  if (check === 'exists') {
    return {
      title: `${namespace} already exists`,
      message: setsLabels
        ? 'In Deploy the policies would be added to it and its labels changed.'
        : 'In Deploy the policies would be added to it.',
    }
  }
  return {
    title: `Could not check whether ${namespace} exists`,
    message: 'If it does, Deploy adds the policies to it.',
  }
}
