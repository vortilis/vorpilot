/**
 * useDrilldown.test.ts - Unit tests for drilldown navigation composable
 *
 * Tests pure helper functions and the DRILLDOWN_MATRIX constant:
 * - extractSimpleName: resource key extraction
 * - parseDrilldownFrom: URL query param parsing
 * - buildLabelSelector: label selector string construction
 * - buildDrilldownCommonQuery: cluster-scoped ns guard
 * - DRILLDOWN_MATRIX: matrix completeness, bare-drilldown invariants,
 *   cluster-scoped invariants
 * - clearDrilldownNavigation: routing logic with router.back() / replace()
 * - dismissDrilldown: dismiss chip without navigating back
 *
 * Note: the useDrilldown() composable itself requires full Vue + Pinia +
 * Router context and is tested via the isDeploymentToPodsDrilldown harness
 * below plus integration (ResourceView e2e tests). The private inner
 * function buildDrilldownQuery is a closure; its core ns-stamping logic
 * lives in the module-level pure `buildDrilldownCommonQuery` (covered here).
 */

import { describe, test, expect, vi } from 'vitest'
import { defineComponent, nextTick } from 'vue'
import { mount } from '@vue/test-utils'
import { createRouter, createMemoryHistory } from 'vue-router'
import { createPinia, setActivePinia } from 'pinia'
import {
  extractSimpleName,
  parseDrilldownFrom,
  buildLabelSelector,
  buildOwnerRefFieldSelector,
  buildDrilldownCommonQuery,
  clearDrilldownNavigation,
  dismissDrilldown,
  DRILLDOWN_MATRIX,
  useDrilldown,
} from '@/composables/useDrilldown'
import type { DrilldownInfo, DrilldownTarget } from '@/composables/useDrilldown'
import type { ResourceRow } from '@/services/adapters/types'

// =============================================================================
// extractSimpleName
// =============================================================================

describe('extractSimpleName', () => {
  test('returns plain name for core resources (no dot)', () => {
    expect(extractSimpleName('pods')).toBe('pods')
    expect(extractSimpleName('nodes')).toBe('nodes')
    expect(extractSimpleName('namespaces')).toBe('namespaces')
    expect(extractSimpleName('services')).toBe('services')
  })

  test('extracts name after last dot for group-prefixed key', () => {
    expect(extractSimpleName('apps.deployments')).toBe('deployments')
    expect(extractSimpleName('apps.replicasets')).toBe('replicasets')
    expect(extractSimpleName('apps.statefulsets')).toBe('statefulsets')
    expect(extractSimpleName('apps.daemonsets')).toBe('daemonsets')
    expect(extractSimpleName('batch.jobs')).toBe('jobs')
    expect(extractSimpleName('batch.cronjobs')).toBe('cronjobs')
  })

  test('extracts last segment for multi-part group prefixes', () => {
    expect(extractSimpleName('cert-manager.io.certificates')).toBe('certificates')
    expect(extractSimpleName('networking.k8s.io.ingresses')).toBe('ingresses')
  })

  test('returns full string when no dot present', () => {
    expect(extractSimpleName('customresource')).toBe('customresource')
  })

  test('returns empty string for empty input', () => {
    expect(extractSimpleName('')).toBe('')
  })
})

// =============================================================================
// parseDrilldownFrom
// =============================================================================

