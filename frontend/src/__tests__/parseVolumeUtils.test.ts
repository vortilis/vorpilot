/**
 * parseVolumeUtils.test.ts - Unit tests for parsing helpers
 *
 * Tests resolveTemplateSpec, parseVolumes, parseTolerations,
 * parseNodeSelector, parseVolumeClaimTemplates, volumeTypeChipClass,
 * and resolveVolumeTypeName. Also indirectly validates internal
 * detectVolumeType and formatVolumeDetail via parseVolumes.
 */
import { describe, test, expect } from 'vitest'
import type { ParsedResource } from '@/composables/useResourceDetail'
import {
  resolveTemplateSpec,
  parseVolumes,
  parseTolerations,
  parseNodeSelector,
  parseVolumeClaimTemplates,
  volumeTypeChipClass,
  resolveVolumeTypeName,
} from '@/utils/parseVolumeUtils'

/** Minimal resource fixture helper */
function makeResource(spec?: Record<string, unknown>): ParsedResource {
  return {
    apiVersion: 'v1',
    kind: 'Pod',
    metadata: {
      name: 'test',
      uid: 'uid-1',
      creationTimestamp: '2026-01-01T00:00:00Z',
      resourceVersion: '1',
    },
    spec,
  }
}

// =============================================================================
// resolveTemplateSpec
// =============================================================================

describe('resolveTemplateSpec', () => {
  test('pod envSource returns spec directly', () => {
    const spec = { containers: [], volumes: [] }
    const result = resolveTemplateSpec(makeResource(spec), 'pod')
    expect(result).toBe(spec)
  })

  test('podTemplate envSource returns spec.template.spec', () => {
    const innerSpec = { containers: [] }
    const resource = makeResource({ template: { spec: innerSpec } })
    const result = resolveTemplateSpec(resource, 'podTemplate')
    expect(result).toBe(innerSpec)
  })

  test('cronJobTemplate envSource returns deep nested spec', () => {
    const innerSpec = { containers: [] }
    const resource = makeResource({
      jobTemplate: { spec: { template: { spec: innerSpec } } },
    })
    const result = resolveTemplateSpec(resource, 'cronJobTemplate')
    expect(result).toBe(innerSpec)
  })

  test('undefined spec returns undefined', () => {
    const resource = makeResource(undefined)
    expect(resolveTemplateSpec(resource, 'pod')).toBeUndefined()
  })

  test('missing template returns undefined for podTemplate', () => {
    const resource = makeResource({})
    expect(resolveTemplateSpec(resource, 'podTemplate')).toBeUndefined()
  })

  test('missing jobTemplate returns undefined for cronJobTemplate', () => {
    const resource = makeResource({})
    expect(resolveTemplateSpec(resource, 'cronJobTemplate')).toBeUndefined()
  })

  test('missing jobSpec returns undefined for cronJobTemplate', () => {
    const resource = makeResource({ jobTemplate: {} })
    expect(resolveTemplateSpec(resource, 'cronJobTemplate')).toBeUndefined()
  })

  test('missing jobTemplate.spec.template returns undefined for cronJobTemplate', () => {
    const resource = makeResource({ jobTemplate: { spec: {} } })
    expect(resolveTemplateSpec(resource, 'cronJobTemplate')).toBeUndefined()
  })

  test('missing template.spec returns undefined for podTemplate', () => {
    const resource = makeResource({ template: {} })
    expect(resolveTemplateSpec(resource, 'podTemplate')).toBeUndefined()
  })
})

// =============================================================================
// parseVolumes
// =============================================================================

