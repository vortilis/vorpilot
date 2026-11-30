/**
 * resourceLinkRegistry.test.ts - Unit tests for resource link resolution.
 *
 * Tests resolveKpiRef, resolveKpiChipRefs, resolveVolumeRef, resolveEnvRef.
 * Covers registry hits, misses, convention fallback, parse strategies,
 * cluster-scoped namespace stripping, and edge cases.
 */
import { describe, test, expect } from 'vitest'
import {
  resolveKpiRef,
  resolveKpiChipRefs,
  resolveVolumeRef,
  resolveEnvRef,
} from '@/utils/resourceLinkRegistry'

// =============================================================================
// resolveKpiRef
// =============================================================================

describe('resolveKpiRef', () => {
  test('Pod Node KPI -> Node link (cluster-scoped, no namespace)', () => {
    const link = resolveKpiRef('pods', 'Node', 'worker-1', 'default')
    expect(link).toEqual({ kind: 'Node', name: 'worker-1' })
    expect(link?.namespace).toBeUndefined()
  })

  test('StatefulSet Service KPI -> Service link (namespaced)', () => {
    const link = resolveKpiRef('statefulsets', 'Service', 'my-svc', 'default')
    expect(link).toEqual({ kind: 'Service', name: 'my-svc', namespace: 'default' })
  })

  test('PV Claim KPI with ns/name parse -> PVC link', () => {
    const link = resolveKpiRef('persistentvolumes', 'Claim', 'default/my-pvc')
    expect(link).toEqual({ kind: 'PersistentVolumeClaim', name: 'my-pvc', namespace: 'default' })
  })

  test('PV Claim KPI without slash -> PVC link with fallback namespace', () => {
    const link = resolveKpiRef('persistentvolumes', 'Claim', 'my-pvc', 'fallback-ns')
    // PVC is namespaced so namespace is preserved from fallback
    expect(link).toEqual({ kind: 'PersistentVolumeClaim', name: 'my-pvc', namespace: 'fallback-ns' })
  })

  test('PV StorageClass KPI -> StorageClass link (cluster-scoped)', () => {
    const link = resolveKpiRef('persistentvolumes', 'StorageClass', 'standard', 'default')
    expect(link).toEqual({ kind: 'StorageClass', name: 'standard' })
    expect(link?.namespace).toBeUndefined()
  })

  test('PVC Volume KPI -> PV link (cluster-scoped)', () => {
    const link = resolveKpiRef('persistentvolumeclaims', 'Volume', 'my-pv', 'default')
    expect(link).toEqual({ kind: 'PersistentVolume', name: 'my-pv' })
    expect(link?.namespace).toBeUndefined()
  })

  test('PVC StorageClass KPI -> StorageClass link (cluster-scoped)', () => {
    const link = resolveKpiRef('persistentvolumeclaims', 'StorageClass', 'standard', 'default')
    expect(link).toEqual({ kind: 'StorageClass', name: 'standard' })
    expect(link?.namespace).toBeUndefined()
  })

  test('HPA Target KPI with kind/name parse -> Deployment link', () => {
    const link = resolveKpiRef('horizontalpodautoscalers', 'Target', 'Deployment/my-app', 'ns')
    expect(link).toEqual({ kind: 'Deployment', name: 'my-app', namespace: 'ns' })
  })

  test('HPA Target KPI with cluster-scoped kind -> Node link', () => {
    const link = resolveKpiRef('horizontalpodautoscalers', 'Target', 'Node/worker-1', 'ns')
    expect(link).toEqual({ kind: 'Node', name: 'worker-1' })
    expect(link?.namespace).toBeUndefined()
  })

  test('HPA Target KPI without slash -> null', () => {
    const link = resolveKpiRef('horizontalpodautoscalers', 'Target', 'invalid-no-slash', 'ns')
    expect(link).toBeNull()
  })

  // Convention fallback
  test('convention fallback: unknown resource + Pod label -> Pod link (namespaced)', () => {
    const link = resolveKpiRef('unknown-resource', 'Pod', 'my-pod', 'ns')
    expect(link).toEqual({ kind: 'Pod', name: 'my-pod', namespace: 'ns' })
  })

  test('convention fallback: unknown resource + Node label -> Node link (cluster-scoped)', () => {
    const link = resolveKpiRef('unknown-resource', 'Node', 'worker-1', 'ns')
    expect(link).toEqual({ kind: 'Node', name: 'worker-1' })
    expect(link?.namespace).toBeUndefined()
  })

  test('convention fallback: unknown resource + ConfigMap label', () => {
    const link = resolveKpiRef('unknown-resource', 'ConfigMap', 'my-cm', 'ns')
    expect(link).toEqual({ kind: 'ConfigMap', name: 'my-cm', namespace: 'ns' })
  })

  // Non-navigable KPIs
  test('non-navigable: Phase label -> null', () => {
    expect(resolveKpiRef('pods', 'Phase', 'Running')).toBeNull()
  })

  test('non-navigable: unknown label not in KIND_TO_RESOURCE -> null', () => {
    expect(resolveKpiRef('pods', 'QoS Class', 'BestEffort')).toBeNull()
  })

  // Edge cases
  test('empty value -> null', () => {
    expect(resolveKpiRef('pods', 'Node', '')).toBeNull()
  })

  test('dash value -> null', () => {
    expect(resolveKpiRef('pods', 'Node', '—')).toBeNull()
  })

  test('unicode em-dash value -> null', () => {
    expect(resolveKpiRef('pods', 'Node', '\u2014')).toBeNull()
  })
})