describe('parseDrilldownFrom', () => {
  test('parses valid format: sourceType/sourceName', () => {
    const result = parseDrilldownFrom('deployments/nginx-deploy')
    expect(result).toEqual<DrilldownInfo>({
      sourceType: 'deployments',
      sourceName: 'nginx-deploy',
    })
  })

  test('parses sourceName with slashes (splits on first slash only)', () => {
    const result = parseDrilldownFrom('nodes/node-1/extra')
    expect(result).toEqual<DrilldownInfo>({
      sourceType: 'nodes',
      sourceName: 'node-1/extra',
    })
  })

  test('parses all supported source types', () => {
    const cases: [string, DrilldownInfo][] = [
      ['nodes/gke-node-1', { sourceType: 'nodes', sourceName: 'gke-node-1' }],
      ['namespaces/kube-system', { sourceType: 'namespaces', sourceName: 'kube-system' }],
      ['deployments/my-app', { sourceType: 'deployments', sourceName: 'my-app' }],
      ['cronjobs/my-cron', { sourceType: 'cronjobs', sourceName: 'my-cron' }],
    ]
    for (const [input, expected] of cases) {
      expect(parseDrilldownFrom(input)).toEqual(expected)
    }
  })

  test('returns null for empty string', () => {
    expect(parseDrilldownFrom('')).toBeNull()
  })

  test('returns null for string without slash', () => {
    expect(parseDrilldownFrom('invalid')).toBeNull()
  })

  test('returns null for null input', () => {
    expect(parseDrilldownFrom(null)).toBeNull()
  })

  test('returns null for undefined input', () => {
    expect(parseDrilldownFrom(undefined)).toBeNull()
  })

  test('returns null for number input', () => {
    expect(parseDrilldownFrom(42)).toBeNull()
  })

  test('returns null for object input', () => {
    expect(parseDrilldownFrom({})).toBeNull()
  })

  test('handles single-char source type and name', () => {
    const result = parseDrilldownFrom('a/b')
    expect(result).toEqual({ sourceType: 'a', sourceName: 'b' })
  })
})

// =============================================================================
// buildLabelSelector
// =============================================================================

describe('buildLabelSelector', () => {
  test('converts single label to selector string', () => {
    expect(buildLabelSelector({ app: 'nginx' })).toBe('app=nginx')
  })

  test('converts multiple labels to comma-separated selector string', () => {
    const result = buildLabelSelector({ app: 'nginx', env: 'prod' })
    // Order is not guaranteed but should contain both
    expect(result).toContain('app=nginx')
    expect(result).toContain('env=prod')
    expect(result).toContain(',')
  })

  test('converts three labels correctly', () => {
    const result = buildLabelSelector({ app: 'web', version: 'v1', tier: 'frontend' })
    expect(result.split(',')).toHaveLength(3)
    expect(result).toContain('app=web')
    expect(result).toContain('version=v1')
    expect(result).toContain('tier=frontend')
  })

  test('returns empty string for empty labels', () => {
    expect(buildLabelSelector({})).toBe('')
  })

  test('handles label values with special characters', () => {
    expect(buildLabelSelector({ 'app.kubernetes.io/name': 'nginx' })).toBe('app.kubernetes.io/name=nginx')
  })
})

// =============================================================================
// DRILLDOWN_MATRIX
// =============================================================================

