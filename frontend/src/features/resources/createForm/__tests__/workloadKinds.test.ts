/**
 * workloadKinds.test.ts — the six workload kinds of the create page: their
 * paths and new objects, the values that follow the name (first container,
 * selector, template labels with the selector winning), the name rules, the
 * version gates; and their ownership: anchors of Other fields, the hidden
 * fields, where a server error lands.
 */
import { describe, expect, it } from 'vitest'
import { addElement, createDoc, nextRowId, removeElement, writeRows, writeText, type Row } from '../formDoc'
import {
  WORKLOAD_KINDS, atLeast, containersPath, initialWorkload, moveContainer, nameError, nextContainerName, selectorPairs,
  syncDerived, workloadFor, type WorkloadKind,
} from '../workloadKinds'
import {
  anchorsOf, containerOwned, handTargets, handlerless, hookOwned, missingRequired, probeOwned, volumeSourceOf,
  workloadSpecOwned,
} from '../workloadOwnership'
import { hookChoices } from '../variants'
import { readCreateAnswer } from '../createResult'
// Where the shared form state puts a server cause (useCreateDoc).
import { getAt, longestCovering as routeCause } from '../objectPath'
import { itemId } from '../itemIds'

const row = (key: string, value: string): Row => ({ id: nextRowId(), key, value })
const firstOf = (doc: ReturnType<typeof createDoc>, kind: WorkloadKind) => (getAt(doc.object, containersPath(kind)) as object[])[0]

describe('workload kinds', () => {
  it('serves only the stable versions', () => {
    expect(workloadFor({ group: 'apps', version: 'v1', kind: 'Deployment' })?.name).toBe('Deployment')
    expect(workloadFor({ group: 'apps', version: 'v1beta2', kind: 'Deployment' })).toBeNull()
    expect(workloadFor({ group: '', version: 'v1', kind: 'Service' })).toBeNull()
  })

  it('starts each kind with a container at the right place', () => {
    for (const kind of Object.values(WORKLOAD_KINDS)) {
      const object = initialWorkload(kind, 'team-a')
      expect(getAt(object, containersPath(kind))).toEqual([{}])
      expect(object.metadata).toEqual({ namespace: 'team-a' })
    }
    expect(getAt(initialWorkload(WORKLOAD_KINDS.CronJob, ''), ['spec', 'jobTemplate', 'spec', 'template', 'spec', 'restartPolicy'])).toBe('Never')
    expect(getAt(initialWorkload(WORKLOAD_KINDS.Deployment, ''), ['spec', 'replicas'])).toBe(1)
    expect(getAt(initialWorkload(WORKLOAD_KINDS.Deployment, ''), ['spec', 'template', 'spec', 'restartPolicy'])).toBeUndefined()
    expect(initialWorkload(WORKLOAD_KINDS.Pod, '').apiVersion).toBe('v1')
  })
})

