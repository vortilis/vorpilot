/**
 * useNamespaceAllResources.test.ts — Unit tests for the per-Kind fan-out composable.
 *
 * Covers (24 cases):
 *  1. Discovery not ready → no fan-out
 *  2. Discovery becomes ready → triggers initial fetch
 *  3. Filter excludes non-namespaced kinds
 *  4. Filter excludes Kinds without `list` verb
 *  5. Exclusion list excludes pods, resourcequotas, limitranges
 *  6. Sort order: kind asc, group tie-breaker
 *  7. Empty kinds hidden from `groups`
 *  8. 403 (ConnectError + PermissionDenied) hides kind
 *  9. 403 (string-matched "Forbidden") hides kind
 * 10. Non-403 error keeps block + sets error string
 * 11. refreshKind(key) re-fetches one kind only
 * 12. refresh() re-fetches all kinds
 * 13. Generation guard: stale fetch from gen N cannot mutate state after gen N+1
 * 14. Scope stop (unmount) clears state and prevents stale-fetch mutation
 * 15. Adapter without listResources → block.error set
 * 16. Route-param change re-fans-out
 * 17. Refresh preserves prior items (reconcile, no skeleton flicker)
 * 18. Successful refetch un-hides a previously 403 Kind
 * 19a. Namespace change drops prior items (no cross-namespace leak)
 * 19b. Cluster change drops prior items (no cross-cluster leak)
 * 20. Discovery delta does NOT auto-trigger; user must call refresh() manually
 * 21. refreshKind no-ops when discovery is not ready
 * 22. Mid-session discovery dropout does not wipe blocks; in-flight applies; refresh() no-ops; reconnect re-fans-out
 * 23. Filter excludes subresources (name contains "/")
 *
 * Strategy: use REAL Vue (no `vi.mock('vue')`) so watchEffect + lifecycle hooks
 * work as documented. Each composable invocation runs inside an `effectScope`
 * that is torn down in `afterEach`. `onUnmounted` callbacks registered inside
 * the scope ARE invoked on `scope.stop()` (verified by Vue 3.5 behavior).
 * The discoveryStore mock uses ref-backed getters so flipping `isReadyRef.value`
 * triggers the watchEffect re-run; clusterId/namespace are passed as `ref()`.
 */
import { describe, test, expect, vi, beforeEach, afterEach } from 'vitest'
import { ref, nextTick, effectScope, type EffectScope, type Ref } from 'vue'
import { ConnectError, Code } from '@connectrpc/connect'
import { flushPromises } from '@vue/test-utils'
import type { ApiResource } from '@/services/adapters/types'

// ============================================================
// Discovery store mock (ref-backed getters for reactivity)
// ============================================================

const isReadyRef = ref(false)
const resourceListRef = ref<ApiResource[]>([])

vi.mock('@/stores/discoveryStore', () => ({
  useDiscoveryStore: () => ({
    get isReady() { return isReadyRef.value },
    get resourceList() { return resourceListRef.value },
  }),
  buildResourceKey: (g: string, n: string) => g ? `${g}.${n}` : n,
}))

// ============================================================
// Scout client mock
// ============================================================

let mockListResources: ((req: unknown) => Promise<{ items: Record<string, unknown>[] }>) | undefined

vi.mock('@/services/scoutClient', () => ({
  useScoutClient: () => ({
    get listResources() { return mockListResources },
  }),
}))

// ============================================================
// Import SUT after mocks
// ============================================================

import {
  useNamespaceAllResources as useNamespaceAllResourcesRaw,
  type UseNamespaceAllResourcesOptions,
  type UseNamespaceAllResourcesReturn,
} from '@/composables/useNamespaceAllResources'

// ============================================================
// Helpers
// ============================================================

/**
 * Wrap composable invocation in an effectScope so each test's watchEffect
 * (and onUnmounted hook, which fires on scope.stop()) can be torn down in
 * afterEach.
 */
