/**
 * affinity.test.ts — the Affinity dialog's logic: the pod spec round trip
 * (what the form does not edit is kept), the merge patch (only the three
 * fields, nulls for what is gone, the CronJob path), the scheduler's view of
 * a node (operators, OR of terms, taints and tolerations, cordon, DaemonSet
 * tolerations), and the nodes' summary for suggestions.
 */
import { describe, expect, it } from 'vitest'
import { formFromPodSpec, keptNotes, normalizedForm, podSpecFieldsFromForm, podSpecOf, type AffinityForm } from '../affinityModel'
import { affinityMergePatch } from '../affinityPatch'
import {
  daemonSetTolerations, fitsNode, labelKeyItems, labelValueItems, matchesExpression, matchesTerm, nodeInfoOf, summarizeNodes,
  tolerates, type NodeInfo,
} from '../nodeScheduling'
import { parseWeight } from '../weight'

const spec = {
  containers: [{ name: 'app' }],
  nodeSelector: { disk: 'ssd', team: 'a' },
  tolerations: [{ key: 'gpu', operator: 'Exists', effect: 'NoSchedule' }],
  affinity: {
    nodeAffinity: {
      requiredDuringSchedulingIgnoredDuringExecution: {
        nodeSelectorTerms: [
          { matchExpressions: [{ key: 'zone', operator: 'In', values: ['a', 'b'] }] },
          { matchFields: [{ key: 'metadata.name', operator: 'In', values: ['n9'] }] },
        ],
      },
      preferredDuringSchedulingIgnoredDuringExecution: [
        { weight: 20, preference: { matchExpressions: [{ key: 'arch', operator: 'In', values: ['arm64'] }] } },
      ],
    },
    podAntiAffinity: {
      preferredDuringSchedulingIgnoredDuringExecution: [{
        weight: 50,
        podAffinityTerm: { topologyKey: 'kubernetes.io/hostname', labelSelector: { matchLabels: { app: 'web' } }, namespaces: ['web'] },
      }],
    },
  },
}