describe('values that follow the name', () => {
  it('names the first container and sets the selector and template labels', () => {
    const kind = WORKLOAD_KINDS.Deployment
    const doc = createDoc(initialWorkload(kind, 'a'))
    writeText(doc, ['metadata', 'name'], 'string', 'web')
    syncDerived(doc, kind, [row('tier', 'front'), row('app', 'other')], firstOf(doc, kind))
    expect(getAt(doc.object, [...containersPath(kind), 0, 'name'])).toBe('web')
    expect(getAt(doc.object, ['spec', 'selector', 'matchLabels'])).toEqual({ app: 'web' })
    expect(getAt(doc.object, ['spec', 'template', 'metadata', 'labels'])).toEqual({ tier: 'front', app: 'web' })
    expect(selectorPairs(doc, kind)).toEqual([{ key: 'app', value: 'web' }])
  })

  it('stops following once the user edits the container name or the selector', () => {
    const kind = WORKLOAD_KINDS.Deployment
    const doc = createDoc(initialWorkload(kind, 'a'))
    writeText(doc, [...containersPath(kind), 0, 'name'], 'string', 'main')
    writeRows(doc, ['spec', 'selector', 'matchLabels'], [row('role', 'api')])
    writeText(doc, ['metadata', 'name'], 'string', 'web')
    syncDerived(doc, kind, [], firstOf(doc, kind))
    expect(getAt(doc.object, [...containersPath(kind), 0, 'name'])).toBe('main')
    expect(getAt(doc.object, ['spec', 'selector', 'matchLabels'])).toEqual({ role: 'api' })
    expect(getAt(doc.object, ['spec', 'template', 'metadata', 'labels'])).toEqual({ role: 'api' })
  })

  it('gives a Job no selector, only the user pod labels', () => {
    const kind = WORKLOAD_KINDS.Job
    const doc = createDoc(initialWorkload(kind, 'a'))
    writeText(doc, ['metadata', 'name'], 'string', 'migrate')
    syncDerived(doc, kind, [row('team', 'db')], firstOf(doc, kind))
    expect(getAt(doc.object, ['spec', 'selector'])).toBeUndefined()
    expect(getAt(doc.object, ['spec', 'template', 'metadata', 'labels'])).toEqual({ team: 'db' })
  })

  it('does not rename a container that became first after the original was removed', () => {
    const kind = WORKLOAD_KINDS.Pod
    const doc = createDoc(initialWorkload(kind, 'a'))
    const original = firstOf(doc, kind)
    addElement(doc, containersPath(kind), { name: 'container-2' })
    removeElement(doc, containersPath(kind), 0)
    writeText(doc, ['metadata', 'name'], 'string', 'web')
    syncDerived(doc, kind, [], original)
    expect(getAt(doc.object, [...containersPath(kind), 0, 'name'])).toBe('container-2')
  })

  it('names new containers container-2, container-3', () => {
    const kind = WORKLOAD_KINDS.Pod
    const doc = createDoc({ spec: { containers: [{ name: 'web' }, { name: 'container-2' }] } })
    expect(nextContainerName(doc, kind)).toBe('container-3')
  })
})

describe('moving a container', () => {
  it('drops what the new role may not have', () => {
    const kind = WORKLOAD_KINDS.Pod
    const doc = createDoc({ spec: {
      containers: [{ name: 'app', livenessProbe: { exec: {} }, lifecycle: { preStop: {} } }, { name: 'web' }],
      initContainers: [{ name: 'proxy', restartPolicy: 'Always' }],
    } })
    expect(moveContainer(doc, kind, true, 0)).toBe(2)
    expect(getAt(doc.object, ['spec', 'containers', 2])).toEqual({ name: 'proxy' })
    expect(moveContainer(doc, kind, false, 0)).toBe(0)
    expect(getAt(doc.object, ['spec', 'initContainers'])).toEqual([{ name: 'app' }])
  })
})

describe('required row fields', () => {
  it('reports the empty required fields of rows and chosen sources only', () => {
    const kind = WORKLOAD_KINDS.StatefulSet
    const object = initialWorkload(kind, 'a')
    const pod = getAt(object, kind.podSpec) as Record<string, unknown>
    pod.containers = [{
      name: 'db', image: 'pg',
      env: [{ name: 'A', valueFrom: { fieldRef: {} } }, { valueFrom: { secretKeyRef: { name: 's' } } }],
      ports: [{}], volumeMounts: [{ name: 'data' }],
    }]
    pod.volumes = [{ name: 'cfg', configMap: {} }, { name: 'tmp', emptyDir: {} }]
    ;(object.spec as Record<string, unknown>).volumeClaimTemplates = [{ metadata: { name: 'data' }, spec: {} }]
    expect(missingRequired(kind, object).sort()).toEqual([
      'spec.template.spec.containers[0].env[0].valueFrom.fieldRef.fieldPath',
      'spec.template.spec.containers[0].env[1].name',
      'spec.template.spec.containers[0].env[1].valueFrom.secretKeyRef.key',
      'spec.template.spec.containers[0].ports[0].containerPort',
      'spec.template.spec.containers[0].volumeMounts[0].mountPath',
      'spec.template.spec.volumes[0].configMap.name',
      'spec.volumeClaimTemplates[0].spec.resources.requests.storage',
    ].sort())
  })
})

