/**
 * dependents.test.ts — the objects made after a page's own: one manifest with
 * them for the preview and Open in YAML; the objects outside the created
 * namespace caught; the second call's answer read per object (only CREATED a
 * creation, AlreadyExists "already there", a missing result a failure); and
 * what the notifications say, the consequence from the set that exists.
 */
import { describe, it, expect } from 'vitest'
import { parseAllManifests } from '@/lib/manifestYaml'
import type { ApplyManifestResponse, ResourceApplyResult } from '@/services/adapters/types'
import {
  allFailed, dependentsManifest, dependentsReport, readDependents, strayDependents, withDependents, type Dependents,
} from '../dependents'
import { namespaceDependents } from '../namespaceKinds'

const both = (ns = 'team-b'): Dependents => namespaceDependents({ deny: true, allowSameNamespace: true }, ns)!

function result(name: string, index: number, extra: Partial<ResourceApplyResult>): ResourceApplyResult {
  return {
    documentIndex: index, apiVersion: 'networking.k8s.io/v1', kind: 'NetworkPolicy', name, namespace: 'team-b',
    status: 'SUCCESS', ...extra,
  }
}

const answer = (results: ResourceApplyResult[], message = ''): ApplyManifestResponse =>
  ({ success: true, status: 'SUCCESS', message, results })

describe('dependents', () => {
  it('joins the object and its dependents into one manifest, and leaves a lone object as it is', () => {
    const text = withDependents('kind: Namespace\nmetadata:\n  name: team-b\n', both())
    const docs = parseAllManifests(text).map(doc => doc.toJSON())
    expect(docs.map(doc => [doc.kind, doc.metadata.name])).toEqual([
      ['Namespace', 'team-b'], ['NetworkPolicy', 'default-deny-ingress'], ['NetworkPolicy', 'allow-same-namespace'],
    ])
    expect(withDependents('kind: Namespace\n', null)).toBe('kind: Namespace\n')
    expect(parseAllManifests(dependentsManifest(both()))).toHaveLength(2)
  })

  it('catches an object outside the namespace it belongs to', () => {
    expect(strayDependents(both('team-b'), 'team-b')).toEqual([])
    expect(strayDependents(both('team-b'), 'team-c')).toHaveLength(2)
    const changed = both('team-b')
    ;(changed.objects[1].object.metadata as Record<string, unknown>).namespace = 'other'
    expect(strayDependents(changed, 'team-b').map(dep => dep.name)).toEqual(['allow-same-namespace'])
  })

  it('reads each object of the second answer: only CREATED is a creation', () => {
    const outcomes = readDependents(answer([
      result('default-deny-ingress', 0, { action: 'CREATED' }),
      result('allow-same-namespace', 1, { status: 'FAILED', reason: 'Forbidden', errorMessage: 'denied by policy' }),
    ]), both())
    expect(outcomes.map(o => [o.object.name, o.state, o.reason])).toEqual([
      ['default-deny-ingress', 'created', ''], ['allow-same-namespace', 'failed', 'denied by policy'],
    ])
    const updated = readDependents(answer([result('default-deny-ingress', 0, { action: 'UPDATED' })]), both())
    expect(updated[0].state).toBe('failed')
    expect(updated[1]).toMatchObject({ state: 'failed', reason: 'no answer from the server' })
  })

  it('says an object a policy engine made already "already there"', () => {
    const outcomes = readDependents(answer([
      result('default-deny-ingress', 0, { status: 'FAILED', reason: 'AlreadyExists', errorMessage: 'exists' }),
      result('allow-same-namespace', 1, { action: 'CREATED' }),
    ]), both())
    const report = dependentsReport(outcomes, both(), 'team-b')
    expect(report.failure).toBeNull()
    expect(report.note).toBe('with NetworkPolicy default-deny-ingress (already there), NetworkPolicy allow-same-namespace')
  })

  it('names the failure and what follows from the policies that exist', () => {
    const outcomes = readDependents(answer([
      result('default-deny-ingress', 0, { action: 'CREATED' }),
      result('allow-same-namespace', 1, { status: 'FAILED', reason: 'Invalid', errorMessage: 'spec.ingress: Invalid value.' }),
    ]), both())
    expect(dependentsReport(outcomes, both(), 'team-b')).toEqual({
      note: 'with NetworkPolicy default-deny-ingress',
      failure: {
        title: 'NetworkPolicy allow-same-namespace was not created in team-b',
        message: "NetworkPolicy allow-same-namespace: spec.ingress: Invalid value. Pods in team-b can't reach each other.",
      },
    })
  })

  it('never calls the traffic open when only allow-same-namespace exists', () => {
    const outcomes = readDependents(answer([
      result('default-deny-ingress', 0, { status: 'FAILED', reason: 'Forbidden', errorMessage: 'no' }),
      result('allow-same-namespace', 1, { action: 'CREATED' }),
    ]), both())
    expect(dependentsReport(outcomes, both(), 'team-b').failure?.message)
      .toBe('NetworkPolicy default-deny-ingress: no. allow-same-namespace alone still keeps out traffic from other namespaces.')
  })

  it('reports everything failed with one reason', () => {
    const report = dependentsReport(allFailed(both(), 'connection reset'), both(), 'team-b')
    expect(report.note).toBe('')
    expect(report.failure).toEqual({
      title: '2 objects were not created in team-b',
      message: 'NetworkPolicy default-deny-ingress: connection reset. NetworkPolicy allow-same-namespace: connection reset. '
        + 'Incoming traffic to pods in team-b is not restricted.',
    })
  })
})