describe('DRILLDOWN_MATRIX', () => {
  test('includes all expected source types', () => {
    const expectedSources = [
      'nodes',
      'namespaces',
      'deployments',
      'replicasets',
      'statefulsets',
      'daemonsets',
      'jobs',
      'services',
      'cronjobs',
    ]
    for (const source of expectedSources) {
      expect(DRILLDOWN_MATRIX).toHaveProperty(source)
    }
  })

  test('nodes -> pods via fieldSelector (direct)', () => {
    const entry = DRILLDOWN_MATRIX.nodes
    expect(entry.targetResourceType).toBe('pods')
    expect(entry.filterType).toBe('fieldSelector')
    expect(entry.dataSource).toBe('direct')
    expect(entry.fieldPath).toBe('spec.nodeName')
  })

  test('namespaces -> pods via namespace filter (direct)', () => {
    const entry = DRILLDOWN_MATRIX.namespaces
    expect(entry.targetResourceType).toBe('pods')
    expect(entry.filterType).toBe('namespace')
    expect(entry.dataSource).toBe('direct')
    expect(entry.fieldPath).toBeUndefined()
  })

  test('deployments -> pods via bare drilldown', () => {
    // Matrix only stamps drilldownFrom (+ ns). <DeploymentRsTracker> writes
    // ?fieldSelector=...metadata.ownerReferences[].name in (...) at mount time.
    const entry = DRILLDOWN_MATRIX.deployments
    expect(entry.targetResourceType).toBe('pods')
    expect(entry.filterType).toBe('none')
    expect(entry.dataSource).toBe('direct')
    expect(entry.selectorPath).toBeUndefined()
    expect(entry.ownerKind).toBeUndefined()
    expect(entry.fieldPath).toBeUndefined()
  })

  test('ownerKind entries set StatefulSet/DaemonSet/Job/ReplicaSet correctly', () => {
    expect(DRILLDOWN_MATRIX.statefulsets.ownerKind).toBe('StatefulSet')
    expect(DRILLDOWN_MATRIX.daemonsets.ownerKind).toBe('DaemonSet')
    expect(DRILLDOWN_MATRIX.jobs.ownerKind).toBe('Job')
    expect(DRILLDOWN_MATRIX.replicasets.ownerKind).toBe('ReplicaSet')
    // All four are fieldSelector + direct
    for (const key of ['statefulsets', 'daemonsets', 'jobs', 'replicasets'] as const) {
      expect(DRILLDOWN_MATRIX[key].filterType).toBe('fieldSelector')
      expect(DRILLDOWN_MATRIX[key].dataSource).toBe('direct')
      expect(DRILLDOWN_MATRIX[key].fieldPath).toBeUndefined()
    }
  })

  test('cronjobs uses two-key ownerRef selector (name + kind)', () => {
    const entry = DRILLDOWN_MATRIX.cronjobs
    expect(entry.filterType).toBe('fieldSelector')
    expect(entry.dataSource).toBe('direct')
    expect(entry.ownerKind).toBe('CronJob')
    expect(entry.fieldPath).toBeUndefined()
  })

  test('services remain label-based (deployments migrated to bare drilldown)', () => {
    expect(DRILLDOWN_MATRIX.services.filterType).toBe('labelSelector')
  })

  test('services -> pods via labelSelector (getResource, selectorPath: direct)', () => {
    const entry = DRILLDOWN_MATRIX.services
    expect(entry.targetResourceType).toBe('pods')
    expect(entry.filterType).toBe('labelSelector')
    expect(entry.dataSource).toBe('getResource')
    expect(entry.selectorPath).toBe('direct')
  })

  test('cronjobs -> jobs via fieldSelector (direct)', () => {
    const entry = DRILLDOWN_MATRIX.cronjobs
    expect(entry.targetResourceType).toBe('jobs')
    expect(entry.filterType).toBe('fieldSelector')
    expect(entry.dataSource).toBe('direct')
    expect(entry.ownerKind).toBe('CronJob')
  })

  test('all entries have required fields', () => {
    for (const [key, entry] of Object.entries(DRILLDOWN_MATRIX)) {
      expect(entry.targetResourceType, `${key}.targetResourceType`).toBeTruthy()
      expect(entry.filterType, `${key}.filterType`).toBeTruthy()
      expect(entry.dataSource, `${key}.dataSource`).toBeTruthy()
      expect(['labelSelector', 'fieldSelector', 'namespace', 'none'], `${key}.filterType`).toContain(entry.filterType)
      expect(['direct', 'getResource'], `${key}.dataSource`).toContain(entry.dataSource)
    }
  })

  test('fieldSelector entries have either fieldPath or ownerKind (mutually exclusive)', () => {
    for (const [key, entry] of Object.entries(DRILLDOWN_MATRIX)) {
      if (entry.filterType === 'fieldSelector' && entry.dataSource === 'direct') {
        const hasFieldPath = Boolean(entry.fieldPath)
        const hasOwnerKind = Boolean(entry.ownerKind)
        expect(hasFieldPath || hasOwnerKind, `${key}: needs fieldPath or ownerKind`).toBe(true)
        expect(hasFieldPath && hasOwnerKind, `${key}: fieldPath and ownerKind are mutually exclusive`).toBe(false)
      }
    }
  })

  // Bare-drilldown invariants.
  describe('bare drilldown (filterType: none)', () => {
    test('none + direct entries carry no selector fields (no fieldPath, no ownerKind, no selectorPath)', () => {
      for (const [key, entry] of Object.entries(DRILLDOWN_MATRIX)) {
        if (entry.filterType === 'none') {
          expect(entry.dataSource, `${key}: none filter must use direct dataSource`).toBe('direct')
          expect(entry.fieldPath, `${key}: none filter must not carry fieldPath`).toBeUndefined()
          expect(entry.ownerKind, `${key}: none filter must not carry ownerKind`).toBeUndefined()
          expect(entry.selectorPath, `${key}: none filter must not carry selectorPath`).toBeUndefined()
        }
      }
    })

    test('deployments entry is the only bare-drilldown consumer today', () => {
      // Regression pin: if another entry migrates to 'none' the tracker pattern
      // must be audited for single-consumer assumption.
      const noneKeys = Object.entries(DRILLDOWN_MATRIX)
        .filter(([, v]) => v.filterType === 'none')
        .map(([k]) => k)
      expect(noneKeys).toEqual(['deployments'])
    })

    test('DS/STS/Job/RS/CronJob entries untouched by the bare-drilldown migration', () => {
      // Regression pin: any change to these shapes breaks existing drilldowns.
      expect(DRILLDOWN_MATRIX.daemonsets.filterType).toBe('fieldSelector')
      expect(DRILLDOWN_MATRIX.daemonsets.ownerKind).toBe('DaemonSet')
      expect(DRILLDOWN_MATRIX.statefulsets.filterType).toBe('fieldSelector')
      expect(DRILLDOWN_MATRIX.statefulsets.ownerKind).toBe('StatefulSet')
      expect(DRILLDOWN_MATRIX.jobs.filterType).toBe('fieldSelector')
      expect(DRILLDOWN_MATRIX.jobs.ownerKind).toBe('Job')
      expect(DRILLDOWN_MATRIX.replicasets.filterType).toBe('fieldSelector')
      expect(DRILLDOWN_MATRIX.replicasets.ownerKind).toBe('ReplicaSet')
      expect(DRILLDOWN_MATRIX.cronjobs.filterType).toBe('fieldSelector')
      expect(DRILLDOWN_MATRIX.cronjobs.ownerKind).toBe('CronJob')
    })
  })

  // Cluster-scoped source invariants.
  describe('cluster-scoped sources (clusterScoped flag)', () => {
    test('only nodes entry is flagged clusterScoped today', () => {
      // Regression pin: if a future cluster-scoped drilldown (PV, ClusterRole,
      // StorageClass, CRD) lands, this list MUST be updated alongside the
      // matrix edit AND the behavioural tests below MUST be extended to cover it.
      const clusterScopedKeys = Object.entries(DRILLDOWN_MATRIX)
        .filter(([, v]) => v.clusterScoped === true)
        .map(([k]) => k)
      expect(clusterScopedKeys).toEqual(['nodes'])
    })

    test('namespaced sources never set clusterScoped (must be undefined or false)', () => {
      for (const [key, entry] of Object.entries(DRILLDOWN_MATRIX)) {
        if (key === 'nodes') continue
        expect(entry.clusterScoped, `${key}: must not be clusterScoped`).not.toBe(true)
      }
    })
  })
})

