/**
 * useWorkloadForm.test.ts — the create page's state: the checks before any
 * call (name, namespace, images, CronJob schedule, typed input, the schema's
 * required fields), a server refusal put on its fields and tabs (a claim
 * template's size as the server spells it), the manifest
 * (an empty emptyDir kept, empty parts dropped, the name followed), version
 * gates read from the schema and the cluster's version.
 */
import { describe, it, expect, vi, beforeEach } from 'vitest'
import { nextTick } from 'vue'
import type { ApplyManifestResponse, ResourceSchemaResponse } from '@/services/adapters/types'

let getResourceSchema = vi.fn()
vi.mock('@/services/scoutClient', () => ({
  useScoutClient: () => ({ getResourceSchema: (...args: unknown[]) => getResourceSchema(...args) }),
}))

import { withSetup } from '@/test/withSetup'
import { useWorkloadForm } from '../useWorkloadForm'
import { WORKLOAD_KINDS, containersPath, type WorkloadKind } from '../../createForm/workloadKinds'
import { addElement, writeText, writeValue } from '../../createForm/formDoc'
import { itemId } from '../../createForm/itemIds'
import { getAt, setAt } from '../../createForm/objectPath'
import { parseManifest } from '@/lib/manifestYaml'

const CONTAINER = {
  type: 'object', required: ['name'],
  properties: {
    name: { type: 'string' }, image: { type: 'string' }, restartPolicy: { type: 'string' },
    lifecycle: { type: 'object', properties: { preStop: { type: 'object', properties: { sleep: { type: 'object', properties: { seconds: { type: 'integer' } } } } } } },
  },
}

function schemaFor(cronJob: boolean): ResourceSchemaResponse {
  const podSpec = {
    type: 'object', required: ['containers'],
    properties: {
      containers: { type: 'array', items: { $ref: '#/components/schemas/Container' } },
      initContainers: { type: 'array', items: { $ref: '#/components/schemas/Container' } },
      volumes: { type: 'array', items: { type: 'object', properties: { name: { type: 'string' }, emptyDir: { type: 'object', properties: { medium: { type: 'string' } } } } } },
      hostname: { type: 'string' },
      overhead: { type: 'object', required: ['must'], properties: { must: { type: 'string' } } },
    },
  }
  const template = { type: 'object', properties: { spec: podSpec } }
  const spec = cronJob
    ? { type: 'object', properties: { schedule: { type: 'string' }, timeZone: { type: 'string' }, jobTemplate: { type: 'object', properties: { spec: { type: 'object', properties: { template } } } } } }
    : { type: 'object', properties: { replicas: { type: 'integer' }, paused: { type: 'boolean' }, template } }
  return {
    schemaJson: JSON.stringify({ type: 'object', properties: { metadata: {}, spec } }),
    definitionsJson: JSON.stringify({ Container: CONTAINER }),
  }
}

const flush = async () => { for (let i = 0; i < 4; i++) { await nextTick(); await Promise.resolve() } }

async function setup(kind: WorkloadKind = WORKLOAD_KINDS.Deployment, version = 'v1.30.1') {
  getResourceSchema.mockResolvedValue(schemaFor(kind.name === 'CronJob'))
  const { result } = withSetup(() => useWorkloadForm({
    clusterId: 'prod',
    target: { group: kind.group, version: kind.version, kind: kind.name, namespaced: true, resource: 'x' },
    kind,
    namespace: 'team-a',
    clusterVersion: () => version,
  }))
  await flush()
  return result
}

const refusal = (fields: [string, string][]): ApplyManifestResponse => ({
  success: false, status: 'FAILED', message: '',
  results: [{
    documentIndex: 0, apiVersion: 'apps/v1', kind: 'Deployment', name: 'web', namespace: 'team-a', status: 'FAILED', reason: 'Invalid',
    fieldErrors: fields.map(([field, message]) => ({ field, message, type: 'FieldValueInvalid' })),
  }],
})

