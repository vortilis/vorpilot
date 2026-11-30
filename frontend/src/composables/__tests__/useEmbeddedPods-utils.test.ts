/**
 * useEmbeddedPods-utils.test.ts — Unit tests for pure utility functions
 * exported from useEmbeddedPods.
 *
 * Tests: buildEmbeddedSlotKey, extractLabelSelector, getWatchResourceType,
 * isPodSlotKey (from resourceEventHandlers).
 *
 * These are pure functions — no composable lifecycle or mock setup needed.
 */

import { describe, test, expect } from 'vitest'
import {
  buildEmbeddedSlotKey,
  extractLabelSelector,
  getWatchResourceType,
} from '@/composables/useEmbeddedPods'
import { isPodSlotKey } from '@/config/resourceEventHandlers'
import type { ParsedResource } from '@/composables/useResourceDetail'
import {
  createDeployment,
  createStatefulSet,
  createDaemonSet,
  createReplicaSet,
  createJob,
  createCronJob,
  createResourceWithoutSelector,
  createService,
} from './useEmbeddedPods-helpers'

// =============================================================================
// Tests: buildEmbeddedSlotKey
// =============================================================================

describe('buildEmbeddedSlotKey', () => {
  test('builds pods key with core/v1 group', () => {
    const key = buildEmbeddedSlotKey('pods', 'default.my-deploy')
    expect(key).toBe('_embedded/core/v1/pods/default.my-deploy')
  })

  test('builds jobs key with batch/v1 group', () => {
    const key = buildEmbeddedSlotKey('jobs', 'monitoring.daily-backup')
    expect(key).toBe('_embedded/batch/v1/jobs/monitoring.daily-backup')
  })

  test('handles namespace with hyphens', () => {
    const key = buildEmbeddedSlotKey('pods', 'my-app-namespace.my-pod')
    expect(key).toBe('_embedded/core/v1/pods/my-app-namespace.my-pod')
  })

  test('handles resource name with hyphens and numbers', () => {
    const key = buildEmbeddedSlotKey('pods', 'default.app-v2-123')
    expect(key).toBe('_embedded/core/v1/pods/default.app-v2-123')
  })

  test('key format uses 5 segments with slash separator', () => {
    const key = buildEmbeddedSlotKey('pods', 'ns1.name1')
    const parts = key.split('/')
    expect(parts).toHaveLength(5)
    expect(parts[0]).toBe('_embedded')
    expect(parts[1]).toBe('core')
    expect(parts[2]).toBe('v1')
    expect(parts[3]).toBe('pods')
    expect(parts[4]).toBe('ns1.name1')
  })

  test('builds node mode key with _node prefix', () => {
    const key = buildEmbeddedSlotKey('pods', '_node.my-node-001')
    expect(key).toBe('_embedded/core/v1/pods/_node.my-node-001')
  })

  test('builds namespace mode key with _ns prefix', () => {
    const key = buildEmbeddedSlotKey('pods', '_ns.kube-system')
    expect(key).toBe('_embedded/core/v1/pods/_ns.kube-system')
  })
})

// =============================================================================
// Tests: extractLabelSelector
// =============================================================================

describe('extractLabelSelector', () => {
  test('returns null when spec.selector.matchLabels absent', () => {
    const res = createResourceWithoutSelector()
    expect(extractLabelSelector(res)).toBeNull()
  })

  test('returns null when matchLabels is empty object', () => {
    const res = createDeployment()
    res.spec = { selector: { matchLabels: {} } }
    expect(extractLabelSelector(res)).toBeNull()
  })

  test('returns label string for single label', () => {
    const res: ParsedResource = {
      kind: 'Deployment',
      apiVersion: 'apps/v1',
      metadata: { name: 'app', namespace: 'default', uid: 'uid1', resourceVersion: '1' },
      spec: { selector: { matchLabels: { app: 'nginx' } } } as Record<string, unknown>,
    } as ParsedResource
    const result = extractLabelSelector(res)
    expect(result).toBe('app=nginx')
  })

  test('returns comma-separated string for multiple labels', () => {
    const res = createDeployment()
    const result = extractLabelSelector(res)
    expect(result).toMatch(/^(app=nginx,tier=web|tier=web,app=nginx)$/)
  })

  test('handles special characters in label values', () => {
    const res: ParsedResource = {
      kind: 'Deployment',
      apiVersion: 'apps/v1',
      metadata: { name: 'app', namespace: 'default', uid: 'uid1', resourceVersion: '1' },
      spec: {
        selector: { matchLabels: { 'version': 'v1.0.0', 'env': 'prod-us-east-1' } },
      } as Record<string, unknown>,
    } as ParsedResource
    const result = extractLabelSelector(res)
    expect(result).toContain('version=v1.0.0')
    expect(result).toContain('env=prod-us-east-1')
  })

  test('returns null when spec is undefined', () => {
    const res: ParsedResource = {
      kind: 'Deployment',
      apiVersion: 'apps/v1',
      metadata: { name: 'app', namespace: 'default', uid: 'uid1', resourceVersion: '1' },
    } as ParsedResource
    expect(extractLabelSelector(res)).toBeNull()
  })

  test('returns null when selector is undefined', () => {
    const res: ParsedResource = {
      kind: 'Deployment',
      apiVersion: 'apps/v1',
      metadata: { name: 'app', namespace: 'default', uid: 'uid1', resourceVersion: '1' },
      spec: {} as Record<string, unknown>,
    } as ParsedResource
    expect(extractLabelSelector(res)).toBeNull()
  })
})

