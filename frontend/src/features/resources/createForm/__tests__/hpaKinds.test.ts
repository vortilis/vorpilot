/**
 * hpaKinds.test.ts — an autoscaler's rules: its target (a listed kind or
 * another typed by hand, the name kept across a switch), metric rows (one
 * source per row, the type written; CPU and memory keep their target; Pods,
 * Object and External seeded with a target type), the checks before a call
 * (apiVersion with a group, bounds, 0 needs an Object or External metric),
 * where errors land, the target's facts (sidecars, limits as requests, the
 * pod's own requests, an owner) and the warnings they give.
 */
import { describe, it, expect } from 'vitest'
import { createDoc } from '../formDoc'
import { getAt } from '../objectPath'
import {
  METRICS_PATH, TARGET_PATH, hpaAnchors, hpaChecks, hpaTargets, initialHpa, metricChoiceOf, metricChoices, metricRows,
  metricWarnings, newMetricRow, scaleTargetFacts, setMetricChoice, setResourceTargetType, setTargetKind, targetKindOf, targetRef,
  targetWarnings, type ScaleTargetFacts,
} from '../hpaKinds'

const hpa = (spec: Record<string, unknown> = {}) => {
  const object = initialHpa('team-a')
  object.spec = { ...(object.spec as object), ...spec }
  return createDoc(object)
}
const noSeed = () => ({})

describe('the target', () => {
  it('starts on a Deployment; a switch keeps the name; another kind is typed by hand', () => {
    const doc = hpa({ scaleTargetRef: { apiVersion: 'apps/v1', kind: 'Deployment', name: 'web' } })
    expect(targetKindOf(doc.object)).toBe('Deployment')
    expect(targetRef(doc.object)).toEqual({ resourceType: 'deployments', name: 'web', kind: 'Deployment' })
    setTargetKind(doc, 'StatefulSet')
    expect(getAt(doc.object, TARGET_PATH)).toEqual({ apiVersion: 'apps/v1', kind: 'StatefulSet', name: 'web' })
    setTargetKind(doc, 'other')
    expect(getAt(doc.object, TARGET_PATH)).toEqual({ name: 'web' })
    expect(targetKindOf(doc.object)).toBe('other')
    expect(targetRef(doc.object)).toBeNull()
  })
})

