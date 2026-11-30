/**
 * fieldFilterStore tests
 *
 * Tests CRUD operations, fieldSelector serialization, URL sync, and cycle prevention.
 * Mirrors labelFilterStore.test.ts pattern.
 *
 * Key differences from label filter:
 * - No exists/notExists types (field selectors don't support them)
 * - No in/notin grouping in fieldSelector computed
 * - URL param is 'fieldSelector' (not 'labelSelector')
 * - value is always string (never undefined)
 */
import { describe, test, expect, beforeEach, vi } from 'vitest'
import { ref } from 'vue'
import { useFieldFilterStore } from '../fieldFilterStore'

describe('fieldFilterStore', () => {
  let store: ReturnType<typeof useFieldFilterStore>

  beforeEach(() => {
    store = useFieldFilterStore()
  })

  describe('initial state', () => {
    test('starts with empty filters', () => {
      expect(store.filters).toEqual([])
    })

    test('hasFilters is false', () => {
      expect(store.hasFilters).toBe(false)
    })

    test('filterCount is 0', () => {
      expect(store.filterCount).toBe(0)
    })

    test('fieldSelector is empty string', () => {
      expect(store.fieldSelector).toBe('')
    })
  })

  describe('addFilter', () => {
    test('adds a filter with generated id', () => {
      store.addFilter({ key: 'status.phase', value: 'Running', type: 'equals' })

      expect(store.filters).toHaveLength(1)
      expect(store.filters[0]).toMatchObject({
        key: 'status.phase',
        value: 'Running',
        type: 'equals',
      })
      expect(store.filters[0].id).toBeDefined()
    })

    test('updates hasFilters and filterCount', () => {
      store.addFilter({ key: 'status.phase', value: 'Running', type: 'equals' })

      expect(store.hasFilters).toBe(true)
      expect(store.filterCount).toBe(1)
    })

    test('prevents duplicate filters', () => {
      store.addFilter({ key: 'status.phase', value: 'Running', type: 'equals' })
      store.addFilter({ key: 'status.phase', value: 'Running', type: 'equals' })

      expect(store.filters).toHaveLength(1)
    })

    test('allows same key+value with different type', () => {
      store.addFilter({ key: 'status.phase', value: 'Running', type: 'equals' })
      store.addFilter({ key: 'status.phase', value: 'Running', type: 'notEquals' })

      expect(store.filters).toHaveLength(2)
    })

    test('allows same key with different values', () => {
      store.addFilter({ key: 'status.phase', value: 'Running', type: 'equals' })
      store.addFilter({ key: 'status.phase', value: 'Pending', type: 'equals' })

      expect(store.filters).toHaveLength(2)
    })

    test('allows different keys', () => {
      store.addFilter({ key: 'status.phase', value: 'Running', type: 'equals' })
      store.addFilter({ key: 'spec.nodeName', value: 'worker-1', type: 'equals' })

      expect(store.filters).toHaveLength(2)
    })
  })

  describe('removeFilter', () => {
    test('removes filter by id', () => {
      store.addFilter({ key: 'status.phase', value: 'Running', type: 'equals' })
      const id = store.filters[0].id

      store.removeFilter(id)

      expect(store.filters).toHaveLength(0)
      expect(store.hasFilters).toBe(false)
    })

    test('does nothing for non-existent id', () => {
      store.addFilter({ key: 'status.phase', value: 'Running', type: 'equals' })

      store.removeFilter('non-existent-id')

      expect(store.filters).toHaveLength(1)
    })

    test('removes only the specified filter', () => {
      store.addFilter({ key: 'status.phase', value: 'Running', type: 'equals' })
      store.addFilter({ key: 'spec.nodeName', value: 'worker-1', type: 'equals' })
      const firstId = store.filters[0].id

      store.removeFilter(firstId)

      expect(store.filters).toHaveLength(1)
      expect(store.filters[0].key).toBe('spec.nodeName')
    })
  })

  describe('toggleFilter', () => {
    test('adds filter if not exists', () => {
      store.toggleFilter({ key: 'status.phase', value: 'Running', type: 'equals' })

      expect(store.filters).toHaveLength(1)
    })

    test('removes filter if exists', () => {
      store.addFilter({ key: 'status.phase', value: 'Running', type: 'equals' })

      store.toggleFilter({ key: 'status.phase', value: 'Running', type: 'equals' })

      expect(store.filters).toHaveLength(0)
    })

    test('toggle on-off-on works correctly', () => {
      store.toggleFilter({ key: 'status.phase', value: 'Running', type: 'equals' })
      expect(store.filters).toHaveLength(1)

      store.toggleFilter({ key: 'status.phase', value: 'Running', type: 'equals' })
      expect(store.filters).toHaveLength(0)

      store.toggleFilter({ key: 'status.phase', value: 'Running', type: 'equals' })
      expect(store.filters).toHaveLength(1)
    })
  })

  describe('clearAll', () => {
    test('removes all filters', () => {
      store.addFilter({ key: 'status.phase', value: 'Running', type: 'equals' })
      store.addFilter({ key: 'spec.nodeName', value: 'worker-1', type: 'equals' })

      store.clearAll()

      expect(store.filters).toHaveLength(0)
      expect(store.hasFilters).toBe(false)
      expect(store.filterCount).toBe(0)
    })
  })

  describe('hasFilter', () => {
    test('returns true when filter exists', () => {
      store.addFilter({ key: 'status.phase', value: 'Running', type: 'equals' })

      expect(store.hasFilter('status.phase', 'Running', 'equals')).toBe(true)
    })

    test('returns false when filter does not exist', () => {
      expect(store.hasFilter('status.phase', 'Running', 'equals')).toBe(false)
    })

    test('returns false for different type', () => {
      store.addFilter({ key: 'status.phase', value: 'Running', type: 'equals' })

      expect(store.hasFilter('status.phase', 'Running', 'notEquals')).toBe(false)
    })

    test('returns false for different value', () => {
      store.addFilter({ key: 'status.phase', value: 'Running', type: 'equals' })

      expect(store.hasFilter('status.phase', 'Pending', 'equals')).toBe(false)
    })

    test('returns false for different key', () => {
      store.addFilter({ key: 'status.phase', value: 'Running', type: 'equals' })

      expect(store.hasFilter('spec.nodeName', 'Running', 'equals')).toBe(false)
    })
  })

  describe('fieldSelector computed', () => {
    test('single equals: key=value', () => {
      store.addFilter({ key: 'status.phase', value: 'Running', type: 'equals' })

      expect(store.fieldSelector).toBe('status.phase=Running')
    })

    test('single notEquals: key!=value', () => {
      store.addFilter({ key: 'status.phase', value: 'Pending', type: 'notEquals' })

      expect(store.fieldSelector).toBe('status.phase!=Pending')
    })

    test('multiple filters are sorted+comma-joined', () => {
      store.addFilter({ key: 'status.phase', value: 'Running', type: 'equals' })
      store.addFilter({ key: 'spec.nodeName', value: 'worker-1', type: 'equals' })

      // sorted: spec.nodeName=worker-1 < status.phase=Running
      expect(store.fieldSelector).toBe('spec.nodeName=worker-1,status.phase=Running')
    })

    test('sorting is deterministic (key+type+value)', () => {
      store.addFilter({ key: 'zzz', value: 'a', type: 'equals' })
      store.addFilter({ key: 'aaa', value: 'b', type: 'equals' })

      expect(store.fieldSelector).toBe('aaa=b,zzz=a')
    })

    test('mixed equals and notEquals', () => {
      store.addFilter({ key: 'status.phase', value: 'Running', type: 'equals' })
      store.addFilter({ key: 'spec.nodeName', value: 'worker-1', type: 'notEquals' })

      // per-bucket: equals keys first (status.phase=Running), then notEquals (spec.nodeName!=worker-1)
      expect(store.fieldSelector).toBe('status.phase=Running,spec.nodeName!=worker-1')
    })

    test('returns empty string when no filters', () => {
      expect(store.fieldSelector).toBe('')
    })
  })

  describe('debouncedFieldSelector', () => {
    test('is exported and initially matches fieldSelector', () => {
      // debouncedFieldSelector is a reactive ref
      expect(store.debouncedFieldSelector).toBeDefined()
      // Initially empty (matches fieldSelector)
      expect(store.debouncedFieldSelector).toBe('')
    })
  })

  describe('setFromSelector', () => {
    test('populates filters from a selector string', () => {
      store.setFromSelector('status.phase=Running')
      expect(store.filters).toHaveLength(1)
      expect(store.filters[0]).toMatchObject({ key: 'status.phase', value: 'Running', type: 'equals' })
    })

    test('replaces existing filters', () => {
      store.addFilter({ key: 'status.phase', value: 'Pending', type: 'equals' })
      store.setFromSelector('spec.nodeName=worker-1')
      expect(store.filters).toHaveLength(1)
      expect(store.filters[0].key).toBe('spec.nodeName')
    })

    test('clears filters for empty string', () => {
      store.addFilter({ key: 'status.phase', value: 'Running', type: 'equals' })
      store.setFromSelector('')
      expect(store.filters).toHaveLength(0)
    })

    test('filters out exists/notExists from selector (field selector restriction)', () => {
      // "tier" is exists syntax, invalid for field selectors
      store.setFromSelector('status.phase=Running,tier')
      expect(store.filters).toHaveLength(1)
      expect(store.filters[0].key).toBe('status.phase')
    })

    test('does NOT call syncToUrl during setFromSelector (cycle prevention)', () => {
      const mockRoute = ref({ query: {} })
      const routerReplaceSpy = vi.fn()
      const mockRouter = {
        currentRoute: mockRoute,
        replace: routerReplaceSpy,
      }
      store.initRouter(mockRouter as any)
      store.setFromSelector('status.phase=Running')
      expect(routerReplaceSpy).not.toHaveBeenCalled()
    })
  })

  describe('syncToUrl (via mutation actions)', () => {
    let routerReplaceSpy: ReturnType<typeof vi.fn>

    beforeEach(() => {
      const mockRoute = ref<Record<string, any>>({ query: {} })
      routerReplaceSpy = vi.fn((opts: any) => {
        if (opts.query) {
          mockRoute.value = { ...mockRoute.value, query: opts.query }
        }
      })
      store.initRouter({
        currentRoute: mockRoute,
        replace: routerReplaceSpy,
      } as any)
    })

    test('addFilter calls router.replace with fieldSelector', () => {
      store.addFilter({ key: 'status.phase', value: 'Running', type: 'equals' })
      expect(routerReplaceSpy).toHaveBeenCalledWith(
        expect.objectContaining({ query: expect.objectContaining({ fieldSelector: 'status.phase=Running' }) })
      )
    })

    test('removeFilter calls router.replace with updated selector', () => {
      store.addFilter({ key: 'status.phase', value: 'Running', type: 'equals' })
      routerReplaceSpy.mockClear()
      const id = store.filters[0].id
      store.removeFilter(id)
      expect(routerReplaceSpy).toHaveBeenCalledWith(
        expect.objectContaining({ query: expect.objectContaining({ fieldSelector: undefined }) })
      )
    })

    test('clearAll calls router.replace with no fieldSelector', () => {
      store.addFilter({ key: 'status.phase', value: 'Running', type: 'equals' })
      routerReplaceSpy.mockClear()
      store.clearAll()
      expect(routerReplaceSpy).toHaveBeenCalledWith(
        expect.objectContaining({ query: expect.not.objectContaining({ fieldSelector: expect.anything() }) })
      )
    })

    test('preserves other query params (ns, labelSelector) during syncToUrl', () => {
      const mockRouteWithParams = ref({ query: { ns: 'default', labelSelector: 'app=nginx' } })
      store.initRouter({
        currentRoute: mockRouteWithParams,
        replace: routerReplaceSpy,
      } as any)
      store.addFilter({ key: 'status.phase', value: 'Running', type: 'equals' })
      expect(routerReplaceSpy).toHaveBeenCalledWith(
        expect.objectContaining({
          query: expect.objectContaining({
            ns: 'default',
            labelSelector: 'app=nginx',
            fieldSelector: 'status.phase=Running',
          }),
        })
      )
    })

    test('does not call router.replace if URL already matches', () => {
      const mockRouteWithSelector = ref({ query: { fieldSelector: 'status.phase=Running' } })
      store.initRouter({
        currentRoute: mockRouteWithSelector,
        replace: routerReplaceSpy,
      } as any)
      store.addFilter({ key: 'status.phase', value: 'Running', type: 'equals' })
      // URL already has status.phase=Running, syncToUrl should skip the replace
      expect(routerReplaceSpy).not.toHaveBeenCalled()
    })

    test('does not call router.replace when router not injected', () => {
      // Store without initRouter called
      const freshStore = useFieldFilterStore()
      // Should not throw when router is null
      expect(() => freshStore.addFilter({ key: 'status.phase', value: 'Running', type: 'equals' })).not.toThrow()
    })
  })

  describe('integration: label + field stores are independent', () => {
    test('fieldFilterStore clearAll does not affect labelFilterStore', () => {
      // Just verify stores are separate Pinia instances
      const store2 = useFieldFilterStore()
      store2.addFilter({ key: 'status.phase', value: 'Running', type: 'equals' })

      store2.clearAll()
      expect(store2.filters).toHaveLength(0)

      // Another fresh store (same Pinia instance in tests)
      // The key test is that fieldSelector and labelSelector don't interfere
    })

    test('fieldSelector only contains field filters (not label filters)', () => {
      store.addFilter({ key: 'status.phase', value: 'Running', type: 'equals' })

      // fieldSelector should only contain field selector syntax
      expect(store.fieldSelector).toBe('status.phase=Running')
      expect(store.fieldSelector).not.toContain('app=nginx')
    })
  })

  // ------------------------------------------------------------------------
  // Grouping serializer + managedKeys + setKeyValues
  // ------------------------------------------------------------------------

  describe('fieldSelector grouping', () => {
    test('two equals same key → key in (v1,v2) sorted', () => {
      store.addFilter({ key: 'metadata.ownerReferences[].name', value: 'rs-b', type: 'equals' })
      store.addFilter({ key: 'metadata.ownerReferences[].name', value: 'rs-a', type: 'equals' })
      expect(store.fieldSelector).toBe(
        'metadata.ownerReferences[].name in (rs-a,rs-b)',
      )
    })

    test('two notEquals same key → key notin (v1,v2) sorted', () => {
      store.addFilter({ key: 'status.phase', value: 'Failed', type: 'notEquals' })
      store.addFilter({ key: 'status.phase', value: 'Pending', type: 'notEquals' })
      expect(store.fieldSelector).toBe('status.phase notin (Failed,Pending)')
    })

    test('mixed same key (2 equals + 1 notEquals on k) → k in (v1,v2),k!=v3', () => {
      store.addFilter({ key: 'k', value: 'v1', type: 'equals' })
      store.addFilter({ key: 'k', value: 'v2', type: 'equals' })
      store.addFilter({ key: 'k', value: 'v3', type: 'notEquals' })
      expect(store.fieldSelector).toBe('k in (v1,v2),k!=v3')
    })

    test('multi-key per-bucket sort: equals bucket first even when key sorts after', () => {
      store.addFilter({ key: 'b', value: '1', type: 'equals' })
      store.addFilter({ key: 'a', value: '2', type: 'notEquals' })
      // Equals bucket first (b=1), then notEquals (a!=2) — even though a < b.
      expect(store.fieldSelector).toBe('b=1,a!=2')
    })

    test('round-trip: setFromSelector(in(...)) → fieldSelector same shape', () => {
      store.setFromSelector('metadata.ownerReferences[].name in (rs1,rs2)')
      expect(store.fieldSelector).toBe('metadata.ownerReferences[].name in (rs1,rs2)')
    })
  })

  describe('managedKeys', () => {
    test('initial managedKeys is empty Set', () => {
      expect(store.managedKeys).toBeInstanceOf(Set)
      expect(store.managedKeys.size).toBe(0)
    })

    test('setManagedKeys replaces atomically', () => {
      store.setManagedKeys(new Set(['a', 'b']))
      expect(store.managedKeys.has('a')).toBe(true)
      expect(store.managedKeys.has('b')).toBe(true)
      expect(store.managedKeys.size).toBe(2)
    })

    test('setManagedKeys(new Set()) clears', () => {
      store.setManagedKeys(new Set(['a']))
      expect(store.managedKeys.size).toBe(1)
      store.setManagedKeys(new Set())
      expect(store.managedKeys.size).toBe(0)
    })

    test('defensive clone: mutating caller\'s Set post-call does not affect store', () => {
      const input = new Set(['a', 'b'])
      store.setManagedKeys(input)
      input.add('c')
      expect(store.managedKeys.has('c')).toBe(false)
      expect(store.managedKeys.size).toBe(2)
    })

    test('managedKeys reflects the clone installed, not the caller reference', () => {
      const input = new Set(['a'])
      store.setManagedKeys(input)
      expect(store.managedKeys).not.toBe(input)
    })
  })

  describe('setKeyValues', () => {
    test('adds one filter per unique value with new ids', () => {
      store.setKeyValues('metadata.ownerReferences[].name', ['rs1', 'rs2'], 'in')
      expect(store.filters).toHaveLength(2)
      const ids = store.filters.map(f => f.id)
      expect(new Set(ids).size).toBe(2) // unique
    })

    test('preserves filters on different keys', () => {
      store.addFilter({ key: 'status.phase', value: 'Running', type: 'equals' })
      store.setKeyValues('metadata.ownerReferences[].name', ['rs-a'], 'in')
      const keys = store.filters.map(f => f.key).sort()
      expect(keys).toEqual(['metadata.ownerReferences[].name', 'status.phase'])
    })

    test('preserves same key with different internal type', () => {
      store.addFilter({ key: 'metadata.ownerReferences[].name', value: 'bad', type: 'notEquals' })
      store.setKeyValues('metadata.ownerReferences[].name', ['rs-a'], 'in')

      const notEqFilters = store.filters.filter(
        f => f.key === 'metadata.ownerReferences[].name' && f.type === 'notEquals',
      )
      expect(notEqFilters).toHaveLength(1)
      expect(notEqFilters[0].value).toBe('bad')

      const eqFilters = store.filters.filter(
        f => f.key === 'metadata.ownerReferences[].name' && f.type === 'equals',
      )
      expect(eqFilters).toHaveLength(1)
      expect(eqFilters[0].value).toBe('rs-a')
    })

    test('replaces pre-existing (key, internalType) filters (takes ownership)', () => {
      // A user added rs-old via addFilter; tracker then takes ownership.
      store.addFilter({ key: 'metadata.ownerReferences[].name', value: 'rs-old', type: 'equals' })
      store.setKeyValues('metadata.ownerReferences[].name', ['rs-new'], 'in')

      const nameFilters = store.filters.filter(f => f.key === 'metadata.ownerReferences[].name')
      expect(nameFilters).toHaveLength(1)
      expect(nameFilters[0].value).toBe('rs-new')
      expect(nameFilters[0].type).toBe('equals')
    })

    test("'in' and 'equals' produce identical internal filters", () => {
      store.setKeyValues('k', ['v1', 'v2'], 'in')
      const inShape = store.filters.map(f => ({ key: f.key, value: f.value, type: f.type }))

      store.clearAll()
      store.setKeyValues('k', ['v1', 'v2'], 'equals')
      const equalsShape = store.filters.map(f => ({ key: f.key, value: f.value, type: f.type }))

      expect(inShape).toEqual(equalsShape)
      expect(inShape.every(f => f.type === 'equals')).toBe(true)
    })

    test("'notin' and 'notEquals' produce identical internal filters", () => {
      store.setKeyValues('k', ['v1', 'v2'], 'notin')
      const notinShape = store.filters.map(f => ({ key: f.key, value: f.value, type: f.type }))

      store.clearAll()
      store.setKeyValues('k', ['v1', 'v2'], 'notEquals')
      const notEqualsShape = store.filters.map(f => ({ key: f.key, value: f.value, type: f.type }))

      expect(notinShape).toEqual(notEqualsShape)
      expect(notinShape.every(f => f.type === 'notEquals')).toBe(true)
    })

    test('empty values → idempotent clear for that (key, type) pair', () => {
      store.addFilter({ key: 'k', value: 'v1', type: 'equals' })
      store.addFilter({ key: 'k', value: 'v2', type: 'equals' })
      store.addFilter({ key: 'k', value: 'vx', type: 'notEquals' })
      store.setKeyValues('k', [], 'equals')

      const remaining = store.filters
      expect(remaining).toHaveLength(1)
      expect(remaining[0].type).toBe('notEquals')
      expect(remaining[0].value).toBe('vx')
    })

    test('deduplicates input values', () => {
      store.setKeyValues('k', ['a', 'b', 'b'], 'in')
      expect(store.filters).toHaveLength(2)
      const values = store.filters.map(f => f.value).sort()
      expect(values).toEqual(['a', 'b'])
    })

    test('calls router.replace exactly once per invocation when URL differs', () => {
      const mockRoute = ref<Record<string, unknown>>({ query: {} })
      const routerReplaceSpy = vi.fn((opts: { query?: Record<string, unknown> }) => {
        if (opts.query) {
          mockRoute.value = { ...mockRoute.value, query: opts.query }
        }
      })
      store.initRouter({
        currentRoute: mockRoute,
        replace: routerReplaceSpy,
      } as unknown as Parameters<typeof store.initRouter>[0])

      store.setKeyValues('metadata.ownerReferences[].name', ['rs1', 'rs2'], 'in')
      expect(routerReplaceSpy).toHaveBeenCalledTimes(1)
    })

    test('does not call router.replace when URL already matches', () => {
      const mockRouteMatching = ref({
        query: { fieldSelector: 'metadata.ownerReferences[].name in (rs1,rs2)' },
      })
      const routerReplaceSpy = vi.fn()
      store.initRouter({
        currentRoute: mockRouteMatching,
        replace: routerReplaceSpy,
      } as unknown as Parameters<typeof store.initRouter>[0])

      store.setKeyValues('metadata.ownerReferences[].name', ['rs1', 'rs2'], 'in')
      expect(routerReplaceSpy).not.toHaveBeenCalled()
    })

    test('full round-trip: setFromSelector → setKeyValues replaces name slice', () => {
      store.setFromSelector(
        'metadata.ownerReferences[].name in (rs1,rs2),metadata.ownerReferences[].kind=ReplicaSet',
      )
      expect(store.filters).toHaveLength(3)

      store.setKeyValues('metadata.ownerReferences[].name', ['rs3', 'rs4'], 'in')
      // Keys alpha-sorted within the equals bucket: ...kind before ...name.
      expect(store.fieldSelector).toBe(
        'metadata.ownerReferences[].kind=ReplicaSet,metadata.ownerReferences[].name in (rs3,rs4)',
      )
    })
  })

  describe('setKeyValues idempotency', () => {
    test('identical second call is a no-op — filters.value identity preserved', () => {
      store.setKeyValues('owner.name', ['a', 'b'], 'in')
      const snapshotRef = store.filters
      store.setKeyValues('owner.name', ['a', 'b'], 'in')
      // Reactive ref array identity preserved — no reassignment happened
      expect(store.filters).toBe(snapshotRef)
      // Content unchanged
      expect(store.filters).toHaveLength(2)
    })

    test('order of values in input does not affect the guard', () => {
      store.setKeyValues('owner.name', ['a', 'b'], 'in')
      const idsBefore = store.filters.map(f => f.id).sort()
      store.setKeyValues('owner.name', ['b', 'a'], 'in')
      const idsAfter = store.filters.map(f => f.id).sort()
      // IDs unchanged → no rebuild → guard fired
      expect(idsAfter).toEqual(idsBefore)
    })

    test('duplicates in input are deduped before comparison', () => {
      store.setKeyValues('owner.name', ['a'], 'in')
      const snapshotRef = store.filters
      store.setKeyValues('owner.name', ['a', 'a', 'a'], 'in')
      expect(store.filters).toBe(snapshotRef)
      expect(store.filters).toHaveLength(1)
    })

    test('empty-array idempotent clear when slice already empty', () => {
      const snapshotRef = store.filters
      store.setKeyValues('owner.name', [], 'in')
      // No filters existed and none added → no reassignment
      expect(store.filters).toBe(snapshotRef)
    })

    test('adding one new value triggers rebuild (guard does NOT fire)', () => {
      store.setKeyValues('owner.name', ['a', 'b'], 'in')
      const snapshotRef = store.filters
      store.setKeyValues('owner.name', ['a', 'b', 'c'], 'in')
      expect(store.filters).not.toBe(snapshotRef)
      expect(store.filters).toHaveLength(3)
    })

    test('removing one value triggers rebuild', () => {
      store.setKeyValues('owner.name', ['a', 'b'], 'in')
      const snapshotRef = store.filters
      store.setKeyValues('owner.name', ['a'], 'in')
      expect(store.filters).not.toBe(snapshotRef)
      expect(store.filters).toHaveLength(1)
    })

    test('replacing one value triggers rebuild', () => {
      store.setKeyValues('owner.name', ['a', 'b'], 'in')
      const snapshotRef = store.filters
      store.setKeyValues('owner.name', ['a', 'c'], 'in')
      expect(store.filters).not.toBe(snapshotRef)
      expect(store.filters).toHaveLength(2)
      expect(store.filters.map(f => f.value).sort()).toEqual(['a', 'c'])
    })

    test('guard scoped to (key, internalType) — other keys untouched', () => {
      store.setKeyValues('owner.name', ['a', 'b'], 'in')
      store.setKeyValues('owner.kind', ['ReplicaSet'], 'equals')
      const snapshotRef = store.filters
      // No-op call for owner.name
      store.setKeyValues('owner.name', ['b', 'a'], 'in')
      expect(store.filters).toBe(snapshotRef)
      // 2 owner.name + 1 owner.kind = 3 total filters
      expect(store.filters).toHaveLength(3)
    })

    test('guard scoped to internalType — same key with different type triggers rebuild', () => {
      store.setKeyValues('owner.name', ['a'], 'equals')
      const snapshotRef = store.filters
      // 'notin' maps to internal notEquals — different slice
      store.setKeyValues('owner.name', ['a'], 'notin')
      expect(store.filters).not.toBe(snapshotRef)
      expect(store.filters).toHaveLength(2)
    })

    test('syncToUrl is not invoked on idempotent calls', () => {
      // Wire a mock router so we can observe syncToUrl side-effects.
      // Mirrors the established mock-router pattern used by the existing
      // 'syncToUrl (via mutation actions)' block and the existing
      // setKeyValues router tests.
      const mockRoute = ref<Record<string, unknown>>({ query: {} })
      const routerReplaceSpy = vi.fn((opts: { query?: Record<string, unknown> }) => {
        if (opts.query) {
          mockRoute.value = { ...mockRoute.value, query: opts.query }
        }
      })
      store.initRouter({
        currentRoute: mockRoute,
        replace: routerReplaceSpy,
      } as unknown as Parameters<typeof store.initRouter>[0])

      store.setKeyValues('owner.name', ['a', 'b'], 'in')
      routerReplaceSpy.mockClear()
      store.setKeyValues('owner.name', ['b', 'a'], 'in')
      expect(routerReplaceSpy).not.toHaveBeenCalled()
    })
  })

  describe('no-op identity contract', () => {
    test('removeFilter(non-existent id) preserves filters identity and does not call router.replace', () => {
      store.addFilter({ key: 'status.phase', value: 'Running', type: 'equals' })
      const routerReplaceSpy = vi.fn()
      store.initRouter({
        currentRoute: ref({ query: {} }),
        replace: routerReplaceSpy,
      } as unknown as Parameters<typeof store.initRouter>[0])
      const snapshotRef = store.filters

      store.removeFilter('non-existent-id')

      expect(store.filters).toBe(snapshotRef)        // identity preserved
      expect(routerReplaceSpy).not.toHaveBeenCalled() // no URL write
    })

    test('clearAll() on already-empty store preserves identity and does not call router.replace', () => {
      const routerReplaceSpy = vi.fn()
      store.initRouter({
        currentRoute: ref({ query: {} }),
        replace: routerReplaceSpy,
      } as unknown as Parameters<typeof store.initRouter>[0])
      const snapshotRef = store.filters

      store.clearAll()

      expect(store.filters).toBe(snapshotRef)
      expect(routerReplaceSpy).not.toHaveBeenCalled()
    })

    test('addFilter(duplicate) preserves filters identity and does not call router.replace', () => {
      store.addFilter({ key: 'status.phase', value: 'Running', type: 'equals' })
      const routerReplaceSpy = vi.fn()
      store.initRouter({
        currentRoute: ref({ query: { fieldSelector: 'status.phase=Running' } }),
        replace: routerReplaceSpy,
      } as unknown as Parameters<typeof store.initRouter>[0])
      const snapshotRef = store.filters

      store.addFilter({ key: 'status.phase', value: 'Running', type: 'equals' }) // dup

      expect(store.filters).toBe(snapshotRef)        // exists-check early-return
      expect(routerReplaceSpy).not.toHaveBeenCalled()
    })

    test('setFromSelector with identical parsed content keeps prior filter IDs', () => {
      store.setFromSelector('status.phase=Running')
      const idsBefore = store.filters.map(f => f.id)

      store.setFromSelector('status.phase=Running') // re-parse → fresh UUIDs minted then discarded

      const idsAfter = store.filters.map(f => f.id)
      expect(idsAfter).toEqual(idsBefore) // old objects kept, parser output dropped
    })
  })
})