describe('parseVolumes', () => {
  test('empty volumes array returns []', () => {
    expect(parseVolumes({ volumes: [] })).toEqual([])
  })

  test('no volumes key returns []', () => {
    expect(parseVolumes({})).toEqual([])
  })

  test('non-array volumes returns []', () => {
    expect(parseVolumes({ volumes: 'not-an-array' })).toEqual([])
  })

  test('parses emptyDir volume', () => {
    const result = parseVolumes({ volumes: [{ name: 'cache', emptyDir: {} }] })
    expect(result).toEqual([{ name: 'cache', type: 'emptyDir', detail: '(default)' }])
  })

  test('parses emptyDir with medium', () => {
    const result = parseVolumes({ volumes: [{ name: 'ram', emptyDir: { medium: 'Memory' } }] })
    expect(result[0].detail).toBe('Memory')
  })

  test('parses configMap volume', () => {
    const result = parseVolumes({ volumes: [{ name: 'cfg', configMap: { name: 'app-config' } }] })
    expect(result[0]).toEqual({ name: 'cfg', type: 'configMap', detail: 'app-config' })
  })

  test('parses configMap without name', () => {
    const result = parseVolumes({ volumes: [{ name: 'cfg', configMap: {} }] })
    expect(result[0]).toEqual({ name: 'cfg', type: 'configMap', detail: '' })
  })

  test('parses secret volume', () => {
    const result = parseVolumes({ volumes: [{ name: 'tls', secret: { secretName: 'tls-cert' } }] })
    expect(result[0]).toEqual({ name: 'tls', type: 'secret', detail: 'tls-cert' })
  })

  test('parses secret without name', () => {
    const result = parseVolumes({ volumes: [{ name: 'tls', secret: {} }] })
    expect(result[0]).toEqual({ name: 'tls', type: 'secret', detail: '' })
  })

  test('parses pvc volume', () => {
    const result = parseVolumes({ volumes: [{ name: 'data', persistentVolumeClaim: { claimName: 'pvc-data' } }] })
    expect(result[0]).toEqual({ name: 'data', type: 'pvc', detail: 'pvc-data' })
  })

  test('parses pvc without claimName', () => {
    const result = parseVolumes({ volumes: [{ name: 'data', persistentVolumeClaim: {} }] })
    expect(result[0]).toEqual({ name: 'data', type: 'pvc', detail: '' })
  })

  test('parses hostPath volume', () => {
    const result = parseVolumes({ volumes: [{ name: 'logs', hostPath: { path: '/var/log' } }] })
    expect(result[0]).toEqual({ name: 'logs', type: 'hostPath', detail: '/var/log' })
  })

  test('parses hostPath without path', () => {
    const result = parseVolumes({ volumes: [{ name: 'logs', hostPath: {} }] })
    expect(result[0]).toEqual({ name: 'logs', type: 'hostPath', detail: '' })
  })

  test('parses nfs volume with server:path', () => {
    const result = parseVolumes({ volumes: [{ name: 'nfs', nfs: { server: '10.0.0.1', path: '/exports' } }] })
    expect(result[0]).toEqual({ name: 'nfs', type: 'nfs', detail: '10.0.0.1:/exports' })
  })

  test('parses nfs volume with path only (no server)', () => {
    const result = parseVolumes({ volumes: [{ name: 'nfs', nfs: { path: '/exports' } }] })
    expect(result[0]).toEqual({ name: 'nfs', type: 'nfs', detail: '/exports' })
  })

  test('parses nfs volume with server only', () => {
    const result = parseVolumes({ volumes: [{ name: 'nfs', nfs: { server: '10.0.0.1' } }] })
    expect(result[0]).toEqual({ name: 'nfs', type: 'nfs', detail: '10.0.0.1:' })
  })

  test('parses nfs volume without server or path', () => {
    const result = parseVolumes({ volumes: [{ name: 'nfs', nfs: {} }] })
    expect(result[0]).toEqual({ name: 'nfs', type: 'nfs', detail: '' })
  })

  test('parses projected volume with source count and expanded details', () => {
    const result = parseVolumes({
      volumes: [{
        name: 'projected',
        projected: {
          sources: [
            { serviceAccountToken: { path: 'token', expirationSeconds: 3607 } },
            { configMap: { name: 'kube-root-ca.crt', items: [{ key: 'ca.crt', path: 'ca.crt' }] } },
            { downwardAPI: { items: [{ path: 'namespace' }] } },
          ],
        },
      }],
    })
    expect(result[0].detail).toBe('3 sources')
    expect(result[0].expandedDetails).toHaveLength(3)
    expect(result[0].expandedDetails![0]).toEqual({ type: 'serviceAccountToken', label: 'token', extra: 'exp: 3607s' })
    expect(result[0].expandedDetails![1]).toEqual({ type: 'configMap', label: 'kube-root-ca.crt', extra: 'keys: ca.crt' })
    expect(result[0].expandedDetails![2]).toEqual({ type: 'downwardAPI', label: 'namespace', extra: undefined })
  })

  test('parses projected volume with 1 source (singular)', () => {
    const result = parseVolumes({
      volumes: [{ name: 'projected', projected: { sources: [{}] } }],
    })
    expect(result[0].detail).toBe('1 source')
  })

  test('parses projected volume with no sources', () => {
    const result = parseVolumes({
      volumes: [{ name: 'projected', projected: { sources: [] } }],
    })
    expect(result[0].detail).toBe('0 sources')
  })

  test('parses projected volume without sources array', () => {
    const result = parseVolumes({
      volumes: [{ name: 'projected', projected: {} }],
    })
    expect(result[0].detail).toBe('0 sources')
  })

  test('parses downwardAPI volume', () => {
    const result = parseVolumes({ volumes: [{ name: 'info', downwardAPI: { items: [] } }] })
    expect(result[0]).toEqual({ name: 'info', type: 'downwardAPI', detail: 'fieldRef/resourceFieldRef' })
  })

  test('parses csi volume', () => {
    const result = parseVolumes({ volumes: [{ name: 'csi-vol', csi: { driver: 'secrets-store.csi.k8s.io' } }] })
    expect(result[0]).toEqual({ name: 'csi-vol', type: 'csi', detail: 'secrets-store.csi.k8s.io' })
  })

  test('parses csi volume without driver', () => {
    const result = parseVolumes({ volumes: [{ name: 'csi-vol', csi: {} }] })
    expect(result[0]).toEqual({ name: 'csi-vol', type: 'csi', detail: '' })
  })

  test('unknown volume type falls back to key name', () => {
    const result = parseVolumes({ volumes: [{ name: 'weird', myCustomVol: {} }] })
    expect(result[0].type).toBe('myCustomVol')
    expect(result[0].detail).toBe('')
  })

  test('volume without name defaults to empty string', () => {
    const result = parseVolumes({ volumes: [{ emptyDir: {} }] })
    expect(result[0].name).toBe('')
  })

  test('parses multiple volumes with different types', () => {
    const result = parseVolumes({
      volumes: [
        { name: 'cache', emptyDir: {} },
        { name: 'config', configMap: { name: 'app-cfg' } },
        { name: 'data', persistentVolumeClaim: { claimName: 'pvc-1' } },
      ],
    })
    expect(result).toHaveLength(3)
    expect(result[0].type).toBe('emptyDir')
    expect(result[1].type).toBe('configMap')
    expect(result[2].type).toBe('pvc')
  })

  test('prioritizes first matching volume type when multiple keys present', () => {
    const result = parseVolumes({
      volumes: [{ name: 'mixed', emptyDir: {}, configMap: { name: 'cfg' } }],
    })
    expect(result[0].type).toBe('emptyDir')
  })

  test('parses azureDisk volume', () => {
    const result = parseVolumes({
      volumes: [{ name: 'azure', azureDisk: {} }],
    })
    expect(result[0].type).toBe('azureDisk')
  })

  test('parses gcePersistentDisk volume', () => {
    const result = parseVolumes({
      volumes: [{ name: 'gce', gcePersistentDisk: {} }],
    })
    expect(result[0].type).toBe('gcePersistentDisk')
  })

  test('parses awsElasticBlockStore as ebs', () => {
    const result = parseVolumes({
      volumes: [{ name: 'aws', awsElasticBlockStore: {} }],
    })
    expect(result[0].type).toBe('ebs')
  })
})