// =============================================================================
// Tests: getWatchResourceType
// =============================================================================

describe('getWatchResourceType', () => {
  test('returns "jobs" for CronJob kind', () => {
    expect(getWatchResourceType(createCronJob())).toBe('jobs')
  })

  test('returns "pods" for Deployment kind', () => {
    expect(getWatchResourceType(createDeployment())).toBe('pods')
  })

  test('returns "pods" for StatefulSet kind', () => {
    expect(getWatchResourceType(createStatefulSet())).toBe('pods')
  })

  test('returns "pods" for DaemonSet kind', () => {
    expect(getWatchResourceType(createDaemonSet())).toBe('pods')
  })

  test('returns "pods" for ReplicaSet kind', () => {
    expect(getWatchResourceType(createReplicaSet())).toBe('pods')
  })

  test('returns "pods" for Job kind', () => {
    expect(getWatchResourceType(createJob())).toBe('pods')
  })

  test('returns "pods" for unknown workload kind', () => {
    const res: ParsedResource = {
      kind: 'CustomWorkload',
      apiVersion: 'custom/v1',
      metadata: { name: 'custom', namespace: 'default', uid: 'uid1', resourceVersion: '1' },
    } as ParsedResource
    expect(getWatchResourceType(res)).toBe('pods')
  })
})

// =============================================================================
// Tests: isPodSlotKey (synthetic key fix)
// =============================================================================

describe('isPodSlotKey — synthetic key fix', () => {
  test('returns true for canonical "core/v1/pods/ns:*"', () => {
    expect(isPodSlotKey('core/v1/pods/ns:*')).toBe(true)
  })

  test('returns true for canonical "core/v1/pods/ns:default"', () => {
    expect(isPodSlotKey('core/v1/pods/ns:default')).toBe(true)
  })

  test('returns true for synthetic "_embedded/core/v1/pods/default.my-deploy"', () => {
    expect(isPodSlotKey('_embedded/core/v1/pods/default.my-deploy')).toBe(true)
  })

  test('returns true for synthetic "_embedded/core/v1/pods/monitoring.backup-job"', () => {
    expect(isPodSlotKey('_embedded/core/v1/pods/monitoring.backup-job')).toBe(true)
  })

  test('returns false for "_embedded/batch/v1/jobs/default.my-cron"', () => {
    expect(isPodSlotKey('_embedded/batch/v1/jobs/default.my-cron')).toBe(false)
  })

  test('returns false for "batch/v1/jobs/ns:*"', () => {
    expect(isPodSlotKey('batch/v1/jobs/ns:*')).toBe(false)
  })

  test('returns false for "apps/v1/deployments/ns:default"', () => {
    expect(isPodSlotKey('apps/v1/deployments/ns:default')).toBe(false)
  })

  test('returns false for "core/v1/nodes"', () => {
    expect(isPodSlotKey('core/v1/nodes')).toBe(false)
  })

  test('returns false for arbitrary malformed keys', () => {
    expect(isPodSlotKey('invalid/key')).toBe(false)
    expect(isPodSlotKey('')).toBe(false)
    expect(isPodSlotKey('_embedded/pods')).toBe(false)
  })
})

// =============================================================================
// Tests: extractLabelSelector — selectorPath parameter
// =============================================================================

describe('extractLabelSelector — selectorPath', () => {
  test('reads spec.selector as flat map when selectorPath is "direct"', () => {
    const res = createService('svc', 'default', { app: 'myapp', tier: 'frontend' })
    const result = extractLabelSelector(res, 'direct')
    expect(result).toMatch(/app=myapp/)
    expect(result).toMatch(/tier=frontend/)
  })

  test('returns null when spec.selector is empty and selectorPath is "direct"', () => {
    const res = createService('headless-svc', 'default', {})
    expect(extractLabelSelector(res, 'direct')).toBeNull()
  })

  test('returns null when spec.selector is absent and selectorPath is "direct"', () => {
    const res: ParsedResource = {
      kind: 'Service',
      apiVersion: 'v1',
      metadata: { name: 'ext-svc', namespace: 'default', uid: 'uid-ext', resourceVersion: '1' },
      spec: {} as Record<string, unknown>,
    } as ParsedResource
    expect(extractLabelSelector(res, 'direct')).toBeNull()
  })

  test('default (no selectorPath arg) still reads spec.selector.matchLabels', () => {
    const res = createDeployment()
    const result = extractLabelSelector(res)
    expect(result).toMatch(/app=nginx/)
  })
})