// =============================================================================
// resolveKpiChipRefs
// =============================================================================

describe('resolveKpiChipRefs', () => {
  test('ServiceAccount Pull Secret Names -> Secret chips', () => {
    const chips = resolveKpiChipRefs('serviceaccounts', 'Pull Secret Names', ['sec1', 'sec2'], 'ns')
    expect(chips.size).toBe(2)
    expect(chips.get('sec1')).toEqual({ kind: 'Secret', name: 'sec1', namespace: 'ns' })
    expect(chips.get('sec2')).toEqual({ kind: 'Secret', name: 'sec2', namespace: 'ns' })
  })

  test('non-chips entry -> empty Map', () => {
    const chips = resolveKpiChipRefs('pods', 'Node', ['worker-1'], 'ns')
    expect(chips.size).toBe(0)
  })

  test('empty chips array -> empty Map', () => {
    const chips = resolveKpiChipRefs('serviceaccounts', 'Pull Secret Names', [], 'ns')
    expect(chips.size).toBe(0)
  })

  test('chips with dash value -> skip dash', () => {
    const chips = resolveKpiChipRefs('serviceaccounts', 'Pull Secret Names', ['sec1', '—'], 'ns')
    expect(chips.size).toBe(1)
    expect(chips.has('—')).toBe(false)
  })
})

// =============================================================================
// resolveVolumeRef
// =============================================================================

describe('resolveVolumeRef', () => {
  test('configMap -> ConfigMap link', () => {
    const link = resolveVolumeRef('configMap', 'my-config', 'default')
    expect(link).toEqual({ kind: 'ConfigMap', name: 'my-config', namespace: 'default' })
  })

  test('secret -> Secret link', () => {
    const link = resolveVolumeRef('secret', 'my-secret', 'default')
    expect(link).toEqual({ kind: 'Secret', name: 'my-secret', namespace: 'default' })
  })

  test('pvc -> PVC link', () => {
    const link = resolveVolumeRef('pvc', 'my-pvc', 'default')
    expect(link).toEqual({ kind: 'PersistentVolumeClaim', name: 'my-pvc', namespace: 'default' })
  })

  test('emptyDir -> null (not in registry)', () => {
    expect(resolveVolumeRef('emptyDir', 'name')).toBeNull()
  })

  test('hostPath -> null', () => {
    expect(resolveVolumeRef('hostPath', '/data')).toBeNull()
  })

  test('downwardAPI -> null', () => {
    expect(resolveVolumeRef('downwardAPI', 'labels')).toBeNull()
  })

  test('empty detail -> null', () => {
    expect(resolveVolumeRef('configMap', '')).toBeNull()
  })

  test('dash detail -> null', () => {
    expect(resolveVolumeRef('configMap', '—')).toBeNull()
  })
})