describe('metric rows', () => {
  it('starts with CPU at 80%; a new row is memory once CPU is there', () => {
    const doc = hpa()
    expect(metricRows(doc.object).map(metricChoiceOf)).toEqual(['Resource:cpu'])
    expect(newMetricRow(doc.object)).toMatchObject({ resource: { name: 'memory' } })
  })

  it('a switch leaves one source and writes type; CPU and memory keep a utilization and the container', () => {
    const doc = hpa({
      metrics: [{ type: 'ContainerResource', containerResource: { name: 'cpu', container: 'app', target: { type: 'Utilization', averageUtilization: 60 } } }],
    })
    setMetricChoice(doc, 0, 'ContainerResource:memory', noSeed)
    expect(getAt(doc.object, [...METRICS_PATH, 0])).toEqual({
      type: 'ContainerResource', containerResource: { name: 'memory', container: 'app', target: { type: 'Utilization', averageUtilization: 60 } },
    })
    setMetricChoice(doc, 0, 'Resource:memory', noSeed)
    expect(getAt(doc.object, [...METRICS_PATH, 0])).toEqual({
      type: 'Resource', resource: { name: 'memory', target: { type: 'Utilization', averageUtilization: 60 } },
    })
  })

  it('an average value stays when only the row\'s scope changes (the same resource)', () => {
    const doc = hpa({
      metrics: [{ type: 'ContainerResource', containerResource: { name: 'memory', container: 'app', target: { type: 'AverageValue', averageValue: '256Mi' } } }],
    })
    setMetricChoice(doc, 0, 'Resource:memory', noSeed)
    expect(getAt(doc.object, [...METRICS_PATH, 0, 'resource', 'target'])).toEqual({ type: 'AverageValue', averageValue: '256Mi' })
  })

  it('an average value does not cross from CPU to memory (its units are the resource\'s); a utilization does', () => {
    const doc = hpa({ metrics: [{ type: 'Resource', resource: { name: 'cpu', target: { type: 'AverageValue', averageValue: '500m' } } }] })
    setMetricChoice(doc, 0, 'Resource:memory', noSeed)
    expect(getAt(doc.object, [...METRICS_PATH, 0, 'resource'])).toEqual({ name: 'memory', target: { type: 'AverageValue' } })
    const percent = hpa()
    setMetricChoice(percent, 0, 'Resource:memory', noSeed)
    expect(getAt(percent.object, [...METRICS_PATH, 0, 'resource', 'target'])).toEqual({ type: 'Utilization', averageUtilization: 80 })
  })

  it('Pods, Object and External start from the schema with a target type the server takes', () => {
    const doc = hpa()
    const seed = (key: string) => (key === 'object' ? { describedObject: {}, metric: {}, target: {} } : { metric: {}, target: {} })
    setMetricChoice(doc, 0, 'Object', seed)
    expect(getAt(doc.object, [...METRICS_PATH, 0])).toEqual({ type: 'Object', object: { describedObject: {}, metric: {}, target: { type: 'Value' } } })
    setMetricChoice(doc, 0, 'Pods', seed)
    expect(getAt(doc.object, [...METRICS_PATH, 0])).toEqual({ type: 'Pods', pods: { metric: {}, target: { type: 'AverageValue' } } })
  })

  it('offers a container metric and the schema-drawn ones only where they work, and always the row\'s own', () => {
    const values = (container: boolean, schema: boolean, current = 'Resource:cpu') =>
      metricChoices(current, { container, schema }).map(c => c.value)
    expect(values(false, false)).toEqual(['Resource:cpu', 'Resource:memory'])
    expect(values(true, true)).toContain('ContainerResource:cpu')
    expect(values(true, true)).toContain('External')
    expect(values(false, false, 'Pods')).toContain('Pods')
  })

  it('switching a CPU target drops the other value', () => {
    const doc = hpa()
    const target = [...METRICS_PATH, 0, 'resource', 'target']
    setResourceTargetType(doc, target, 'AverageValue')
    expect(getAt(doc.object, target)).toEqual({ type: 'AverageValue' })
  })
})

describe('checks and where errors land', () => {
  it('needs a target name, max, max ≥ min; 0 needs an Object or External metric', () => {
    const doc = hpa({ minReplicas: 3, maxReplicas: 2 })
    expect(hpaChecks(doc.object)).toEqual({
      'spec.scaleTargetRef.name': 'Required',
      'spec.maxReplicas': 'Must be at least the minimum, 3',
    })
    const zero = hpa({ scaleTargetRef: { apiVersion: 'apps/v1', kind: 'Deployment', name: 'web' }, minReplicas: 0, maxReplicas: 3 })
    expect(hpaChecks(zero.object)).toEqual({ 'spec.minReplicas': 'Scaling to 0 needs an Object or External metric' })
    setMetricChoice(zero, 0, 'External', noSeed)
    expect(hpaChecks(zero.object)).toEqual({})
  })

  it('another kind: apiVersion with its group (v1 only for a ReplicationController), segments without "/" or "%"', () => {
    const doc = hpa({ scaleTargetRef: { apiVersion: 'v1', kind: 'Roll/out', name: 'a%b' }, maxReplicas: 2 })
    expect(hpaChecks(doc.object)).toEqual({
      'spec.scaleTargetRef.apiVersion': 'Must name the API group: group/version, like apps/v1',
      'spec.scaleTargetRef.kind': 'May not contain "/" or "%"',
      'spec.scaleTargetRef.name': 'May not contain "/" or "%"',
    })
    const rc = hpa({ scaleTargetRef: { apiVersion: 'v1', kind: 'ReplicationController', name: 'web' }, maxReplicas: 2 })
    expect(hpaChecks(rc.object)).toEqual({})
  })

  it('a CPU or memory row needs its value; one container\'s, a DNS label', () => {
    const doc = hpa({
      scaleTargetRef: { apiVersion: 'apps/v1', kind: 'Deployment', name: 'web' }, maxReplicas: 2,
      metrics: [
        { type: 'Resource', resource: { name: 'cpu', target: { type: 'Utilization' } } },
        { type: 'ContainerResource', containerResource: { name: 'memory', container: 'App', target: { type: 'AverageValue', averageValue: '0' } } },
      ],
    })
    expect(hpaChecks(doc.object)).toEqual({
      'spec.metrics[0].resource.target.averageUtilization': 'Required',
      'spec.metrics[1].containerResource.container': expect.stringMatching(/Lowercase/),
      'spec.metrics[1].containerResource.target.averageValue': 'Must be more than 0',
    })
  })

  it('targets each row and its type; a schema-drawn row is an anchor of Other fields', () => {
    const doc = hpa({ metrics: [{ type: 'Resource', resource: { name: 'cpu', target: {} } }, { type: 'Pods', pods: {} }] })
    const paths = hpaTargets(doc.object, 'main').map(t => t.path)
    expect(paths).toEqual(expect.arrayContaining([
      'spec', 'spec.metrics[0]', 'spec.metrics[0].type', 'spec.metrics[0].resource.target.averageUtilization', 'spec.metrics[1].pods',
    ]))
    expect(hpaAnchors(doc.object, 'main').map(a => a.path)).toEqual([['spec'], ['spec', 'metrics', 1, 'pods']])
  })
})