describe('affinity model', () => {
  it('reads every field and gives back the same spec fields', () => {
    const form = formFromPodSpec(spec)
    expect(form.nodeSelector).toEqual([{ key: 'disk', value: 'ssd' }, { key: 'team', value: 'a' }])
    expect(form.required).toHaveLength(2)
    expect(form.preferred[0]).toMatchObject({ weight: 20 })
    expect(form.podRules[0]).toMatchObject({ kind: 'anti-affinity', mode: 'preferred', weight: 50, topologyKey: 'kubernetes.io/hostname' })
    const out = podSpecFieldsFromForm(form)
    expect(out.nodeSelector).toEqual(spec.nodeSelector)
    expect(out.tolerations).toEqual(spec.tolerations)
    expect(out.affinity).toEqual({ ...spec.affinity, podAffinity: null, podAntiAffinity: { ...spec.affinity.podAntiAffinity, requiredDuringSchedulingIgnoredDuringExecution: null } })
  })

  it('names what it keeps without editing', () => {
    expect(keptNotes(formFromPodSpec(spec))).toEqual(['node term matchFields', 'pod term namespaces'])
  })

  it('finds the pod spec per kind', () => {
    expect(podSpecOf({ spec: { template: { spec } } }, 'deployments')).toBe(spec)
    expect(podSpecOf({ spec: { jobTemplate: { spec: { template: { spec } } } } }, 'cronjobs')).toBe(spec)
    expect(podSpecOf({}, 'jobs')).toBeUndefined()
    expect(podSpecOf({ spec: { template: { spec } } }, 'apps.daemonsets')).toBe(spec)
  })

  it('reads a weight as typed, ignoring an empty field', () => {
    expect(parseWeight('')).toBeUndefined()
    expect(parseWeight('8')).toBe(8)
    expect(parseWeight('250')).toBe(100)
    expect(parseWeight(0)).toBe(1)
  })

  it('drops values of Exists and empty rows', () => {
    const form: AffinityForm = {
      nodeSelector: [{ key: ' ', value: 'x' }], preferred: [], podRules: [],
      required: [{ expressions: [{ key: 'gpu', operator: 'Exists', values: ['ignored'] }, { key: '', operator: 'In', values: [] }], kept: {} }],
      tolerations: [{ key: '', operator: 'Exists', value: 'v', effect: '' }],
    }
    expect(podSpecFieldsFromForm(form)).toEqual({
      nodeSelector: null,
      affinity: { nodeAffinity: { requiredDuringSchedulingIgnoredDuringExecution: { nodeSelectorTerms: [{ matchExpressions: [{ key: 'gpu', operator: 'Exists' }] }] }, preferredDuringSchedulingIgnoredDuringExecution: null }, podAffinity: null, podAntiAffinity: null },
      tolerations: [{ operator: 'Exists' }],
    })
  })

  it('keeps a pod term without labelSelector without one, and an empty one as it was', () => {
    const anti = (term: object) => formFromPodSpec({ affinity: { podAntiAffinity: { requiredDuringSchedulingIgnoredDuringExecution: [term] } } })
    const none = podSpecFieldsFromForm(anti({ topologyKey: 'kubernetes.io/hostname' }))
    expect((none.affinity?.podAntiAffinity as { requiredDuringSchedulingIgnoredDuringExecution: object[] }).requiredDuringSchedulingIgnoredDuringExecution)
      .toEqual([{ topologyKey: 'kubernetes.io/hostname' }])
    const all = anti({ topologyKey: 'kubernetes.io/hostname', labelSelector: {} })
    expect(keptNotes(all)).toEqual([])
    expect((podSpecFieldsFromForm(all).affinity?.podAntiAffinity as { requiredDuringSchedulingIgnoredDuringExecution: object[] }).requiredDuringSchedulingIgnoredDuringExecution)
      .toEqual([{ topologyKey: 'kubernetes.io/hostname', labelSelector: {} }])
    // Labels added in the form replace the empty selector.
    all.podRules[0].matchLabels = [{ key: 'app', value: 'api' }]
    expect((podSpecFieldsFromForm(all).affinity?.podAntiAffinity as { requiredDuringSchedulingIgnoredDuringExecution: object[] }).requiredDuringSchedulingIgnoredDuringExecution)
      .toEqual([{ topologyKey: 'kubernetes.io/hostname', labelSelector: { matchLabels: { app: 'api' } } }])
  })

  it('keeps empty values as read, cleans only typed ones', () => {
    const read = { matchExpressions: [{ key: 'role', operator: 'In', values: ['', 'a'] }] }
    const form = formFromPodSpec({ affinity: { nodeAffinity: { requiredDuringSchedulingIgnoredDuringExecution: { nodeSelectorTerms: [read] } } } })
    const terms = () => (podSpecFieldsFromForm(form).affinity?.nodeAffinity as { requiredDuringSchedulingIgnoredDuringExecution: { nodeSelectorTerms: object[] } })
      .requiredDuringSchedulingIgnoredDuringExecution.nodeSelectorTerms
    expect(terms()).toEqual([read])
    expect(matchesExpression({ role: '' }, form.required[0].expressions[0])).toBe(true)
    form.required[0].expressions[0] = { key: 'role', operator: 'In', values: [' b', ''], typed: true }
    expect(terms()).toEqual([{ matchExpressions: [{ key: 'role', operator: 'In', values: ['b'] }] }])
  })

  it('keeps a toleration operator it does not know and names it', () => {
    const form = formFromPodSpec({ tolerations: [{ key: 'cpu', operator: 'Gt', value: '4', effect: 'NoSchedule' }, { key: 'x', value: 'y' }] })
    expect(podSpecFieldsFromForm(form).tolerations).toEqual([
      { key: 'cpu', operator: 'Gt', value: '4', effect: 'NoSchedule' },
      { key: 'x', operator: 'Equal', value: 'y' },
    ])
    expect(keptNotes(form)).toEqual(['toleration operator Gt'])
    expect(tolerates(form.tolerations[0], { key: 'cpu', value: '8', effect: 'NoSchedule' })).toBe(false)
  })

  it('normalizes to what is written: empty rows gone', () => {
    const form = formFromPodSpec({})
    form.required = [{ expressions: [{ key: '', operator: 'In', values: [] }], kept: {} }]
    form.tolerations = [{ key: '', operator: 'Equal', value: '', effect: '' }]
    expect(normalizedForm(form)).toEqual(formFromPodSpec({}))
  })
})