// =============================================================================
// buildDrilldownCommonQuery (pure-function cluster-scoped guard)
// =============================================================================

/**
 * Test helper: build a minimal ResourceRow for buildDrilldownCommonQuery inputs.
 * Only `name` and `namespace` matter; the rest is filler.
 */
function makeRow(name: string, namespace = ''): ResourceRow {
  return {
    name,
    namespace,
    cells: [],
    raw: {} as never,
  } as unknown as ResourceRow
}

describe('buildDrilldownCommonQuery — cluster-scoped ns guard', () => {
  // Pin matrix entries used by these tests so the test acts as a contract on
  // shape, not just behaviour.
  const nodesConfig: DrilldownTarget = DRILLDOWN_MATRIX.nodes
  const deploymentsConfig: DrilldownTarget = DRILLDOWN_MATRIX.deployments

  describe('clusterScoped: true (Node → Pods)', () => {
    test('drops sidebar ns even when sidebarNs is non-empty', () => {
      const row = makeRow('n1') // Node row — empty namespace
      const q = buildDrilldownCommonQuery(
        { fieldSelector: 'spec.nodeName=n1' },
        row,
        nodesConfig,
        'foo', // sidebar selector set
      )
      expect(q.ns).toBeUndefined()
      expect(q.fieldSelector).toBe('spec.nodeName=n1')
      expect(q.labelSelector).toBeUndefined()
    })

    test('drops sidebar ns even when sidebarNs is null (All Namespaces)', () => {
      const row = makeRow('n1')
      const q = buildDrilldownCommonQuery(
        { fieldSelector: 'spec.nodeName=n1' },
        row,
        nodesConfig,
        null,
      )
      expect(q.ns).toBeUndefined()
      expect(q.fieldSelector).toBe('spec.nodeName=n1')
    })

    test('ignores row.namespace even if a Node row mistakenly carried one', () => {
      // Defensive: even if the source row had a namespace field set, the
      // cluster-scoped flag must short-circuit before the row.namespace branch.
      const row = makeRow('n1', 'should-be-ignored')
      const q = buildDrilldownCommonQuery({}, row, nodesConfig, 'foo')
      expect(q.ns).toBeUndefined()
    })
  })

  describe('clusterScoped !== true (namespaced sources — regression guard)', () => {
    test('sidebarNs set → query.ns = sidebarNs (Deployment in foo)', () => {
      const row = makeRow('d1', 'foo')
      const q = buildDrilldownCommonQuery({}, row, deploymentsConfig, 'foo')
      expect(q.ns).toBe('foo')
      // Bare drilldown: no fieldSelector at this stage.
      expect(q.fieldSelector).toBeUndefined()
      expect(q.labelSelector).toBeUndefined()
    })

    test('sidebarNs null (All Namespaces) + row.namespace set → query.ns = row.namespace', () => {
      const row = makeRow('d1', 'foo')
      const q = buildDrilldownCommonQuery({}, row, deploymentsConfig, null)
      expect(q.ns).toBe('foo')
    })

    test('sidebarNs null + row.namespace empty → query.ns undefined', () => {
      const row = makeRow('d1', '')
      const q = buildDrilldownCommonQuery({}, row, deploymentsConfig, null)
      expect(q.ns).toBeUndefined()
    })

    test('sidebarNs takes precedence over row.namespace when both set', () => {
      const row = makeRow('d1', 'row-ns')
      const q = buildDrilldownCommonQuery({}, row, deploymentsConfig, 'sidebar-ns')
      expect(q.ns).toBe('sidebar-ns')
    })

    test('clusterScoped: false explicit (not just undefined) → still namespaced behaviour', () => {
      const explicitFalseConfig: DrilldownTarget = {
        ...deploymentsConfig,
        clusterScoped: false,
      }
      const row = makeRow('d1', 'foo')
      const q = buildDrilldownCommonQuery({}, row, explicitFalseConfig, 'foo')
      expect(q.ns).toBe('foo')
    })
  })

  describe('filter passthrough (orthogonal to clusterScoped)', () => {
    test('labelSelector copied through verbatim', () => {
      const row = makeRow('svc1', 'foo')
      const q = buildDrilldownCommonQuery(
        { labelSelector: 'app=nginx,tier=web' },
        row,
        DRILLDOWN_MATRIX.services,
        'foo',
      )
      expect(q.labelSelector).toBe('app=nginx,tier=web')
      expect(q.fieldSelector).toBeUndefined()
    })

    test('fieldSelector copied through verbatim for cluster-scoped Node case', () => {
      const row = makeRow('n1')
      const q = buildDrilldownCommonQuery(
        { fieldSelector: 'spec.nodeName=n1' },
        row,
        nodesConfig,
        'foo',
      )
      expect(q.fieldSelector).toBe('spec.nodeName=n1')
    })

    test('empty filters object → only ns may be set', () => {
      const row = makeRow('d1', 'foo')
      const q = buildDrilldownCommonQuery({}, row, deploymentsConfig, 'foo')
      expect(Object.keys(q)).toEqual(['ns'])
    })
  })
})