describe('probes, hooks and security before any call', () => {
  it('asks for a handler, its required field, and a Localhost profile’s path', () => {
    const kind = WORKLOAD_KINDS.Pod
    const object = { spec: { containers: [{
      name: 'a', image: 'x',
      livenessProbe: {}, readinessProbe: { httpGet: { path: '/' } }, startupProbe: { exec: {} },
      lifecycle: { preStop: {}, postStart: { sleep: {} } },
      securityContext: { seccompProfile: { type: 'Localhost' } },
    }] } }
    expect(handlerless(kind, object)).toEqual({
      'spec.containers[0].livenessProbe': 'Choose how to check',
      'spec.containers[0].lifecycle.preStop': 'Choose what to run',
    })
    expect(missingRequired(kind, object).sort()).toEqual([
      'spec.containers[0].lifecycle.postStart.sleep.seconds',
      'spec.containers[0].readinessProbe.httpGet.port',
      'spec.containers[0].securityContext.seccompProfile.localhostProfile',
      'spec.containers[0].startupProbe.exec.command',
    ])
  })

  it('owns every handler but the chosen one, and of that what the editor draws', () => {
    expect(probeOwned('exec')).toMatchObject({ exec: true, httpGet: true, tcpSocket: true, grpc: true })
    expect(probeOwned('httpGet')).toMatchObject({ httpGet: { path: true, port: true }, exec: true })
    const none = probeOwned(null) as Record<string, unknown>
    expect(none.grpc).toBeUndefined()
    expect(none.exec).toBe(true)
    expect(hookOwned('exec')).toMatchObject({ exec: true, httpGet: true, sleep: true, tcpSocket: true })
    expect(hookChoices(false).map(c => c.value)).toEqual(['exec', 'httpGet'])
    expect(hookChoices(true).map(c => c.value)).toEqual(['exec', 'httpGet', 'sleep'])
  })

  it('puts a toleration’s own error on the list, naming the row', () => {
    const kind = WORKLOAD_KINDS.Deployment
    const object = initialWorkload(kind, 'a')
    ;(getAt(object, kind.podSpec) as Record<string, unknown>).tolerations = [{ key: 'my key', operator: 'Exists' }]
    const targets = handTargets(kind, object, true)
    const answer = readCreateAnswer({
      success: false, status: 'FAILED', message: '',
      results: [{
        documentIndex: 0, apiVersion: 'apps/v1', kind: 'Deployment', name: 'web', namespace: 'a', status: 'FAILED', reason: 'Invalid',
        fieldErrors: [{ field: 'spec.template.spec.tolerations[0].key', message: 'name part must be…', type: 'FieldValueInvalid' }],
      }],
    }, { kind: 'Deployment', name: 'web', namespace: 'a' }, cause => routeCause(targets, cause)?.path ?? null)
    expect(answer).toEqual({ ok: false, errors: { 'spec.template.spec.tolerations': '0.key: name part must be…' }, general: [] })
  })

  it('routes an error in a probe to its field and a deep scheduling one to the Pod tab', () => {
    const kind = WORKLOAD_KINDS.Pod
    const object = { spec: { containers: [{ name: 'a', readinessProbe: { httpGet: {} } }], affinity: {} } }
    const targets = handTargets(kind, object, true)
    expect(routeCause(targets, 'spec.containers[0].readinessProbe.httpGet.port')?.path).toBe('spec.containers[0].readinessProbe.httpGet.port')
    expect(routeCause(targets, 'spec.affinity.nodeAffinity.requiredDuringSchedulingIgnoredDuringExecution')).toEqual({ path: 'spec.affinity', tab: 'pod' })
  })
})

describe('names', () => {
  it('is a DNS label while it names the container, a subdomain after', () => {
    const kind = WORKLOAD_KINDS.Pod
    const doc = createDoc(initialWorkload(kind, 'a'))
    expect(nameError(doc, kind)).toBe('Required')
    writeText(doc, ['metadata', 'name'], 'string', 'a.b')
    syncDerived(doc, kind, [], firstOf(doc, kind))
    expect(nameError(doc, kind)).toMatch(/^Lowercase letters, digits and "-"/)
    writeText(doc, [...containersPath(kind), 0, 'name'], 'string', 'main')
    expect(nameError(doc, kind)).toBeNull()
  })

  it('limits a CronJob to 52 characters', () => {
    const kind = WORKLOAD_KINDS.CronJob
    const doc = createDoc(initialWorkload(kind, 'a'))
    writeText(doc, ['metadata', 'name'], 'string', 'x'.repeat(53))
    expect(nameError(doc, kind)).toMatch(/^At most 52/)
  })
})

describe('versions', () => {
  it('reads provider suffixes and counts an unknown version as older', () => {
    expect(atLeast('v1.29.1-gke.1589000', 29)).toBe(true)
    expect(atLeast('v1.28.3+k3s1', 29)).toBe(false)
    expect(atLeast('v1.30.0-eks-abc', 29)).toBe(true)
    expect(atLeast(undefined, 29)).toBe(false)
    expect(atLeast('', 27)).toBe(false)
  })
})

