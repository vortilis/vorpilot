/**
 * namespaceKinds.test.ts — the Namespace page's rules: no namespace of its
 * own; the policies the boxes make (none unticked, the second only under the
 * first); what follows a partial create; the question before Open in YAML
 * for an existing namespace, one that could not be checked, and none.
 */
import { describe, it, expect } from 'vitest'
import {
  initialNamespace, namespaceDependents, openInYamlQuestion, policyConsequence, policyDeniedText, policyObjects,
} from '../namespaceKinds'

describe('namespaceKinds', () => {
  it('starts without a namespace', () => {
    expect(initialNamespace()).toEqual({ apiVersion: 'v1', kind: 'Namespace', metadata: {} })
  })

  it('makes default-deny-ingress, and allow-same-namespace only under it', () => {
    expect(policyObjects({ deny: false, allowSameNamespace: true }, 'b')).toEqual([])
    expect(namespaceDependents({ deny: false, allowSameNamespace: false }, 'b')).toBeNull()
    const [deny] = policyObjects({ deny: true, allowSameNamespace: false }, 'b')
    expect(deny.object).toEqual({
      apiVersion: 'networking.k8s.io/v1', kind: 'NetworkPolicy',
      metadata: { name: 'default-deny-ingress', namespace: 'b' },
      spec: { podSelector: {}, policyTypes: ['Ingress'] },
    })
    const [, allow] = policyObjects({ deny: true, allowSameNamespace: true }, 'b')
    expect(allow.object.spec).toEqual({ podSelector: {}, policyTypes: ['Ingress'], ingress: [{ from: [{ podSelector: {} }] }] })
  })

  it('says what follows from the policies that exist', () => {
    const both = { deny: true, allowSameNamespace: true }
    expect(policyConsequence(both, 'b', ['default-deny-ingress'])).toBe("Pods in b can't reach each other.")
    expect(policyConsequence(both, 'b', ['allow-same-namespace'])).toContain('still keeps out')
    expect(policyConsequence(both, 'b', [])).toBe('Incoming traffic to pods in b is not restricted.')
    expect(policyConsequence(both, 'b', ['default-deny-ingress', 'allow-same-namespace'])).toBeNull()
  })

  it('asks before Open in YAML about a namespace that exists or could not be checked', () => {
    expect(openInYamlQuestion('missing', 'b', true)).toBeNull()
    expect(openInYamlQuestion('exists', 'b', true)?.message).toBe('In Deploy the policies would be added to it and its labels changed.')
    expect(openInYamlQuestion('exists', 'b', false)?.message).toBe('In Deploy the policies would be added to it.')
    expect(openInYamlQuestion('unknown', 'b', false)).toEqual({
      title: 'Could not check whether b exists', message: 'If it does, Deploy adds the policies to it.',
    })
  })

  it('says why Create is blocked and how to go on', () => {
    expect(policyDeniedText('b')).toBe(
      "You don't have permission to create NetworkPolicies in b. Uncheck to create the namespace without them.")
  })
})