describe('useWorkloadForm', () => {
  beforeEach(() => { getResourceSchema = vi.fn() })

  it('checks names, images and typed input before any call', async () => {
    const form = await setup()
    writeText(form.doc, ['spec', 'replicas'], 'integer', 'three')
    expect(form.validate()).toBe(false)
    expect(form.doc.errors).toEqual({
      'metadata.name': 'Required',
      'spec.template.spec.containers[0].image': 'Required',
      'spec.template.spec.containers[0].name': 'Required',
      'spec.replicas': 'Must be a whole number',
    })
  })

  it('requires a schedule for a CronJob and the schema’s required fields in Other fields', async () => {
    const form = await setup(WORKLOAD_KINDS.CronJob)
    writeText(form.doc, ['metadata', 'name'], 'string', 'tick')
    await nextTick()
    writeText(form.doc, [...containersPath(WORKLOAD_KINDS.CronJob), 0, 'image'], 'string', 'busybox')
    // An object the schema requires a field in, added through Other fields.
    setAt(form.doc.object, [...WORKLOAD_KINDS.CronJob.podSpec, 'overhead'], {})
    expect(form.validate()).toBe(false)
    expect(form.doc.errors).toEqual({
      'spec.schedule': 'Required',
      'spec.jobTemplate.spec.template.spec.overhead.must': 'Required',
    })
  })

  it('puts a claim template\'s size error, spelled …resources[storage], on its size field', async () => {
    const form = await setup(WORKLOAD_KINDS.StatefulSet)
    setAt(form.doc.object, ['spec', 'volumeClaimTemplates'], [{ metadata: { name: 'data' }, spec: { accessModes: ['ReadWriteOnce'] } }])
    expect(form.interpret(refusal([['spec.volumeClaimTemplates[0].spec.resources[storage]', 'must be greater than zero']]),
      { kind: 'StatefulSet', name: 'db', namespace: 'team-a' })).toBe(false)
    expect(form.doc.errors).toEqual({ 'spec.volumeClaimTemplates[0].spec.resources.requests.storage': 'must be greater than zero' })
  })

  it('puts a refusal on the field and marks its tab; unknown paths stay general', async () => {
    const form = await setup()
    const container = getAt(form.doc.object, [...containersPath(WORKLOAD_KINDS.Deployment), 0]) as object
    expect(form.interpret(refusal([
      ['spec.template.spec.containers[0].image', 'Invalid image'],
      ['spec.template.spec.hostname', 'too long'],
      ['spec.replicas', 'must be >= 0'],
      ['status.nope', 'odd'],
    ]), { kind: 'Deployment', name: 'web', namespace: 'team-a' })).toBe(false)
    expect(form.doc.errors).toEqual({
      'spec.template.spec.containers[0].image': 'Invalid image',
      // Not on screen: lands on the Pod tab's Other fields, naming the field.
      'spec.template.spec': 'hostname: too long',
      'spec.replicas': 'must be >= 0',
    })
    expect(form.generalErrors.value).toEqual(['status.nope: odd'])
    expect([...form.tabsWithErrors.value].sort()).toEqual([`container:${itemId(container)}`, 'kind', 'pod'].sort())
  })

  it('builds the manifest: the name followed, an empty emptyDir kept, empty parts dropped', async () => {
    const form = await setup()
    writeText(form.doc, ['metadata', 'name'], 'string', 'web')
    await nextTick()
    writeText(form.doc, [...containersPath(WORKLOAD_KINDS.Deployment), 0, 'image'], 'string', 'nginx')
    addElement(form.doc, [...WORKLOAD_KINDS.Deployment.podSpec, 'volumes'], { name: 'tmp', emptyDir: {} })
    writeText(form.doc, ['spec', 'template', 'spec', 'containers', 0, 'resources', 'limits', 'cpu'], 'quantity', '')
    const object = parseManifest(form.manifest())
    expect(getAt(object, ['spec', 'selector'])).toEqual({ matchLabels: { app: 'web' } })
    expect(getAt(object, ['spec', 'template', 'metadata', 'labels'])).toEqual({ app: 'web' })
    expect(getAt(object, ['spec', 'template', 'spec', 'containers'])).toEqual([{ name: 'web', image: 'nginx' }])
    expect(getAt(object, ['spec', 'template', 'spec', 'volumes'])).toEqual([{ name: 'tmp', emptyDir: {} }])
  })

  it('keeps a chosen but empty env source in the manifest and requires its field first', async () => {
    const form = await setup()
    writeText(form.doc, ['metadata', 'name'], 'string', 'web')
    await nextTick()
    const container = [...containersPath(WORKLOAD_KINDS.Deployment), 0]
    writeText(form.doc, [...container, 'image'], 'string', 'nginx')
    addElement(form.doc, [...container, 'env'], { name: 'HOST', valueFrom: { fieldRef: {} } })
    expect(form.validate()).toBe(false)
    expect(form.doc.errors).toEqual({ 'spec.template.spec.containers[0].env[0].valueFrom.fieldRef.fieldPath': 'Required' })
    expect(getAt(parseManifest(form.manifest()), [...container, 'env'])).toEqual([{ name: 'HOST', valueFrom: { fieldRef: {} } }])
  })

  it('writes the scheduling draft into the pod spec, without the nulls the Affinity model uses', async () => {
    const form = await setup()
    form.setAffinity({
      nodeSelector: [{ key: 'disk', value: 'ssd' }],
      required: [], preferred: [],
      tolerations: [{ key: 'gpu', operator: 'Exists', value: '', effect: 'NoSchedule' }],
      podRules: [{ kind: 'anti-affinity', mode: 'preferred', weight: 50, topologyKey: 'kubernetes.io/hostname', matchLabels: [{ key: 'app', value: 'web' }], expressions: [], kept: {} }],
    })
    const pod = WORKLOAD_KINDS.Deployment.podSpec
    expect(getAt(form.doc.object, [...pod, 'nodeSelector'])).toEqual({ disk: 'ssd' })
    expect(getAt(form.doc.object, [...pod, 'tolerations'])).toEqual([{ key: 'gpu', operator: 'Exists', effect: 'NoSchedule' }])
    expect(getAt(form.doc.object, [...pod, 'affinity'])).toEqual({
      podAntiAffinity: { preferredDuringSchedulingIgnoredDuringExecution: [{
        weight: 50, podAffinityTerm: { topologyKey: 'kubernetes.io/hostname', labelSelector: { matchLabels: { app: 'web' } } },
      }] },
    })
    form.setAffinity({ nodeSelector: [], required: [], preferred: [], tolerations: [], podRules: [] })
    expect(getAt(form.doc.object, [...pod, 'affinity'])).toBeUndefined()
    expect(getAt(form.doc.object, [...pod, 'nodeSelector'])).toBeUndefined()
  })

  it('keeps a flag set to no, and a volume’s octal modes as numbers; asks for an item’s key and path', async () => {
    const form = await setup()
    writeText(form.doc, ['metadata', 'name'], 'string', 'web')
    await nextTick()
    const pod = WORKLOAD_KINDS.Deployment.podSpec
    const container = [...containersPath(WORKLOAD_KINDS.Deployment), 0]
    writeText(form.doc, [...container, 'image'], 'string', 'nginx')
    writeValue(form.doc, [...container, 'securityContext', 'allowPrivilegeEscalation'], false)
    addElement(form.doc, [...pod, 'volumes'], { name: 'cfg', configMap: { name: 'app' } })
    writeText(form.doc, [...pod, 'volumes', 0, 'configMap', 'defaultMode'], 'octal', '0644')
    addElement(form.doc, [...pod, 'volumes', 0, 'configMap', 'items'], {})
    expect(form.validate()).toBe(false)
    expect(form.doc.errors).toEqual({
      'spec.template.spec.volumes[0].configMap.items[0].key': 'Required',
      'spec.template.spec.volumes[0].configMap.items[0].path': 'Required',
    })
    const object = parseManifest(form.manifest())
    expect(getAt(object, [...container, 'securityContext'])).toEqual({ allowPrivilegeEscalation: false })
    expect(getAt(object, [...pod, 'volumes', 0, 'configMap', 'defaultMode'])).toBe(420)
  })

  it('reports a probe added without a check', async () => {
    const form = await setup()
    writeText(form.doc, ['metadata', 'name'], 'string', 'web')
    await nextTick()
    const container = [...containersPath(WORKLOAD_KINDS.Deployment), 0]
    writeText(form.doc, [...container, 'image'], 'string', 'nginx')
    setAt(form.doc.object, [...container, 'livenessProbe'], {})
    expect(form.validate()).toBe(false)
    expect(form.doc.errors).toEqual({ 'spec.template.spec.containers[0].livenessProbe': 'Choose how to check' })
  })

  it('offers sidecars and time zones only with the field in the schema and a new enough cluster', async () => {
    expect((await setup(WORKLOAD_KINDS.Deployment, 'v1.29.0')).sidecarSupported.value).toBe(true)
    expect((await setup(WORKLOAD_KINDS.Deployment, 'v1.28.9')).sidecarSupported.value).toBe(false)
    expect((await setup(WORKLOAD_KINDS.Deployment, '')).sidecarSupported.value).toBe(false)
    expect((await setup(WORKLOAD_KINDS.CronJob, 'v1.27.3+k3s1')).timeZoneSupported.value).toBe(true)
    expect((await setup(WORKLOAD_KINDS.CronJob, 'v1.26.0')).timeZoneSupported.value).toBe(false)
    // A hook's sleep is alpha, off, in 1.29.
    expect((await setup(WORKLOAD_KINDS.Deployment, 'v1.30.0')).sleepSupported.value).toBe(true)
    expect((await setup(WORKLOAD_KINDS.Deployment, 'v1.29.5')).sleepSupported.value).toBe(false)
  })

  it('works without a schema: no Other fields, no gated fields', async () => {
    getResourceSchema.mockRejectedValue(new Error('Unimplemented'))
    const { result: form } = withSetup(() => useWorkloadForm({
      clusterId: 'prod',
      target: { group: 'apps', version: 'v1', kind: 'Deployment', namespaced: true, resource: 'deployments' },
      kind: WORKLOAD_KINDS.Deployment,
      namespace: 'team-a',
      clusterVersion: () => 'v1.31.0',
    }))
    await flush()
    expect(form.schema.value).toBeNull()
    expect(form.sidecarSupported.value).toBe(false)
  })
})
