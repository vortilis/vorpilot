/**
 * resourceCompare.test.ts — the compare page's query both ways, the
 * normalization (server fields, kubectl annotations, status, sorted keys,
 * list order kept, the input untouched) and the side labels.
 */
import { describe, it, expect } from 'vitest'
import { compareQuery, compareSideLabel, compareYaml, normalizeForCompare, parseCompareQuery, type CompareSide } from '../resourceCompare'

const left: CompareSide = { clusterId: 'staging', resourceType: 'apps.deployments', namespace: 'web', name: 'api' }
const right: CompareSide = { clusterId: 'arn:aws:eks:eu:1:cluster/prod', resourceType: 'apps.deployments', namespace: 'web', name: 'api' }

const object = () => ({
  kind: 'Deployment',
  apiVersion: 'apps/v1',
  metadata: {
    name: 'api', namespace: 'web', uid: 'u-1', resourceVersion: '42', generation: 3, creationTimestamp: 't',
    managedFields: [{ manager: 'kubectl' }],
    annotations: { 'kubectl.kubernetes.io/last-applied-configuration': '{}', team: 'core' },
  },
  spec: { template: { spec: { containers: [{ name: 'web', image: 'a' }, { name: 'sidecar', image: 'b' }] } }, replicas: 2 },
  status: { readyReplicas: 2 },
})

describe('resourceCompare', () => {
  it('puts both sides in the query and reads them back', () => {
    const query = compareQuery(left, { ...right, namespace: '' })
    expect(query).toEqual({ lc: 'staging', lt: 'apps.deployments', lns: 'web', ln: 'api', rc: right.clusterId, rt: 'apps.deployments', rn: 'api' })
    expect(parseCompareQuery(query as never)).toEqual({ left, right: { ...right, namespace: '' } })
    expect(parseCompareQuery({ lc: 'a', lt: 'pods', ln: 'p' })).toBeNull()
    expect(parseCompareQuery({ lc: ['a'], lt: 'pods', ln: 'p', rc: 'b', rt: 'pods', rn: 'q' } as never)).toBeNull()
  })

  it('drops server fields, kubectl annotations and status, keeps the rest and the list order', () => {
    const input = object()
    const normalized = normalizeForCompare(input, { hideServerFields: true, hideStatus: true })
    expect(normalized).toEqual({
      apiVersion: 'apps/v1', kind: 'Deployment',
      metadata: { annotations: { team: 'core' }, name: 'api', namespace: 'web' },
      spec: { replicas: 2, template: { spec: { containers: [{ image: 'a', name: 'web' }, { image: 'b', name: 'sidecar' }] } } },
    })
    expect(Object.keys(normalized)).toEqual(['apiVersion', 'kind', 'metadata', 'spec'])
    expect(input.metadata.uid).toBe('u-1') // the input is left untouched
  })

  it('keeps everything with both toggles off, and removes an annotations map left empty', () => {
    const all = normalizeForCompare(object(), { hideServerFields: false, hideStatus: false })
    expect(all.status).toEqual({ readyReplicas: 2 })
    expect((all.metadata as Record<string, unknown>).uid).toBe('u-1')
    const onlyKubectl = object()
    onlyKubectl.metadata.annotations = { 'kubectl.kubernetes.io/restartedAt': 'x' } as never
    expect((normalizeForCompare(onlyKubectl, { hideServerFields: true, hideStatus: true }).metadata as Record<string, unknown>).annotations).toBeUndefined()
  })

  it('drops a Deployment\'s revision counter and owner uids with the server fields', () => {
    const input = object()
    Object.assign(input.metadata, {
      annotations: { 'deployment.kubernetes.io/revision': '7', team: 'core' },
      ownerReferences: [{ kind: 'ReplicaSet', name: 'api-1', uid: 'x' }],
    })
    const metadata = normalizeForCompare(input, { hideServerFields: true, hideStatus: true }).metadata as Record<string, unknown>
    expect(metadata.annotations).toEqual({ team: 'core' })
    expect(metadata.ownerReferences).toEqual([{ kind: 'ReplicaSet', name: 'api-1' }])
  })

  it('renders YAML 1.1 for the diff (quoted "yes") and labels a side', () => {
    expect(compareYaml({ b: 1, a: { d: 2, c: 3 } }, { hideServerFields: true, hideStatus: true })).toBe('a:\n  c: 3\n  d: 2\nb: 1\n')
    expect(compareYaml({ flag: 'yes', long: 'x'.repeat(120) }, { hideServerFields: true, hideStatus: true }))
      .toBe(`flag: "yes"\nlong: ${'x'.repeat(120)}\n`)
    expect(compareSideLabel(left, 'staging')).toBe('staging · web/api')
    expect(compareSideLabel({ ...left, namespace: '' }, 'staging')).toBe('staging · api')
  })
})