describe('affinity merge patch', () => {
  it('touches only the three fields, nulls a dropped selector key and an emptied field', () => {
    const form = formFromPodSpec(spec)
    form.nodeSelector = [{ key: 'disk', value: 'nvme' }]
    form.tolerations = []
    form.required = []
    form.preferred = []
    form.podRules = []
    expect(affinityMergePatch('deployments', spec, form)).toEqual({
      spec: { template: { spec: { nodeSelector: { disk: 'nvme', team: null }, affinity: null, tolerations: null } } },
    })
  })

  it('nests at the CronJob path and refuses other kinds', () => {
    const patch = affinityMergePatch('cronjobs', undefined, formFromPodSpec({}))
    expect(patch).toEqual({ spec: { jobTemplate: { spec: { template: { spec: { nodeSelector: null, affinity: null, tolerations: null } } } } } })
    expect(() => affinityMergePatch('jobs', undefined, formFromPodSpec({}))).toThrow()
  })
})

describe('node scheduling', () => {
  const node = (name: string, labels: Record<string, string>, taints: NodeInfo['taints'] = [], unschedulable = false): NodeInfo => ({ name, labels, taints, unschedulable })

  it('evaluates operators', () => {
    const labels = { zone: 'a', cpu: '8' }
    expect(matchesExpression(labels, { key: 'zone', operator: 'In', values: ['a'] })).toBe(true)
    expect(matchesExpression(labels, { key: 'zone', operator: 'NotIn', values: ['a'] })).toBe(false)
    expect(matchesExpression(labels, { key: 'gpu', operator: 'NotIn', values: ['x'] })).toBe(true)
    expect(matchesExpression(labels, { key: 'gpu', operator: 'DoesNotExist', values: [] })).toBe(true)
    expect(matchesExpression(labels, { key: 'cpu', operator: 'Gt', values: ['4'] })).toBe(true)
    expect(matchesExpression(labels, { key: 'cpu', operator: 'Lt', values: ['4'] })).toBe(false)
  })

  it('places by selector, any required term, taints and cordon', () => {
    const form = formFromPodSpec(spec)
    expect(fitsNode(node('n1', { disk: 'ssd', team: 'a', zone: 'b' }, [{ key: 'gpu', value: '', effect: 'NoSchedule' }]), form)).toEqual({ fits: true })
    expect(fitsNode(node('n9', { disk: 'ssd', team: 'a' }), form)).toEqual({ fits: true }) // matchFields term
    expect(fitsNode(node('n2', { disk: 'hdd', team: 'a', zone: 'a' }), form)).toMatchObject({ fits: false, reason: 'nodeSelector disk=ssd' })
    expect(fitsNode(node('n3', { disk: 'ssd', team: 'a', zone: 'c' }), form)).toMatchObject({ fits: false, reason: 'required node affinity' })
    expect(fitsNode(node('n4', { disk: 'ssd', team: 'a', zone: 'a' }, [{ key: 'db', value: 'x', effect: 'NoExecute' }]), form))
      .toMatchObject({ fits: false, reason: 'taint db=x:NoExecute' })
    expect(fitsNode(node('n5', { disk: 'ssd', team: 'a', zone: 'a' }, [{ key: 'soft', value: '', effect: 'PreferNoSchedule' }]), form)).toEqual({ fits: true })
    expect(fitsNode(node('n6', { disk: 'ssd', team: 'a', zone: 'a' }, [], true), form)).toMatchObject({ fits: false, reason: 'cordoned' })
  })

  it('lets a cordon be tolerated, as DaemonSet pods do', () => {
    const cordoned = node('n1', {}, [{ key: 'node.kubernetes.io/disk-pressure', value: '', effect: 'NoSchedule' }], true)
    const empty = formFromPodSpec({})
    expect(fitsNode(cordoned, empty)).toMatchObject({ fits: false, reason: 'cordoned' })
    expect(fitsNode(cordoned, empty, daemonSetTolerations(false))).toEqual({ fits: true })
    expect(fitsNode(node('n2', {}), { ...empty, tolerations: [{ key: '', operator: 'Exists', value: '', effect: '' }] })).toEqual({ fits: true })
    expect(fitsNode(node('n3', {}, [], true), { ...empty, tolerations: [{ key: '', operator: 'Exists', value: '', effect: '' }] })).toEqual({ fits: true })
    expect(daemonSetTolerations(true).map(t => t.key)).toContain('node.kubernetes.io/network-unavailable')
  })

  it('reads matchFields NotIn and Gt / Lt as integers only', () => {
    const term = { expressions: [], kept: { matchFields: [{ key: 'metadata.name', operator: 'NotIn', values: ['n1'] }] } }
    expect(matchesTerm(node('n1', {}), term)).toBe(false)
    expect(matchesTerm(node('n2', {}), term)).toBe(true)
    expect(matchesTerm(node('n2', {}), { expressions: [], kept: {} })).toBe(false)
    expect(matchesExpression({ cpu: '8x' }, { key: 'cpu', operator: 'Gt', values: ['4'] })).toBe(false)
  })

  it('tolerates as Kubernetes does', () => {
    const taint = { key: 'gpu', value: 'yes', effect: 'NoSchedule' }
    expect(tolerates({ key: '', operator: 'Exists', value: '', effect: '' }, taint)).toBe(true)
    expect(tolerates({ key: 'gpu', operator: 'Equal', value: 'yes', effect: 'NoSchedule' }, taint)).toBe(true)
    expect(tolerates({ key: 'gpu', operator: 'Equal', value: 'no', effect: '' }, taint)).toBe(false)
    expect(tolerates({ key: 'gpu', operator: 'Exists', value: '', effect: 'NoExecute' }, taint)).toBe(false)
  })

  it('reads nodes and summarizes them for suggestions', () => {
    const nodes = [
      { metadata: { name: 'a', labels: { 'kubernetes.io/hostname': 'a', 'topology.kubernetes.io/zone': 'z1' } }, spec: { taints: [{ key: 'gpu', effect: 'NoSchedule' }] } },
      { metadata: { name: 'b', labels: { 'kubernetes.io/hostname': 'b', 'topology.kubernetes.io/zone': 'z1' } }, spec: { unschedulable: true } },
      { metadata: {} },
    ].map(nodeInfoOf).filter((n): n is NodeInfo => !!n)
    expect(nodes.map(n => n.name)).toEqual(['a', 'b'])
    expect(nodes[1].unschedulable).toBe(true)
    const summary = summarizeNodes(nodes)
    expect(summary.labels.get('topology.kubernetes.io/zone')?.get('z1')).toBe(2)
    expect(summary.taints).toEqual([{ key: 'gpu', value: '', effect: 'NoSchedule', count: 1 }])
    expect(summary.topologyKeys).toEqual(['kubernetes.io/hostname', 'topology.kubernetes.io/zone'])
  })

  it('suggests label keys and values with node counts, or without counts where they mean nothing', () => {
    const labels = new Map([['zone', new Map([['z1', 2], ['', 1]])]])
    expect(labelKeyItems(labels)).toEqual([{ value: 'zone', label: 'zone', count: 3 }])
    expect(labelValueItems(labels, ' zone ')).toEqual([{ value: 'z1', label: 'z1', count: 2 }, { value: '', label: '(empty)', count: 1 }])
    expect(labelKeyItems(labels, false)).toEqual([{ value: 'zone', label: 'zone', count: undefined }])
    expect(labelValueItems(labels, 'zone', false)[0].count).toBeUndefined()
  })
})