// =============================================================================
// parseTolerations
// =============================================================================

describe('parseTolerations', () => {
  test('empty tolerations returns []', () => {
    expect(parseTolerations({ tolerations: [] })).toEqual([])
  })

  test('no tolerations key returns []', () => {
    expect(parseTolerations({})).toEqual([])
  })

  test('non-array tolerations returns []', () => {
    expect(parseTolerations({ tolerations: 'not-array' })).toEqual([])
  })

  test('parses full toleration', () => {
    const result = parseTolerations({
      tolerations: [{
        key: 'node.kubernetes.io/not-ready',
        operator: 'Exists',
        effect: 'NoExecute',
        tolerationSeconds: 300,
      }],
    })
    expect(result[0]).toEqual({
      key: 'node.kubernetes.io/not-ready',
      operator: 'Exists',
      value: undefined,
      effect: 'NoExecute',
      tolerationSeconds: 300,
    })
  })

  test('toleration with Exists and no key means match all', () => {
    const result = parseTolerations({
      tolerations: [{ operator: 'Exists' }],
    })
    expect(result[0].key).toBe('')
    expect(result[0].operator).toBe('Exists')
  })

  test('toleration defaults operator to Equal', () => {
    const result = parseTolerations({
      tolerations: [{ key: 'dedicated', value: 'gpu' }],
    })
    expect(result[0].operator).toBe('Equal')
  })

  test('toleration with zero tolerationSeconds', () => {
    const result = parseTolerations({
      tolerations: [{ key: 'test', tolerationSeconds: 0 }],
    })
    expect(result[0].tolerationSeconds).toBe(0)
  })

  test('toleration without effect', () => {
    const result = parseTolerations({
      tolerations: [{ key: 'test', operator: 'Equal', value: 'v' }],
    })
    expect(result[0].effect).toBeUndefined()
  })

  test('parses multiple tolerations', () => {
    const result = parseTolerations({
      tolerations: [
        { key: 'gpu', operator: 'Equal', value: 'true' },
        { key: 'memory', operator: 'Equal', value: 'high' },
      ],
    })
    expect(result).toHaveLength(2)
    expect(result[0].key).toBe('gpu')
    expect(result[1].key).toBe('memory')
  })

  test('toleration with NoSchedule effect', () => {
    const result = parseTolerations({
      tolerations: [{ key: 'test', effect: 'NoSchedule' }],
    })
    expect(result[0].effect).toBe('NoSchedule')
  })

  test('toleration with PreferNoSchedule effect', () => {
    const result = parseTolerations({
      tolerations: [{ key: 'test', effect: 'PreferNoSchedule' }],
    })
    expect(result[0].effect).toBe('PreferNoSchedule')
  })
})