// =============================================================================
// buildOwnerRefFieldSelector
// =============================================================================

describe('buildOwnerRefFieldSelector', () => {
  test('renders two-key selector with name and kind', () => {
    expect(buildOwnerRefFieldSelector('redis-master', 'StatefulSet'))
      .toBe('metadata.ownerReferences[].name=redis-master,metadata.ownerReferences[].kind=StatefulSet')
  })

  test('renders for each supported kind (shape parity)', () => {
    const cases: Array<{ name: string; kind: string; expected: string }> = [
      { name: 'web', kind: 'StatefulSet', expected: 'metadata.ownerReferences[].name=web,metadata.ownerReferences[].kind=StatefulSet' },
      { name: 'node-exporter', kind: 'DaemonSet', expected: 'metadata.ownerReferences[].name=node-exporter,metadata.ownerReferences[].kind=DaemonSet' },
      { name: 'migration-42', kind: 'Job', expected: 'metadata.ownerReferences[].name=migration-42,metadata.ownerReferences[].kind=Job' },
      { name: 'nginx-abc123', kind: 'ReplicaSet', expected: 'metadata.ownerReferences[].name=nginx-abc123,metadata.ownerReferences[].kind=ReplicaSet' },
    ]
    for (const { name, kind, expected } of cases) {
      expect(buildOwnerRefFieldSelector(name, kind)).toBe(expected)
    }
  })

  test('handles K8s-legal name characters (dots, hyphens, digits)', () => {
    // K8s DNS-1123 subdomain: lowercase alphanumerics, '-', '.'
    expect(buildOwnerRefFieldSelector('my.app-v2.0', 'StatefulSet'))
      .toBe('metadata.ownerReferences[].name=my.app-v2.0,metadata.ownerReferences[].kind=StatefulSet')
  })

  // Array overload
  describe('array overload', () => {
    test('array of names → name in (sorted,csv) + kind', () => {
      // Unsorted input → alpha-sorted output.
      expect(buildOwnerRefFieldSelector(['rs-z', 'rs-a', 'rs-m'], 'ReplicaSet')).toBe(
        'metadata.ownerReferences[].name in (rs-a,rs-m,rs-z),metadata.ownerReferences[].kind=ReplicaSet',
      )
    })

    test('empty array → kind-only selector (no .name clause)', () => {
      expect(buildOwnerRefFieldSelector([], 'ReplicaSet')).toBe(
        'metadata.ownerReferences[].kind=ReplicaSet',
      )
    })

    test('single-element array uses in (v) form (does NOT collapse to name=v)', () => {
      expect(buildOwnerRefFieldSelector(['rs1'], 'ReplicaSet')).toBe(
        'metadata.ownerReferences[].name in (rs1),metadata.ownerReferences[].kind=ReplicaSet',
      )
    })

    test('K8s-legal dots/hyphens in array values round-trip verbatim', () => {
      expect(buildOwnerRefFieldSelector(['web-rs.1', 'web-rs.2'], 'ReplicaSet')).toBe(
        'metadata.ownerReferences[].name in (web-rs.1,web-rs.2),metadata.ownerReferences[].kind=ReplicaSet',
      )
    })

    test('single-value overload still compiles to k=v form (back-compat)', () => {
      // Explicit string argument — TS overload resolution picks the string overload.
      expect(buildOwnerRefFieldSelector('redis', 'StatefulSet')).toBe(
        'metadata.ownerReferences[].name=redis,metadata.ownerReferences[].kind=StatefulSet',
      )
    })
  })
})