const activeScopes: EffectScope[] = []
function useNamespaceAllResources(
  opts: UseNamespaceAllResourcesOptions,
): UseNamespaceAllResourcesReturn {
  const scope = effectScope()
  activeScopes.push(scope)
  // scope.run is non-null here because we just created the scope.
  return scope.run(() => useNamespaceAllResourcesRaw(opts))!
}

function makeKind(overrides: Partial<ApiResource>): ApiResource {
  return {
    group: '',
    version: 'v1',
    kind: 'Service',
    name: 'services',
    namespaced: true,
    verbs: ['list', 'get'],
    ...overrides,
  }
}

function defer<T>(): { promise: Promise<T>; resolve: (v: T) => void; reject: (r: unknown) => void } {
  let resolve!: (v: T) => void
  let reject!: (r: unknown) => void
  const promise = new Promise<T>((res, rej) => { resolve = res; reject = rej })
  return { promise, resolve, reject }
}

function emptyResponse(): { items: Record<string, unknown>[] } {
  return { items: [] }
}

// ============================================================
// Tests
// ============================================================

describe('useNamespaceAllResources', () => {
  beforeEach(() => {
    isReadyRef.value = false
    resourceListRef.value = []
    mockListResources = undefined
  })

  afterEach(() => {
    for (const s of activeScopes) s.stop()
    activeScopes.length = 0
  })

  test('1. discovery not ready → no fan-out', async () => {
    const calls: unknown[] = []
    mockListResources = vi.fn(async (req) => { calls.push(req); return emptyResponse() })
    resourceListRef.value = [makeKind({})]

    useNamespaceAllResources({ clusterId: 'c1', namespace: 'ns1' })
    await nextTick()
    await flushPromises()

    expect(calls.length).toBe(0)
  })

  test('2. discovery becomes ready → triggers initial fetch', async () => {
    const calls: { resourceType: string }[] = []
    mockListResources = vi.fn(async (req) => {
      calls.push(req as { resourceType: string })
      return emptyResponse()
    })
    resourceListRef.value = [
      makeKind({ kind: 'Service', name: 'services' }),
      makeKind({ kind: 'ConfigMap', name: 'configmaps' }),
    ]

    useNamespaceAllResources({ clusterId: 'c1', namespace: 'ns1' })
    isReadyRef.value = true
    await nextTick()
    await flushPromises()

    expect(calls.length).toBe(2)
    const types = calls.map(c => c.resourceType).sort()
    expect(types).toEqual(['configmaps', 'services'])
  })

  test('3. filter excludes non-namespaced kinds', async () => {
    const calls: { resourceType: string }[] = []
    mockListResources = vi.fn(async (req) => {
      calls.push(req as { resourceType: string })
      return emptyResponse()
    })
    resourceListRef.value = [
      makeKind({ kind: 'Service', name: 'services', namespaced: true }),
      makeKind({ kind: 'ConfigMap', name: 'configmaps', namespaced: true }),
      makeKind({ kind: 'Node', name: 'nodes', namespaced: false }),
      makeKind({ kind: 'Namespace', name: 'namespaces', namespaced: false }),
    ]

    useNamespaceAllResources({ clusterId: 'c1', namespace: 'ns1' })
    isReadyRef.value = true
    await nextTick()
    await flushPromises()

    expect(calls.length).toBe(2)
  })

  test('4. filter excludes Kinds without `list` verb', async () => {
    const calls: { resourceType: string }[] = []
    mockListResources = vi.fn(async (req) => {
      calls.push(req as { resourceType: string })
      return emptyResponse()
    })
    resourceListRef.value = [
      makeKind({ kind: 'Service', name: 'services', verbs: ['list', 'get'] }),
      makeKind({ kind: 'TokenReview', name: 'tokenreviews', verbs: ['create'] }),
    ]

    useNamespaceAllResources({ clusterId: 'c1', namespace: 'ns1' })
    isReadyRef.value = true
    await nextTick()
    await flushPromises()

    expect(calls.length).toBe(1)
    expect(calls[0].resourceType).toBe('services')
  })

  test('5. exclusion list excludes pods, resourcequotas, limitranges', async () => {
    const calls: { resourceType: string }[] = []
    mockListResources = vi.fn(async (req) => {
      calls.push(req as { resourceType: string })
      return emptyResponse()
    })
    resourceListRef.value = [
      makeKind({ kind: 'Pod', name: 'pods' }),
      makeKind({ kind: 'ResourceQuota', name: 'resourcequotas' }),
      makeKind({ kind: 'LimitRange', name: 'limitranges' }),
    ]

    useNamespaceAllResources({ clusterId: 'c1', namespace: 'ns1' })
    isReadyRef.value = true
    await nextTick()
    await flushPromises()

    expect(calls.length).toBe(0)
  })

  test('6. sort order: kind asc, group tie-breaker', async () => {
    // Use a deferred so all blocks remain in loading state — empty-resolved
    // blocks would be filtered out by the `groups` computed before we could
    // inspect sort order.
    type Resp = { items: Record<string, unknown>[] }
    const deferreds: ReturnType<typeof defer<Resp>>[] = []
    mockListResources = vi.fn(() => {
      const d = defer<Resp>()
      deferreds.push(d)
      return d.promise
    })
    resourceListRef.value = [
      makeKind({ kind: 'Service', name: 'services', group: '' }),
      makeKind({ kind: 'Ingress', name: 'ingresses', group: 'extensions' }),
      makeKind({ kind: 'Ingress', name: 'ingresses', group: 'networking.k8s.io' }),
    ]

    const { groups } = useNamespaceAllResources({ clusterId: 'c1', namespace: 'ns1' })
    isReadyRef.value = true
    await nextTick()

    // All three kinds are loading initially → all visible in groups order.
    expect(groups.value.map(g => `${g.kind}|${g.group}`)).toEqual([
      'Ingress|extensions',
      'Ingress|networking.k8s.io',
      'Service|',
    ])
    // Resolve pending so test cleanup doesn't leak an unresolved promise.
    for (const d of deferreds) d.resolve({ items: [] })
  })

  test('7. empty kinds hidden from groups', async () => {
    mockListResources = vi.fn(async () => emptyResponse())
    resourceListRef.value = [makeKind({ kind: 'Service', name: 'services' })]

    const { groups } = useNamespaceAllResources({ clusterId: 'c1', namespace: 'ns1' })
    isReadyRef.value = true
    await nextTick()
    await flushPromises()

    expect(groups.value).toEqual([])
  })

  test('8. 403 ConnectError + PermissionDenied hides kind permanently', async () => {
    mockListResources = vi.fn(async () => {
      throw new ConnectError('forbidden', Code.PermissionDenied)
    })
    resourceListRef.value = [makeKind({ kind: 'Secret', name: 'secrets' })]

    const { groups } = useNamespaceAllResources({ clusterId: 'c1', namespace: 'ns1' })
    isReadyRef.value = true
    await nextTick()
    await flushPromises()

    expect(groups.value).toEqual([])
  })

  test('9. 403 string-matched "Forbidden" hides kind', async () => {
    mockListResources = vi.fn(async () => {
      throw new Error('Operation forbidden by RBAC')
    })
    resourceListRef.value = [makeKind({ kind: 'Secret', name: 'secrets' })]

    const { groups } = useNamespaceAllResources({ clusterId: 'c1', namespace: 'ns1' })
    isReadyRef.value = true
    await nextTick()
    await flushPromises()

    expect(groups.value).toEqual([])
  })

  test('10. non-403 error keeps block + sets error string', async () => {
    mockListResources = vi.fn(async () => {
      throw new Error('connection refused')
    })
    resourceListRef.value = [makeKind({ kind: 'Service', name: 'services' })]

    const { groups } = useNamespaceAllResources({ clusterId: 'c1', namespace: 'ns1' })
    isReadyRef.value = true
    await nextTick()
    await flushPromises()

    expect(groups.value).toHaveLength(1)
    expect(groups.value[0].error).toBe('connection refused')
    expect(groups.value[0].loading).toBe(false)
    expect(groups.value[0].items).toEqual([])
  })

  test('11. refreshKind(key) re-fetches one kind only', async () => {
    const calls: { resourceType: string }[] = []
    mockListResources = vi.fn(async (req) => {
      calls.push(req as { resourceType: string })
      return { items: [{ metadata: { name: 'a' } }] }
    })
    resourceListRef.value = [
      makeKind({ kind: 'Service', name: 'services' }),
      makeKind({ kind: 'ConfigMap', name: 'configmaps' }),
    ]

    const { refreshKind } = useNamespaceAllResources({ clusterId: 'c1', namespace: 'ns1' })
    isReadyRef.value = true
    await nextTick()
    await flushPromises()

    expect(calls.length).toBe(2)
    await refreshKind('services')
    await flushPromises()
    expect(calls.length).toBe(3)
    expect(calls[2].resourceType).toBe('services')
  })

  test('12. refresh() re-fetches all kinds', async () => {
    const calls: { resourceType: string }[] = []
    mockListResources = vi.fn(async (req) => {
      calls.push(req as { resourceType: string })
      return emptyResponse()
    })
    resourceListRef.value = [
      makeKind({ kind: 'Service', name: 'services' }),
      makeKind({ kind: 'ConfigMap', name: 'configmaps' }),
    ]

    const { refresh } = useNamespaceAllResources({ clusterId: 'c1', namespace: 'ns1' })
    isReadyRef.value = true
    await nextTick()
    await flushPromises()

    expect(calls.length).toBe(2)
    await refresh()
    await flushPromises()
    expect(calls.length).toBe(4)
  })

  test('13. generation guard: stale fetch from gen N cannot mutate state after gen N+1', async () => {
    type Resp = { items: Record<string, unknown>[] }
    const deferreds: ReturnType<typeof defer<Resp>>[] = []
    mockListResources = vi.fn(() => {
      const d = defer<Resp>()
      deferreds.push(d)
      return d.promise
    })
    resourceListRef.value = [makeKind({ kind: 'Service', name: 'services' })]

    const { groups, refresh } = useNamespaceAllResources({ clusterId: 'c1', namespace: 'ns1' })
    isReadyRef.value = true
    await nextTick()
    // First fetch from initial gen is in flight (deferreds[0]).
    expect(deferreds.length).toBe(1)

    // Trigger a second refresh BEFORE the first resolves → generation advances.
    const refreshPromise = refresh()
    await nextTick()
    expect(deferreds.length).toBe(2)

    // Resolve the STALE first fetch with bogus data.
    deferreds[0].resolve({ items: [{ metadata: { name: 'STALE' } }] })
    // Resolve the FRESH second fetch.
    deferreds[1].resolve({ items: [{ metadata: { name: 'fresh' } }] })
    await refreshPromise
    await flushPromises()

    expect(groups.value).toHaveLength(1)
    expect(groups.value[0].items.map(i => i.name)).toEqual(['fresh'])
  })

  test('14. scope stop (unmount) clears state and prevents stale-fetch mutation', async () => {
    type Resp = { items: Record<string, unknown>[] }
    const d = defer<Resp>()
    mockListResources = vi.fn(() => d.promise)
    resourceListRef.value = [makeKind({ kind: 'Service', name: 'services' })]

    const scope = effectScope()
    activeScopes.push(scope)
    const ret = scope.run(() => useNamespaceAllResourcesRaw({ clusterId: 'c1', namespace: 'ns1' }))!
    isReadyRef.value = true
    await nextTick()

    // Stop scope BEFORE the fetch resolves (triggers onUnmounted).
    scope.stop()
    expect(ret.groups.value).toEqual([])

    // Resolve after stop with data — must NOT mutate exposed groups.
    d.resolve({ items: [{ metadata: { name: 'late' } }] })
    await flushPromises()

    expect(ret.groups.value).toEqual([])
  })

  test('15. adapter without listResources → block.error set', async () => {
    mockListResources = undefined
    resourceListRef.value = [makeKind({ kind: 'Service', name: 'services' })]

    const { groups } = useNamespaceAllResources({ clusterId: 'c1', namespace: 'ns1' })
    isReadyRef.value = true
    await nextTick()
    await flushPromises()

    expect(groups.value).toHaveLength(1)
    expect(groups.value[0].error).toBe('listResources not available on current adapter')
    expect(groups.value[0].loading).toBe(false)
  })

  test('16. route-param change re-fans-out', async () => {
    const calls: { clusterId: string; namespace: string; resourceType: string }[] = []
    mockListResources = vi.fn(async (req) => {
      calls.push(req as { clusterId: string; namespace: string; resourceType: string })
      return emptyResponse()
    })
    resourceListRef.value = [makeKind({ kind: 'Service', name: 'services' })]

    const clusterRef: Ref<string> = ref('cluster-1')
    const nsRef: Ref<string> = ref('default')
    useNamespaceAllResources({ clusterId: clusterRef, namespace: nsRef })
    isReadyRef.value = true
    await nextTick()
    await flushPromises()

    expect(calls.length).toBe(1)
    expect(calls[0].clusterId).toBe('cluster-1')

    clusterRef.value = 'cluster-2'
    await nextTick()
    await flushPromises()

    expect(calls.length).toBe(2)
    expect(calls[1].clusterId).toBe('cluster-2')
  })

  test('17. refresh preserves prior items (reconcile, no skeleton flicker)', async () => {
    type Resp = { items: Record<string, unknown>[] }
    const deferreds: ReturnType<typeof defer<Resp>>[] = []
    mockListResources = vi.fn(() => {
      const d = defer<Resp>()
      deferreds.push(d)
      return d.promise
    })
    resourceListRef.value = [makeKind({ kind: 'Service', name: 'services' })]

    const { groups, refresh } = useNamespaceAllResources({ clusterId: 'c1', namespace: 'ns1' })
    isReadyRef.value = true
    await nextTick()
    deferreds[0].resolve({ items: [{ metadata: { name: 'a' } }] })
    await flushPromises()

    expect(groups.value[0].items.map(i => i.name)).toEqual(['a'])

    // Begin a refresh; before it resolves the prior items must remain visible.
    const refreshPromise = refresh()
    await nextTick()
    expect(groups.value[0].items.map(i => i.name)).toEqual(['a'])
    expect(groups.value[0].loading).toBe(true)

    deferreds[1].resolve({ items: [{ metadata: { name: 'b' } }] })
    await refreshPromise
    await flushPromises()

    expect(groups.value[0].items.map(i => i.name)).toEqual(['b'])
    expect(groups.value[0].loading).toBe(false)
  })

  test('18. successful refetch un-hides a previously 403 Kind', async () => {
    let firstCall = true
    mockListResources = vi.fn(async () => {
      if (firstCall) {
        firstCall = false
        throw new ConnectError('forbidden', Code.PermissionDenied)
      }
      return { items: [{ metadata: { name: 'a' } }] }
    })
    resourceListRef.value = [makeKind({ kind: 'Secret', name: 'secrets' })]

    const { groups, refreshKind } = useNamespaceAllResources({ clusterId: 'c1', namespace: 'ns1' })
    isReadyRef.value = true
    await nextTick()
    await flushPromises()

    expect(groups.value).toEqual([])

    await refreshKind('secrets')
    await flushPromises()

    expect(groups.value).toHaveLength(1)
    expect(groups.value[0].items.map(i => i.name)).toEqual(['a'])
  })

  test('19a. namespace change drops prior items (no cross-namespace leak)', async () => {
    type Resp = { items: Record<string, unknown>[] }
    const deferreds: ReturnType<typeof defer<Resp>>[] = []
    mockListResources = vi.fn(() => {
      const d = defer<Resp>()
      deferreds.push(d)
      return d.promise
    })
    resourceListRef.value = [makeKind({ kind: 'Service', name: 'services' })]

    const nsRef = ref('foo')
    const { groups } = useNamespaceAllResources({ clusterId: 'c1', namespace: nsRef })
    isReadyRef.value = true
    await nextTick()
    deferreds[0].resolve({ items: [{ metadata: { name: 'svc-foo' } }] })
    await flushPromises()
    expect(groups.value[0].items.map(i => i.name)).toEqual(['svc-foo'])

    nsRef.value = 'bar'
    await nextTick()

    // Before the new fetch resolves: kind block should NOT show svc-foo.
    const beforeResolve = groups.value
    if (beforeResolve.length > 0) {
      expect(beforeResolve[0].items.map(i => i.name)).not.toContain('svc-foo')
    }

    deferreds[1].resolve({ items: [{ metadata: { name: 'svc-bar' } }] })
    await flushPromises()
    expect(groups.value[0].items.map(i => i.name)).toEqual(['svc-bar'])
  })

  test('19b. cluster change drops prior items (no cross-cluster leak)', async () => {
    type Resp = { items: Record<string, unknown>[] }
    const deferreds: ReturnType<typeof defer<Resp>>[] = []
    mockListResources = vi.fn(() => {
      const d = defer<Resp>()
      deferreds.push(d)
      return d.promise
    })
    resourceListRef.value = [makeKind({ kind: 'Service', name: 'services' })]

    const clusterRef = ref('cluster-1')
    const { groups } = useNamespaceAllResources({ clusterId: clusterRef, namespace: 'ns1' })
    isReadyRef.value = true
    await nextTick()
    deferreds[0].resolve({ items: [{ metadata: { name: 'svc-c1' } }] })
    await flushPromises()
    expect(groups.value[0].items.map(i => i.name)).toEqual(['svc-c1'])

    clusterRef.value = 'cluster-2'
    await nextTick()

    const beforeResolve = groups.value
    if (beforeResolve.length > 0) {
      expect(beforeResolve[0].items.map(i => i.name)).not.toContain('svc-c1')
    }

    deferreds[1].resolve({ items: [{ metadata: { name: 'svc-c2' } }] })
    await flushPromises()
    expect(groups.value[0].items.map(i => i.name)).toEqual(['svc-c2'])
  })

  test('20. discovery delta does NOT auto-trigger; manual refresh() picks up new kinds', async () => {
    const calls: { resourceType: string }[] = []
    mockListResources = vi.fn(async (req) => {
      calls.push(req as { resourceType: string })
      return emptyResponse()
    })
    resourceListRef.value = [
      makeKind({ kind: 'Service', name: 'services' }),
      makeKind({ kind: 'ConfigMap', name: 'configmaps' }),
    ]

    const { refresh } = useNamespaceAllResources({ clusterId: 'c1', namespace: 'ns1' })
    isReadyRef.value = true
    await nextTick()
    await flushPromises()
    expect(calls.length).toBe(2)

    // Simulate discovery store snapshot event — internal Map rebuild. resourceList
    // identity changes but we do NOT track it; no auto re-fan-out should fire.
    resourceListRef.value = [
      ...resourceListRef.value,
      makeKind({ kind: 'MyCRD', name: 'mycrds', group: 'example.com' }),
    ]
    await nextTick()
    await flushPromises()
    expect(calls.length).toBe(2)  // unchanged — no auto-trigger

    // User clicks Refresh: composable re-reads resourceList at call time and
    // picks up the new kind.
    await refresh()
    await flushPromises()
    expect(calls.length).toBe(5)  // initial 2 + manual 3
    const newKindCalls = calls.filter(c => c.resourceType === 'example.com.mycrds')
    expect(newKindCalls.length).toBe(1)
  })

  test('21. refreshKind no-ops when discovery is not ready', async () => {
    const calls: unknown[] = []
    mockListResources = vi.fn(async (req) => { calls.push(req); return emptyResponse() })
    resourceListRef.value = [makeKind({ kind: 'Service', name: 'services' })]

    const { refreshKind } = useNamespaceAllResources({ clusterId: 'c1', namespace: 'ns1' })
    isReadyRef.value = true
    await nextTick()
    await flushPromises()
    const initialCalls = calls.length
    expect(initialCalls).toBe(1)

    // Discovery flips back.
    isReadyRef.value = false
    await nextTick()

    await refreshKind('services')
    await flushPromises()

    expect(calls.length).toBe(initialCalls)
  })

  test('22. discovery dropout does not wipe blocks; in-flight applies; refresh() no-ops; reconnect re-fans-out', async () => {
    type Resp = { items: Record<string, unknown>[] }
    const deferreds: ReturnType<typeof defer<Resp>>[] = []
    mockListResources = vi.fn(() => {
      const d = defer<Resp>()
      deferreds.push(d)
      return d.promise
    })
    resourceListRef.value = [makeKind({ kind: 'Service', name: 'services' })]

    const { groups, refresh } = useNamespaceAllResources({ clusterId: 'c1', namespace: 'ns1' })
    isReadyRef.value = true
    await nextTick()
    deferreds[0].resolve({ items: [{ metadata: { name: 'a' } }] })
    await flushPromises()
    expect(groups.value[0].items.map(i => i.name)).toEqual(['a'])

    // Start a refresh — fan-out for kind X is in flight (deferreds[1]).
    const refreshP = refresh()
    await nextTick()
    expect(deferreds.length).toBe(2)
    // Items still visible during refresh (reconcile preservation).
    expect(groups.value[0].items.map(i => i.name)).toEqual(['a'])

    // Discovery dropout while fetch pending.
    isReadyRef.value = false
    await nextTick()
    // Blocks NOT wiped — last-known-good remains.
    expect(groups.value[0].items.map(i => i.name)).toEqual(['a'])

    // refresh() while !isReady is a no-op (no new fetch).
    const callCountBeforeNoOp = deferreds.length
    await refresh()
    await nextTick()
    expect(deferreds.length).toBe(callCountBeforeNoOp)

    // Resolve in-flight fetch — gen guard must still pass (generation never advanced).
    deferreds[1].resolve({ items: [{ metadata: { name: 'b' } }] })
    await refreshP
    await flushPromises()
    expect(groups.value[0].items.map(i => i.name)).toEqual(['b'])

    // Reconnect — auto-fan-out fires once more, reconciles + re-fetches.
    isReadyRef.value = true
    await nextTick()
    expect(deferreds.length).toBe(3)
    deferreds[2].resolve({ items: [{ metadata: { name: 'c' } }] })
    await flushPromises()
    expect(groups.value[0].items.map(i => i.name)).toEqual(['c'])
  })

  test('23. filter excludes subresources (name contains "/")', async () => {
    const calls: { resourceType: string }[] = []
    mockListResources = vi.fn(async (req) => {
      calls.push(req as { resourceType: string })
      return emptyResponse()
    })
    resourceListRef.value = [
      makeKind({ kind: 'Pod', name: 'pods' }),                                         // excluded by EXCLUDED_RESOURCE_KEYS anyway
      makeKind({ kind: 'Pod', name: 'pods/log' }),                                     // subresource (new filter)
      makeKind({ kind: 'Pod', name: 'pods/exec' }),                                    // subresource (new filter)
      makeKind({ kind: 'Deployment', group: 'apps', name: 'deployments' }),            // should pass
      makeKind({ kind: 'Deployment', group: 'apps', name: 'deployments/scale' }),      // subresource (new filter)
      makeKind({ kind: 'Service', name: 'services' }),                                 // should pass
    ]

    useNamespaceAllResources({ clusterId: 'c1', namespace: 'ns1' })
    isReadyRef.value = true
    await nextTick()
    await flushPromises()

    // Only non-subresource, non-excluded, namespaced+list kinds are fanned out.
    const types = calls.map(c => c.resourceType).sort()
    expect(types).toEqual(['apps.deployments', 'services'])
    // Belt-and-suspenders: no slash ever reaches listResources.
    expect(types.every(t => !t.includes('/'))).toBe(true)
  })
})
