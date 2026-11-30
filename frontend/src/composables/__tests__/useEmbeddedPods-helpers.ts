/**
 * useEmbeddedPods-helpers.ts — Shared test fixtures and mock factories
 * for useEmbeddedPods test suite.
 *
 * Contains:
 * - K8s resource factories (createDeployment, createService, createCronJob)
 * - Mock setup helper (createEmbeddedPodsMocks) for composable-level tests
 *
 * Used by: useEmbeddedPods.test.ts, useEmbeddedPods-utils.test.ts
 */

import { vi } from 'vitest'
import { computed } from 'vue'
import type { ParsedResource } from '@/composables/useResourceDetail'
import type { useScoutClient } from '@/services/scoutClient'
import type { useClusterCacheStore } from '@/stores/clusterCache'
import type { useTableColumns } from '@/composables/useTableColumns'

// =============================================================================
// K8s Resource Factories
// =============================================================================

/** Factory: create a Deployment resource with spec.selector.matchLabels */
export function createDeployment(name: string = 'test-deploy', namespace: string = 'default'): ParsedResource {
  return {
    kind: 'Deployment',
    apiVersion: 'apps/v1',
    metadata: { name, namespace, uid: 'uid-deploy-1', resourceVersion: '1' },
    spec: {
      selector: { matchLabels: { app: 'nginx', tier: 'web' } },
      replicas: 3,
    } as Record<string, unknown>,
  } as ParsedResource
}

/** Factory: create a CronJob resource */
export function createCronJob(name: string = 'test-cron', namespace: string = 'default'): ParsedResource {
  return {
    kind: 'CronJob',
    apiVersion: 'batch/v1',
    metadata: { name, namespace, uid: 'uid-cron-1', resourceVersion: '1' },
    spec: {
      schedule: '*/5 * * * *',
      jobTemplate: {
        spec: { template: { spec: { containers: [{ name: 'busybox', image: 'busybox' }] } } },
      },
    } as Record<string, unknown>,
  } as ParsedResource
}

/** Factory: create a Service resource with a flat spec.selector */
export function createService(
  name: string = 'test-svc',
  namespace: string = 'default',
  selector: Record<string, string> = { app: 'myapp' },
): ParsedResource {
  return {
    kind: 'Service',
    apiVersion: 'v1',
    metadata: { name, namespace, uid: 'uid-svc-1', resourceVersion: '1' },
    spec: { selector, type: 'ClusterIP' } as Record<string, unknown>,
  } as ParsedResource
}

/** Factory: create a StatefulSet resource */
export function createStatefulSet(name: string = 'test-sts', namespace: string = 'default'): ParsedResource {
  return {
    kind: 'StatefulSet',
    apiVersion: 'apps/v1',
    metadata: { name, namespace, uid: 'uid-sts-1', resourceVersion: '1' },
    spec: {
      selector: { matchLabels: { app: 'redis' } },
      replicas: 1,
    } as Record<string, unknown>,
  } as ParsedResource
}

/** Factory: create a DaemonSet resource */
export function createDaemonSet(name: string = 'test-ds', namespace: string = 'default'): ParsedResource {
  return {
    kind: 'DaemonSet',
    apiVersion: 'apps/v1',
    metadata: { name, namespace, uid: 'uid-ds-1', resourceVersion: '1' },
    spec: {
      selector: { matchLabels: { component: 'monitor' } },
    } as Record<string, unknown>,
  } as ParsedResource
}

/** Factory: create a ReplicaSet resource */
export function createReplicaSet(name: string = 'test-rs', namespace: string = 'default'): ParsedResource {
  return {
    kind: 'ReplicaSet',
    apiVersion: 'apps/v1',
    metadata: { name, namespace, uid: 'uid-rs-1', resourceVersion: '1' },
    spec: {
      selector: { matchLabels: { run: 'app' } },
    } as Record<string, unknown>,
  } as ParsedResource
}

/** Factory: create a Job resource */
export function createJob(name: string = 'test-job', namespace: string = 'default'): ParsedResource {
  return {
    kind: 'Job',
    apiVersion: 'batch/v1',
    metadata: { name, namespace, uid: 'uid-job-1', resourceVersion: '1' },
    spec: {
      selector: { matchLabels: { 'controller-uid': 'abc123' } },
    } as Record<string, unknown>,
  } as ParsedResource
}

/** Factory: create a Deployment with no spec.selector (edge case) */
export function createResourceWithoutSelector(name: string = 'no-selector', namespace: string = 'default'): ParsedResource {
  return {
    kind: 'Deployment',
    apiVersion: 'apps/v1',
    metadata: { name, namespace, uid: 'uid-no-sel', resourceVersion: '1' },
    spec: {} as Record<string, unknown>,
  } as ParsedResource
}

// =============================================================================
// Mock Setup Helper
// =============================================================================

/** Return type for createEmbeddedPodsMocks — provides typed access to all mocks */
export interface EmbeddedPodsMocks {
  mockAdapter: ReturnType<typeof useScoutClient>
  mockCache: ReturnType<typeof useClusterCacheStore>
  mockTableColumns: ReturnType<typeof useTableColumns>
}

/**
 * Create standard mocks for useEmbeddedPods composable tests.
 *
 * Sets up mockAdapter (watchResources), mockCache (getResourceSlot, getSlotIfExists,
 * setSlotSubscription, forceRefreshSlot, cacheVersion), and mockTableColumns.
 *
 * Also wires up vi.mocked() return values for useScoutClient, useClusterCacheStore,
 * and useTableColumns.
 *
 * @param mockedUseScoutClient - The mocked useScoutClient import
 * @param mockedUseClusterCacheStore - The mocked useClusterCacheStore import
 * @param mockedUseTableColumns - The mocked useTableColumns import
 * @param cacheSlotOverrides - Optional overrides for getSlotIfExists return value
 */
export function createEmbeddedPodsMocks(
  mockedUseScoutClient: typeof useScoutClient,
  mockedUseClusterCacheStore: typeof useClusterCacheStore,
  mockedUseTableColumns: typeof useTableColumns,
  cacheSlotOverrides?: Record<string, unknown>,
): EmbeddedPodsMocks {
  const mockAdapter = {
    watchResources: vi.fn(() => vi.fn()),
  } as unknown as ReturnType<typeof useScoutClient>

  const defaultSlot = {
    data: [],
    subscriptionStatus: 'active',
    connectionHealth: 'live',
    lastUpdate: new Date(),
    ...cacheSlotOverrides,
  }

  const mockCache = {
    getResourceSlot: vi.fn(),
    getSlotIfExists: vi.fn(() => defaultSlot),
    setSlotSubscription: vi.fn(),
    forceRefreshSlot: vi.fn(),
    cacheVersion: 1,
  } as unknown as ReturnType<typeof useClusterCacheStore>

  const mockTableColumns = {
    columns: [],
    isReady: computed(() => true),
  } as unknown as ReturnType<typeof useTableColumns>

  vi.mocked(mockedUseScoutClient).mockReturnValue(mockAdapter)
  vi.mocked(mockedUseClusterCacheStore).mockReturnValue(mockCache)
  vi.mocked(mockedUseTableColumns).mockReturnValue(mockTableColumns)

  return { mockAdapter, mockCache, mockTableColumns }
}