// =============================================================================
// clearDrilldownNavigation
// =============================================================================

describe('clearDrilldownNavigation', () => {
  test('calls router.back() when history.state.back is set', () => {
    const router = { back: vi.fn(), replace: vi.fn() }
    const route = {
      query: { drilldownFrom: 'deployments/nginx', labelSelector: 'app=nginx', ns: 'default' },
      path: '/c/cluster1/pods',
    }

    // Mock window.history.state
    Object.defineProperty(window, 'history', {
      value: { state: { back: '/previous-path' } },
      writable: true,
    })

    clearDrilldownNavigation(router as never, route as never)

    expect(router.back).toHaveBeenCalledOnce()
    expect(router.replace).not.toHaveBeenCalled()
  })

  test('calls router.replace() without drilldown params when no history', () => {
    const router = { back: vi.fn(), replace: vi.fn() }
    const route = {
      query: {
        drilldownFrom: 'deployments/nginx',
        labelSelector: 'app=nginx',
        fieldSelector: 'spec.nodeName=node-1',
        ns: 'default',
      },
      path: '/c/cluster1/pods',
    }

    Object.defineProperty(window, 'history', {
      value: { state: { back: null } },
      writable: true,
    })

    clearDrilldownNavigation(router as never, route as never)

    expect(router.back).not.toHaveBeenCalled()
    expect(router.replace).toHaveBeenCalledOnce()

    const replaceCall = (router.replace as ReturnType<typeof vi.fn>).mock.calls[0][0]
    expect(replaceCall.path).toBe('/c/cluster1/pods')
    // drilldown params removed
    expect(replaceCall.query.drilldownFrom).toBeUndefined()
    expect(replaceCall.query.labelSelector).toBeUndefined()
    expect(replaceCall.query.fieldSelector).toBeUndefined()
    // non-drilldown params preserved
    expect(replaceCall.query.ns).toBe('default')
  })

  test('does nothing when drilldownFrom is not in query', () => {
    const router = { back: vi.fn(), replace: vi.fn() }
    const route = {
      query: { ns: 'default' },
      path: '/c/cluster1/pods',
    }

    clearDrilldownNavigation(router as never, route as never)

    expect(router.back).not.toHaveBeenCalled()
    expect(router.replace).not.toHaveBeenCalled()
  })

  test('calls router.replace() when history.state is null', () => {
    const router = { back: vi.fn(), replace: vi.fn() }
    const route = {
      query: { drilldownFrom: 'nodes/node-1' },
      path: '/c/cluster1/pods',
    }

    Object.defineProperty(window, 'history', {
      value: { state: null },
      writable: true,
    })

    clearDrilldownNavigation(router as never, route as never)

    expect(router.replace).toHaveBeenCalledOnce()
  })

  test('preserves non-drilldown query params when replacing', () => {
    const router = { back: vi.fn(), replace: vi.fn() }
    const route = {
      query: {
        drilldownFrom: 'cronjobs/my-cron',
        fieldSelector: 'metadata.ownerReferences[].name=my-cron,metadata.ownerReferences[].kind=CronJob',
        ns: 'production',
        someOtherParam: 'value',
      },
      path: '/c/cluster1/batch.jobs',
    }

    Object.defineProperty(window, 'history', {
      value: { state: null },
      writable: true,
    })

    clearDrilldownNavigation(router as never, route as never)

    const replaceCall = (router.replace as ReturnType<typeof vi.fn>).mock.calls[0][0]
    expect(replaceCall.query.ns).toBe('production')
    expect(replaceCall.query.someOtherParam).toBe('value')
    expect(replaceCall.query.drilldownFrom).toBeUndefined()
    expect(replaceCall.query.fieldSelector).toBeUndefined()
  })
})