describe("the target's facts and the warnings", () => {
  const deployment = (containers: unknown[], extra: Record<string, unknown> = {}) => ({
    spec: { replicas: 2, template: { spec: { containers, ...extra } } },
  })

  it('counts a limit as a request, sidecars as containers, the pod\'s own requests; an owner', () => {
    const facts = scaleTargetFacts({
      metadata: { ownerReferences: [{ kind: 'Deployment', name: 'web', controller: true }] },
      ...deployment(
        [{ name: 'app', resources: { limits: { cpu: '1' } } }],
        { initContainers: [{ name: 'proxy', restartPolicy: 'Always', resources: { requests: { memory: '64Mi' } } }, { name: 'init' }],
          resources: { requests: { memory: '1Gi' } } },
      ),
    })
    expect(facts).toEqual({
      replicas: 2,
      containers: [{ name: 'app', requests: ['cpu'] }, { name: 'proxy', requests: ['memory'] }],
      podRequests: ['memory'],
      owner: { kind: 'Deployment', name: 'web' },
    })
  })

  it('a ReplicaSet a Deployment owns, 0 replicas, another autoscaler on the target', () => {
    const facts: ScaleTargetFacts = { replicas: 0, containers: [], podRequests: [], owner: { kind: 'Deployment', name: 'web' } }
    expect(targetWarnings(facts, 'ReplicaSet', 'web-1', { other: 'ReplicaSet/web-1', unrelated: 'Deployment/api' })).toEqual([
      expect.stringContaining('belongs to Deployment web'),
      expect.stringContaining('0 replicas'),
      'HorizontalPodAutoscaler other already scales this ReplicaSet: two autoscalers on one target fight.',
    ])
  })

  it('no metrics API; containers without a request (not when only utilization of an average value); a container not there', () => {
    const facts = scaleTargetFacts(deployment([{ name: 'app', resources: { requests: { cpu: '1' } } }, { name: 'log' }]))
    const cpu = { type: 'Resource', resource: { name: 'cpu', target: { type: 'Utilization', averageUtilization: 80 } } }
    expect(metricWarnings(cpu, facts, true)).toEqual([expect.stringMatching(/^Containers without a cpu request: log\. .*LimitRange/)])
    expect(metricWarnings({ ...cpu, resource: { name: 'cpu', target: { type: 'AverageValue' } } }, facts, true)).toEqual([])
    expect(metricWarnings(cpu, null, false)).toEqual([expect.stringContaining('no metrics API')])
    const one = { type: 'ContainerResource', containerResource: { name: 'cpu', container: 'init', target: { type: 'Utilization' } } }
    expect(metricWarnings(one, facts, true)).toEqual([expect.stringContaining('no container named init')])
    const pod = scaleTargetFacts(deployment([{ name: 'app' }], { resources: { requests: { cpu: '2' } } }))
    expect(metricWarnings(cpu, pod, true)).toEqual([])
    const podLimit = scaleTargetFacts(deployment([{ name: 'app' }], { resources: { limits: { cpu: '2' } } }))
    expect(metricWarnings(cpu, podLimit, true)).toEqual([])
  })
})