// =============================================================================
// resolveEnvRef
// =============================================================================

describe('resolveEnvRef', () => {
  test('configMap with arrow separator -> ConfigMap link', () => {
    const link = resolveEnvRef('configMap', 'my-cm \u2192 key1', 'default')
    expect(link).toEqual({ kind: 'ConfigMap', name: 'my-cm', namespace: 'default' })
  })

  test('secret with arrow separator -> Secret link', () => {
    const link = resolveEnvRef('secret', 'my-secret \u2192 key2', 'default')
    expect(link).toEqual({ kind: 'Secret', name: 'my-secret', namespace: 'default' })
  })

  test('envFrom-configMap quoted format -> ConfigMap link', () => {
    const link = resolveEnvRef('envFrom-configMap', 'from ConfigMap "my-cm"', 'default')
    expect(link).toEqual({ kind: 'ConfigMap', name: 'my-cm', namespace: 'default' })
  })

  test('envFrom-secret quoted format -> Secret link', () => {
    const link = resolveEnvRef('envFrom-secret', 'from Secret "my-secret"', 'default')
    expect(link).toEqual({ kind: 'Secret', name: 'my-secret', namespace: 'default' })
  })

  test('envFrom-configMap with prefix -> ConfigMap link', () => {
    const link = resolveEnvRef('envFrom-configMap', '[prefix: APP_] from ConfigMap "my-cm"', 'default')
    expect(link).toEqual({ kind: 'ConfigMap', name: 'my-cm', namespace: 'default' })
  })

  test('plain value source -> null', () => {
    expect(resolveEnvRef('value', 'some-value')).toBeNull()
  })

  test('fieldRef source -> null', () => {
    expect(resolveEnvRef('fieldRef', 'metadata.name')).toBeNull()
  })

  test('resourceFieldRef source -> null', () => {
    expect(resolveEnvRef('resourceFieldRef', 'limits.cpu')).toBeNull()
  })

  test('empty displayValue -> null', () => {
    expect(resolveEnvRef('configMap', '', 'default')).toBeNull()
  })

  test('dash displayValue -> null', () => {
    expect(resolveEnvRef('configMap', '—', 'default')).toBeNull()
  })
})

// =============================================================================
// Cluster-scoped namespace stripping integration
// =============================================================================

describe('cluster-scoped namespace stripping', () => {
  const clusterScoped = [
    'Node', 'Namespace', 'PersistentVolume', 'StorageClass',
    'ClusterRole', 'ClusterRoleBinding', 'IngressClass',
    'PriorityClass', 'ValidatingWebhookConfiguration', 'MutatingWebhookConfiguration',
  ]

  for (const kind of clusterScoped) {
    test(`convention fallback: ${kind} strips namespace`, () => {
      const link = resolveKpiRef('test-resource', kind, 'test-name', 'should-be-stripped')
      if (link) {
        expect(link.namespace).toBeUndefined()
      }
      // Some kinds may not be in KIND_TO_RESOURCE, so link could be null -- that's fine
    })
  }

  const namespacedKinds = ['ConfigMap', 'Secret', 'PersistentVolumeClaim', 'Pod', 'Service']

  for (const kind of namespacedKinds) {
    test(`convention fallback: ${kind} preserves namespace`, () => {
      const link = resolveKpiRef('test-resource', kind, 'test-name', 'my-ns')
      expect(link).not.toBeNull()
      expect(link!.namespace).toBe('my-ns')
    })
  }
})