// =============================================================================
// dismissDrilldown
// =============================================================================

describe('dismissDrilldown', () => {
  test('removes only drilldownFrom, keeps labelSelector and fieldSelector', () => {
    const router = { replace: vi.fn(), back: vi.fn() }
    const route = {
      path: '/c/cluster1/pods',
      query: {
        ns: 'default',
        drilldownFrom: 'deployments/nginx',
        labelSelector: 'app=nginx',
        fieldSelector: 'spec.nodeName=node-1',
      },
    }

    dismissDrilldown(router as never, route as never)

    expect(router.replace).toHaveBeenCalledWith({
      path: '/c/cluster1/pods',
      query: {
        ns: 'default',
        labelSelector: 'app=nginx',
        fieldSelector: 'spec.nodeName=node-1',
      },
    })
    expect(router.back).not.toHaveBeenCalled()
  })

  test('does nothing when drilldownFrom is not in query', () => {
    const router = { replace: vi.fn() }
    const route = { path: '/c/cluster1/pods', query: { ns: 'default' } }

    dismissDrilldown(router as never, route as never)

    expect(router.replace).not.toHaveBeenCalled()
  })

  test('preserves filter and other query params', () => {
    const router = { replace: vi.fn() }
    const route = {
      path: '/c/cluster1/pods',
      query: {
        ns: 'default',
        filter: 'nginx',
        drilldownFrom: 'deployments/nginx',
        labelSelector: 'app=nginx',
      },
    }

    dismissDrilldown(router as never, route as never)

    expect(router.replace).toHaveBeenCalledWith({
      path: '/c/cluster1/pods',
      query: { ns: 'default', filter: 'nginx', labelSelector: 'app=nginx' },
    })
  })
})