// =============================================================================
// parseNodeSelector
// =============================================================================

describe('parseNodeSelector', () => {
  test('empty map returns []', () => {
    expect(parseNodeSelector({ nodeSelector: {} })).toEqual([])
  })

  test('no nodeSelector returns []', () => {
    expect(parseNodeSelector({})).toEqual([])
  })

  test('null nodeSelector returns []', () => {
    expect(parseNodeSelector({ nodeSelector: null })).toEqual([])
  })

  test('non-object nodeSelector returns []', () => {
    expect(parseNodeSelector({ nodeSelector: 'not-object' })).toEqual([])
  })

  test('single entry', () => {
    const result = parseNodeSelector({ nodeSelector: { 'kubernetes.io/os': 'linux' } })
    expect(result).toEqual([{ key: 'kubernetes.io/os', value: 'linux' }])
  })

  test('multiple entries', () => {
    const result = parseNodeSelector({ nodeSelector: { a: '1', b: '2' } })
    expect(result).toHaveLength(2)
  })

  test('entries have correct keys and values', () => {
    const result = parseNodeSelector({
      nodeSelector: { 'disk': 'ssd', 'rack': '4b' },
    })
    const keys = result.map(e => e.key).sort()
    const values = result.map(e => e.value).sort()
    expect(keys).toEqual(['disk', 'rack'])
    expect(values).toEqual(['4b', 'ssd'])
  })
})

// =============================================================================
// parseVolumeClaimTemplates
// =============================================================================