describe('ownership', () => {
  it('gives probes and hooks Other fields of their own, but not on an init container that is not a sidecar', () => {
    const plain = containerOwned({ init: true, sidecar: false }) as Record<string, unknown>
    expect(plain.lifecycle).toBe(true)
    expect(containerOwned({ init: false, sidecar: false })).toMatchObject({
      restartPolicy: true, resources: { limits: true }, livenessProbe: true, lifecycle: { preStop: true },
    })
    const kind = WORKLOAD_KINDS.Pod
    const object = { spec: {
      containers: [{ name: 'a', readinessProbe: { httpGet: {} }, lifecycle: { preStop: { sleep: {} } } }],
      initContainers: [{ name: 'b', livenessProbe: {} }, { name: 'c', restartPolicy: 'Always', livenessProbe: {} }],
    } }
    const paths = anchorsOf(kind, object, true).map(a => a.path.join('.'))
    expect(paths).toEqual(expect.arrayContaining([
      'spec.containers.0.readinessProbe', 'spec.containers.0.lifecycle.preStop', 'spec.initContainers.1.livenessProbe',
    ]))
    expect(paths).not.toContain('spec.initContainers.0.livenessProbe')
  })

  it('leaves the StatefulSet maxUnavailable to Other fields', () => {
    expect(workloadSpecOwned(WORKLOAD_KINDS.StatefulSet)).toMatchObject({ updateStrategy: { rollingUpdate: { partition: true } } })
    expect(workloadSpecOwned(WORKLOAD_KINDS.Job)).toMatchObject({ selector: true, manualSelector: true })
  })

  it('anchors Other fields at the specs, each container, each port, each volume source', () => {
    const kind = WORKLOAD_KINDS.CronJob
    const object = initialWorkload(kind, 'a')
    const pod = getAt(object, kind.podSpec) as Record<string, unknown>
    pod.containers = [{ name: 'a', ports: [{ containerPort: 80 }] }]
    pod.initContainers = [{ name: 'b', restartPolicy: 'Always' }]
    pod.volumes = [{ name: 'c', configMap: { name: 'cm' } }, { name: 'd', hostPath: { path: '/x' } }]
    const paths = anchorsOf(kind, object, true).map(a => a.path.join('.'))
    expect(paths).toEqual([
      'spec',
      'spec.jobTemplate.spec',
      'spec.jobTemplate.spec.template.spec',
      'spec.jobTemplate.spec.template.spec.containers.0',
      'spec.jobTemplate.spec.template.spec.containers.0.ports.0',
      'spec.jobTemplate.spec.template.spec.initContainers.0',
      'spec.jobTemplate.spec.template.spec.volumes.0.configMap',
      'spec.jobTemplate.spec.template.spec.volumes.1',
    ])
    expect(volumeSourceOf({ name: 'x', emptyDir: {} })).toBe('emptyDir')
    expect(volumeSourceOf({ name: 'x' })).toBe('other')
  })

  it('routes a server error to the most specific field and its tab', () => {
    const kind = WORKLOAD_KINDS.Deployment
    const object = initialWorkload(kind, 'a')
    const container = (getAt(object, containersPath(kind)) as object[])[0]
    const targets = handTargets(kind, object, true)
    const extra = [...targets, { path: 'spec.template.spec.containers[0].resizePolicy', tab: `container:${itemId(container)}` as const }]
    expect(routeCause(extra, 'spec.template.spec.containers[0].image')).toEqual({
      path: 'spec.template.spec.containers[0].image', tab: `container:${itemId(container)}`,
    })
    expect(routeCause(extra, 'spec.template.spec.containers[0].resizePolicy[0].resourceName')?.path)
      .toBe('spec.template.spec.containers[0].resizePolicy')
    expect(routeCause(extra, '.spec.replicas')).toEqual({ path: 'spec.replicas', tab: 'kind' })
    expect(routeCause(extra, 'metadata.labels[app]')?.tab).toBe('meta')
    expect(routeCause(extra, 'spec.template.spec.containers')?.tab).toBe(`container:${itemId(container)}`)
    expect(routeCause(extra, 'status.x')).toBeNull()
  })
})