// =============================================================================
// isDeploymentToPodsDrilldown
// =============================================================================

// Discovery/notifications/scoutClient don't matter for predicate-only tests.
// Partial mock of scoutClient — preserve `isWailsMode` etc. consumed elsewhere.
vi.mock('@/services/scoutClient', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/services/scoutClient')>()
  return {
    ...actual,
    useScoutClient: () => ({ getResource: vi.fn(), watchResources: vi.fn() }),
  }
})
vi.mock('@/composables/useNotifications', () => ({
  useNotifications: () => ({ error: vi.fn(), info: vi.fn(), success: vi.fn(), warning: vi.fn() }),
}))

interface PredicateHarness {
  predicate: boolean | null
  push: (path: string, query?: Record<string, string>) => Promise<void>
}

async function makePredicateHarness(
  initialPath: string,
  initialQuery: Record<string, string> = {},
): Promise<PredicateHarness> {
  setActivePinia(createPinia())

  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      {
        path: '/c/:cluster/pods',
        name: 'pods',
        component: { template: '<div />' },
        meta: { resourceType: 'pods' },
      },
      {
        path: '/c/:cluster/services',
        name: 'services',
        component: { template: '<div />' },
        meta: { resourceType: 'services' },
      },
      {
        path: '/c/:cluster/apps.deployments',
        name: 'deployments',
        component: { template: '<div />' },
        meta: { resourceType: 'apps.deployments' },
      },
    ],
  })

  const state: PredicateHarness = {
    predicate: null,
    push: async (path, query = {}) => {
      await router.push({ path, query })
      await nextTick()
    },
  }

  const TestComponent = defineComponent({
    setup() {
      const d = useDrilldown()
      return { isD: d.isDeploymentToPodsDrilldown }
    },
    template: '<span>{{ isD }}</span>',
  })

  await router.push({ path: initialPath, query: initialQuery })
  await router.isReady()

  const wrapper = mount(TestComponent, { global: { plugins: [router] } })

  // Wrap predicate as a getter that reads current wrapper state.
  Object.defineProperty(state, 'predicate', {
    get() {
      return (wrapper.vm as unknown as { isD: boolean }).isD
    },
  })

  return state
}

describe('isDeploymentToPodsDrilldown', () => {
  test('true on /pods?drilldownFrom=deployments/x', async () => {
    const h = await makePredicateHarness('/c/c1/pods', {
      drilldownFrom: 'deployments/nginx',
    })
    expect(h.predicate).toBe(true)
  })

  test('false on /pods without drilldownFrom', async () => {
    const h = await makePredicateHarness('/c/c1/pods')
    expect(h.predicate).toBe(false)
  })

  test('false on /services?drilldownFrom=deployments/x (wrong target)', async () => {
    const h = await makePredicateHarness('/c/c1/services', {
      drilldownFrom: 'deployments/nginx',
    })
    expect(h.predicate).toBe(false)
  })

  test('false on /pods?drilldownFrom=statefulsets/x (wrong source)', async () => {
    const h = await makePredicateHarness('/c/c1/pods', {
      drilldownFrom: 'statefulsets/redis',
    })
    expect(h.predicate).toBe(false)
  })

  test('flips reactively when route.query.drilldownFrom changes', async () => {
    const h = await makePredicateHarness('/c/c1/pods')
    expect(h.predicate).toBe(false)

    await h.push('/c/c1/pods', { drilldownFrom: 'deployments/web' })
    expect(h.predicate).toBe(true)

    await h.push('/c/c1/pods', { drilldownFrom: 'daemonsets/node-exporter' })
    expect(h.predicate).toBe(false)
  })
})