describe('parseVolumeClaimTemplates', () => {
  test('no volumeClaimTemplates returns []', () => {
    expect(parseVolumeClaimTemplates({})).toEqual([])
  })

  test('empty array returns []', () => {
    expect(parseVolumeClaimTemplates({ volumeClaimTemplates: [] })).toEqual([])
  })

  test('non-array volumeClaimTemplates returns []', () => {
    expect(parseVolumeClaimTemplates({ volumeClaimTemplates: 'not-array' })).toEqual([])
  })

  test('parses single VCT with all fields', () => {
    const result = parseVolumeClaimTemplates({
      volumeClaimTemplates: [{
        metadata: { name: 'data' },
        spec: {
          storageClassName: 'gp3',
          accessModes: ['ReadWriteOnce'],
          resources: { requests: { storage: '10Gi' } },
        },
      }],
    })
    expect(result).toEqual([{
      name: 'data',
      storageClass: 'gp3',
      accessModes: ['ReadWriteOnce'],
      storage: '10Gi',
    }])
  })

  test('handles missing storageClass and storage', () => {
    const result = parseVolumeClaimTemplates({
      volumeClaimTemplates: [{
        metadata: { name: 'cache' },
        spec: { accessModes: ['ReadWriteOnce'] },
      }],
    })
    expect(result[0].storageClass).toBeUndefined()
    expect(result[0].storage).toBeUndefined()
  })

  test('handles missing metadata', () => {
    const result = parseVolumeClaimTemplates({
      volumeClaimTemplates: [{
        spec: { accessModes: ['ReadWriteOnce'] },
      }],
    })
    expect(result[0].name).toBe('')
  })

  test('handles missing spec', () => {
    const result = parseVolumeClaimTemplates({
      volumeClaimTemplates: [{
        metadata: { name: 'test' },
      }],
    })
    expect(result[0].name).toBe('test')
    expect(result[0].accessModes).toEqual([])
  })

  test('parses multiple VCTs', () => {
    const result = parseVolumeClaimTemplates({
      volumeClaimTemplates: [
        { metadata: { name: 'data' }, spec: { accessModes: ['ReadWriteOnce'] } },
        { metadata: { name: 'cache' }, spec: { accessModes: ['ReadWriteMany'] } },
      ],
    })
    expect(result).toHaveLength(2)
    expect(result[0].name).toBe('data')
    expect(result[1].name).toBe('cache')
  })

  test('handles multiple accessModes', () => {
    const result = parseVolumeClaimTemplates({
      volumeClaimTemplates: [{
        metadata: { name: 'multi' },
        spec: { accessModes: ['ReadWriteOnce', 'ReadWriteMany', 'ReadOnlyMany'] },
      }],
    })
    expect(result[0].accessModes).toEqual(['ReadWriteOnce', 'ReadWriteMany', 'ReadOnlyMany'])
  })

  test('handles VCT with large storage value', () => {
    const result = parseVolumeClaimTemplates({
      volumeClaimTemplates: [{
        metadata: { name: 'big' },
        spec: {
          accessModes: ['ReadWriteOnce'],
          resources: { requests: { storage: '1000Gi' } },
        },
      }],
    })
    expect(result[0].storage).toBe('1000Gi')
  })
})

// =============================================================================
// volumeTypeChipClass
// =============================================================================

describe('volumeTypeChipClass', () => {
  test('pvc -> chip--cm', () => expect(volumeTypeChipClass('pvc')).toBe('chip--cm'))
  test('secret -> chip--secret', () => expect(volumeTypeChipClass('secret')).toBe('chip--secret'))
  test('configMap -> chip--env', () => expect(volumeTypeChipClass('configMap')).toBe('chip--env'))
  test('emptyDir -> chip--port', () => expect(volumeTypeChipClass('emptyDir')).toBe('chip--port'))
  test('unknown -> chip--port', () => expect(volumeTypeChipClass('anything')).toBe('chip--port'))
  test('empty string -> chip--port', () => expect(volumeTypeChipClass('')).toBe('chip--port'))
})

// =============================================================================
// resolveVolumeTypeName
// =============================================================================

describe('resolveVolumeTypeName', () => {
  test('resolves configMap volume', () => {
    expect(resolveVolumeTypeName({ name: 'cfg', configMap: { name: 'x' } })).toBe('configMap')
  })
  test('resolves pvc volume', () => {
    expect(resolveVolumeTypeName({ name: 'data', persistentVolumeClaim: { claimName: 'pvc-1' } })).toBe('pvc')
  })
  test('resolves secret volume', () => {
    expect(resolveVolumeTypeName({ name: 'sec', secret: { secretName: 's' } })).toBe('secret')
  })
  test('resolves emptyDir volume', () => {
    expect(resolveVolumeTypeName({ name: 'tmp', emptyDir: {} })).toBe('emptyDir')
  })
  test('falls back to first unknown key', () => {
    const result = resolveVolumeTypeName({ name: 'x', someCustomVolume: {} })
    expect(result).toBe('someCustomVolume')
  })
})
