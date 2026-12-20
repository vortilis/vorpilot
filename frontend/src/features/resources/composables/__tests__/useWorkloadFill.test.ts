/**
 * useWorkloadFill.test.ts — a label selector filled from a workload: the
 * workload's whole selector written (conditions too) with the old one's label
 * rows gone, a question before a selector already entered is replaced (and
 * nothing changed on cancel), nothing written when the rule or peer went or
 * changed variant during the read, a peer followed when one before it went,
 * why a read failed said under that selector's button only; the
 * facts kept of a workload (replicas, real port names, DaemonSet without
 * replicas).
 */
import { describe, it, expect, afterEach, vi } from 'vitest'
import { effectScope, reactive, ref, type EffectScope } from 'vue'
import { ConnectError, Code } from '@connectrpc/connect'

let getResource = vi.fn()
vi.mock('@/services/scoutClient', () => ({
  useScoutClient: () => ({ getResource: (...args: unknown[]) => getResource(...args), listResources: vi.fn() }),
}))
const confirm = vi.fn(async () => 'confirm')
vi.mock('@/stores/actionDialogsStore', () => ({ useActionDialogsStore: () => ({ confirm }) }))

import { useSelectorFill } from '../useWorkloadFill'
import { createDoc, readRows, removeElement, writeRows, type FormDoc } from '../../createForm/formDoc'
import { setPeerKind } from '../../createForm/networkPolicyKinds'
import { selectorFacts } from '../../createForm/selectorFacts'

const scopes: EffectScope[] = []

const DEPLOYMENT = {
  metadata: { name: 'web' },
  spec: {
    replicas: 3,
    selector: { matchLabels: { app: 'web' }, matchExpressions: [{ key: 'tier', operator: 'In', values: ['front'] }] },
    template: { spec: { containers: [{ ports: [{ containerPort: 8080, name: 'http' }, { containerPort: 9090 }] }] } },
  },
}

function setup() {
  const doc = reactive(createDoc({ spec: { podSelector: {} } })) as FormDoc
  const scope = effectScope()
  scopes.push(scope)
  const fill = scope.run(() => useSelectorFill('prod', ref('team-a'), doc, ['deployments']))!
  return { doc, fill }
}

afterEach(() => {
  scopes.splice(0).forEach(scope => scope.stop())
  confirm.mockClear()
})

describe('selectorFacts', () => {
  it('keeps the whole selector, replicas and the ports with their real names', () => {
    expect(selectorFacts('deployments', DEPLOYMENT)).toEqual({
      selector: { matchLabels: { app: 'web' }, matchExpressions: [{ key: 'tier', operator: 'In', values: ['front'] }] },
      replicas: 3,
      ports: [{ port: 8080, protocol: 'TCP', name: 'http' }, { port: 9090, protocol: 'TCP' }],
    })
  })

  it('has no replicas for a DaemonSet and 1 when the field is unset', () => {
    expect(selectorFacts('daemonsets', DEPLOYMENT).replicas).toBeUndefined()
    expect(selectorFacts('statefulsets', { spec: { selector: { matchLabels: { app: 'db' } } } }).replicas).toBe(1)
  })
})

describe('useSelectorFill', () => {
  it('writes the whole selector over an empty one, without asking', async () => {
    getResource = vi.fn().mockResolvedValue({ object: DEPLOYMENT })
    const { doc, fill } = setup()
    const facts = await fill.fillAt(['spec', 'podSelector'], 'deployments', 'web')
    expect(confirm).not.toHaveBeenCalled()
    expect(facts?.replicas).toBe(3)
    expect(doc.object.spec).toEqual({ podSelector: DEPLOYMENT.spec.selector })
  })

  it('asks before replacing a selector, and drops the old label rows', async () => {
    getResource = vi.fn().mockResolvedValue({ object: DEPLOYMENT })
    const { doc, fill } = setup()
    writeRows(doc, ['spec', 'podSelector', 'matchLabels'], [{ id: 1, key: 'old', value: 'x' }, { id: 2, key: '', value: '' }])
    confirm.mockResolvedValueOnce('cancel')
    expect(await fill.fillAt(['spec', 'podSelector'], 'deployments', 'web')).toBeNull()
    expect(doc.object.spec).toEqual({ podSelector: { matchLabels: { old: 'x' } } })
    await fill.fillAt(['spec', 'podSelector'], 'deployments', 'web')
    expect(confirm).toHaveBeenCalledTimes(2)
    expect(readRows(doc, ['spec', 'podSelector', 'matchLabels']).map(row => row.key)).toEqual(['app'])
  })

  it('writes nothing when the rule or the peer changed while the workload was read', async () => {
    const peer = ['spec', 'ingress', 0, 'from', 0]
    const object = () => ({ spec: { podSelector: {}, ingress: [{ from: [{ podSelector: {} }] }] } })
    for (const change of [
      (doc: FormDoc) => removeElement(doc, ['spec', 'ingress'], 0),
      (doc: FormDoc) => setPeerKind(doc, peer, 'ipBlock'),
    ]) {
      let answer: (value: unknown) => void = () => {}
      getResource = vi.fn(() => new Promise(resolve => { answer = resolve }))
      const doc = reactive(createDoc(object())) as FormDoc
      const scope = effectScope()
      scopes.push(scope)
      const fill = scope.run(() => useSelectorFill('prod', ref('team-a'), doc, ['deployments']))!
      const filling = fill.fillAt([...peer, 'podSelector'], 'deployments', 'web')
      change(doc)
      const before = JSON.stringify(doc.object)
      answer({ object: DEPLOYMENT })
      expect(await filling).toBeNull()
      expect(JSON.stringify(doc.object)).toBe(before)
    }
  })

  it('follows its peer when one before it is removed', async () => {
    let answer: (value: unknown) => void = () => {}
    getResource = vi.fn(() => new Promise(resolve => { answer = resolve }))
    const doc = reactive(createDoc({ spec: { ingress: [{ from: [{ podSelector: {} }, { podSelector: {} }] }] } })) as FormDoc
    const scope = effectScope()
    scopes.push(scope)
    const fill = scope.run(() => useSelectorFill('prod', ref('team-a'), doc, ['deployments']))!
    const filling = fill.fillAt(['spec', 'ingress', 0, 'from', 1, 'podSelector'], 'deployments', 'web')
    removeElement(doc, ['spec', 'ingress', 0, 'from'], 0)
    answer({ object: DEPLOYMENT })
    await filling
    expect(doc.object.spec).toEqual({ ingress: [{ from: [{ podSelector: DEPLOYMENT.spec.selector }] }] })
  })

  it('says why the workload could not be read', async () => {
    getResource = vi.fn().mockRejectedValue(new ConnectError('no', Code.PermissionDenied))
    const { doc, fill } = setup()
    expect(await fill.fillAt(['spec', 'podSelector'], 'deployments', 'web')).toBeNull()
    expect(fill.noteFor(['spec', 'podSelector'])).toBe("You don't have permission to read this Deployment.")
    // Only under the button of that selector.
    expect(fill.noteFor(['spec', 'ingress', 0, 'from', 0, 'podSelector'])).toBe('')
    expect(doc.object.spec).toEqual({ podSelector: {} })
  })
})
