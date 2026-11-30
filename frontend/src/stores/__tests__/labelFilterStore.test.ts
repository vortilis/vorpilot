/**
 * labelFilterStore tests
 *
 * Tests CRUD operations and K8s label selector serialization.
 * The labelSelector computed is the most critical - it must produce
 * valid K8s selector syntax for server-side filtering.
 */
import { describe, test, expect, beforeEach, vi } from 'vitest'
import { ref } from 'vue'
import { useLabelFilterStore } from '../labelFilterStore'

describe('labelFilterStore', () => {
  let store: ReturnType<typeof useLabelFilterStore>

  beforeEach(() => {
    store = useLabelFilterStore()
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

    test('labelSelector is empty string', () => {
      expect(store.labelSelector).toBe('')
    })
  })

  describe('addFilter', () => {
    test('adds a filter with generated id', () => {
      store.addFilter({ key: 'app', value: 'nginx', type: 'equals' })

      expect(store.filters).toHaveLength(1)
      expect(store.filters[0]).toMatchObject({
        key: 'app',
        value: 'nginx',
        type: 'equals',
      })
      expect(store.filters[0].id).toBeDefined()
    })

    test('updates hasFilters and filterCount', () => {
      store.addFilter({ key: 'app', value: 'nginx', type: 'equals' })

      expect(store.hasFilters).toBe(true)
      expect(store.filterCount).toBe(1)
    })

    test('prevents duplicate filters', () => {
      store.addFilter({ key: 'app', value: 'nginx', type: 'equals' })
      store.addFilter({ key: 'app', value: 'nginx', type: 'equals' })

      expect(store.filters).toHaveLength(1)
    })

    test('allows same key+value with different type', () => {
      store.addFilter({ key: 'app', value: 'nginx', type: 'equals' })
      store.addFilter({ key: 'app', value: 'nginx', type: 'notEquals' })

      expect(store.filters).toHaveLength(2)
    })

    test('allows same key with different values', () => {
      store.addFilter({ key: 'app', value: 'nginx', type: 'equals' })
      store.addFilter({ key: 'app', value: 'redis', type: 'equals' })

      expect(store.filters).toHaveLength(2)
    })

    test('handles exists filter without value', () => {
      store.addFilter({ key: 'tier', type: 'exists' })

      expect(store.filters[0]).toMatchObject({
        key: 'tier',
        type: 'exists',
      })
      expect(store.filters[0].value).toBeUndefined()
    })

    test('handles notExists filter without value', () => {
      store.addFilter({ key: 'deprecated', type: 'notExists' })

      expect(store.filters[0]).toMatchObject({
        key: 'deprecated',
        type: 'notExists',
      })
    })
  })

  describe('removeFilter', () => {
    test('removes filter by id', () => {
      store.addFilter({ key: 'app', value: 'nginx', type: 'equals' })
      const id = store.filters[0].id

      store.removeFilter(id)

      expect(store.filters).toHaveLength(0)
      expect(store.hasFilters).toBe(false)
    })

    test('does nothing for non-existent id', () => {
      store.addFilter({ key: 'app', value: 'nginx', type: 'equals' })

      store.removeFilter('non-existent-id')

      expect(store.filters).toHaveLength(1)
    })

    test('removes only the specified filter', () => {
      store.addFilter({ key: 'app', value: 'nginx', type: 'equals' })
      store.addFilter({ key: 'env', value: 'prod', type: 'equals' })
      const firstId = store.filters[0].id

      store.removeFilter(firstId)

      expect(store.filters).toHaveLength(1)
      expect(store.filters[0].key).toBe('env')
    })
  })

  describe('toggleFilter', () => {
    test('adds filter if not exists', () => {
      store.toggleFilter({ key: 'app', value: 'nginx', type: 'equals' })

      expect(store.filters).toHaveLength(1)
    })

    test('removes filter if exists', () => {
      store.addFilter({ key: 'app', value: 'nginx', type: 'equals' })

      store.toggleFilter({ key: 'app', value: 'nginx', type: 'equals' })

      expect(store.filters).toHaveLength(0)
    })

    test('toggle on-off-on works correctly', () => {
      store.toggleFilter({ key: 'app', value: 'nginx', type: 'equals' })
      expect(store.filters).toHaveLength(1)

      store.toggleFilter({ key: 'app', value: 'nginx', type: 'equals' })
      expect(store.filters).toHaveLength(0)

      store.toggleFilter({ key: 'app', value: 'nginx', type: 'equals' })
      expect(store.filters).toHaveLength(1)
    })
  })

  describe('clearAll', () => {
    test('removes all filters', () => {
      store.addFilter({ key: 'app', value: 'nginx', type: 'equals' })
      store.addFilter({ key: 'env', value: 'prod', type: 'equals' })
      store.addFilter({ key: 'tier', type: 'exists' })

      store.clearAll()

      expect(store.filters).toHaveLength(0)
      expect(store.hasFilters).toBe(false)
      expect(store.filterCount).toBe(0)
    })
  })

  describe('hasFilter', () => {
    test('returns true when filter exists', () => {
      store.addFilter({ key: 'app', value: 'nginx', type: 'equals' })

      expect(store.hasFilter('app', 'nginx', 'equals')).toBe(true)
    })

    test('returns false when filter does not exist', () => {
      expect(store.hasFilter('app', 'nginx', 'equals')).toBe(false)
    })

    test('returns false for different type', () => {
      store.addFilter({ key: 'app', value: 'nginx', type: 'equals' })

      expect(store.hasFilter('app', 'nginx', 'notEquals')).toBe(false)
    })

    test('returns false for different value', () => {
      store.addFilter({ key: 'app', value: 'nginx', type: 'equals' })

      expect(store.hasFilter('app', 'redis', 'equals')).toBe(false)
    })

    test('works with exists filter (undefined value)', () => {
      store.addFilter({ key: 'tier', type: 'exists' })

      expect(store.hasFilter('tier', undefined, 'exists')).toBe(true)
      expect(store.hasFilter('tier', 'some-value', 'exists')).toBe(false)
    })
  })

  describe('labelSelector serialization', () => {
    describe('single filters', () => {
      test('equals: key=value', () => {
        store.addFilter({ key: 'app', value: 'nginx', type: 'equals' })

        expect(store.labelSelector).toBe('app=nginx')
      })

      test('notEquals: key!=value', () => {
        store.addFilter({ key: 'env', value: 'dev', type: 'notEquals' })

        expect(store.labelSelector).toBe('env!=dev')
      })

      test('exists: key', () => {
        store.addFilter({ key: 'tier', type: 'exists' })

        expect(store.labelSelector).toBe('tier')
      })

      test('notExists: !key', () => {
        store.addFilter({ key: 'deprecated', type: 'notExists' })

        expect(store.labelSelector).toBe('!deprecated')
      })

      test('handles empty value (key=)', () => {
        store.addFilter({ key: 'app', value: '', type: 'equals' })

        expect(store.labelSelector).toBe('app=')
      })
    })

    describe('grouping (in/notin)', () => {
      test('multiple equals same key -> key in (v1,v2)', () => {
        store.addFilter({ key: 'app', value: 'nginx', type: 'equals' })
        store.addFilter({ key: 'app', value: 'redis', type: 'equals' })

        expect(store.labelSelector).toBe('app in (nginx,redis)')
      })

      test('multiple notEquals same key -> key notin (v1,v2)', () => {
        store.addFilter({ key: 'env', value: 'dev', type: 'notEquals' })
        store.addFilter({ key: 'env', value: 'staging', type: 'notEquals' })

        expect(store.labelSelector).toBe('env notin (dev,staging)')
      })

      test('three values in group', () => {
        store.addFilter({ key: 'app', value: 'nginx', type: 'equals' })
        store.addFilter({ key: 'app', value: 'redis', type: 'equals' })
        store.addFilter({ key: 'app', value: 'mongo', type: 'equals' })

        expect(store.labelSelector).toBe('app in (mongo,nginx,redis)')
      })
    })

    describe('mixed filters', () => {
      test('equals and notEquals different keys', () => {
        store.addFilter({ key: 'app', value: 'nginx', type: 'equals' })
        store.addFilter({ key: 'env', value: 'dev', type: 'notEquals' })

        expect(store.labelSelector).toBe('app=nginx,env!=dev')
      })

      test('all four types combined', () => {
        store.addFilter({ key: 'app', value: 'nginx', type: 'equals' })
        store.addFilter({ key: 'env', value: 'dev', type: 'notEquals' })
        store.addFilter({ key: 'tier', type: 'exists' })
        store.addFilter({ key: 'deprecated', type: 'notExists' })

        expect(store.labelSelector).toBe('app=nginx,env!=dev,tier,!deprecated')
      })

      test('in and notin combined', () => {
        store.addFilter({ key: 'app', value: 'nginx', type: 'equals' })
        store.addFilter({ key: 'app', value: 'redis', type: 'equals' })
        store.addFilter({ key: 'env', value: 'dev', type: 'notEquals' })
        store.addFilter({ key: 'env', value: 'staging', type: 'notEquals' })

        expect(store.labelSelector).toBe('app in (nginx,redis),env notin (dev,staging)')
      })
    })

    describe('sorting (determinism)', () => {
      test('keys are sorted alphabetically', () => {
        store.addFilter({ key: 'zoo', value: 'a', type: 'equals' })
        store.addFilter({ key: 'app', value: 'b', type: 'equals' })
        store.addFilter({ key: 'mid', value: 'c', type: 'equals' })

        expect(store.labelSelector).toBe('app=b,mid=c,zoo=a')
      })

      test('values in groups are sorted', () => {
        store.addFilter({ key: 'app', value: 'zebra', type: 'equals' })
        store.addFilter({ key: 'app', value: 'alpha', type: 'equals' })
        store.addFilter({ key: 'app', value: 'beta', type: 'equals' })

        expect(store.labelSelector).toBe('app in (alpha,beta,zebra)')
      })

      test('exists keys are sorted', () => {
        store.addFilter({ key: 'zoo', type: 'exists' })
        store.addFilter({ key: 'app', type: 'exists' })

        expect(store.labelSelector).toBe('app,zoo')
      })

      test('notExists keys are sorted', () => {
        store.addFilter({ key: 'zoo', type: 'notExists' })
        store.addFilter({ key: 'app', type: 'notExists' })

        expect(store.labelSelector).toBe('!app,!zoo')
      })

      test('output order: equals, notEquals, exists, notExists', () => {
        // Add in reverse order to verify sorting
        store.addFilter({ key: 'a', type: 'notExists' })
        store.addFilter({ key: 'b', type: 'exists' })
        store.addFilter({ key: 'c', value: 'x', type: 'notEquals' })
        store.addFilter({ key: 'd', value: 'y', type: 'equals' })

        expect(store.labelSelector).toBe('d=y,c!=x,b,!a')
      })
    })

    describe('edge cases', () => {
      test('filter with undefined value in equals is skipped', () => {
        // This shouldn't happen in practice, but test defensive behavior
        store.filters.push({
          id: 'test',
          key: 'app',
          value: undefined,
          type: 'equals',
        })

        expect(store.labelSelector).toBe('')
      })

      test('filter with undefined value in notEquals is skipped', () => {
        store.filters.push({
          id: 'test',
          key: 'app',
          value: undefined,
          type: 'notEquals',
        })

        expect(store.labelSelector).toBe('')
      })
    })
  })

  describe('setFromSelector', () => {
    test('populates filters from a selector string', () => {
      store.setFromSelector('app=nginx')
      expect(store.filters).toHaveLength(1)
      expect(store.filters[0]).toMatchObject({ key: 'app', value: 'nginx', type: 'equals' })
    })

    test('replaces existing filters', () => {
      store.addFilter({ key: 'old', value: 'val', type: 'equals' })
      store.setFromSelector('app=nginx')
      expect(store.filters).toHaveLength(1)
      expect(store.filters[0].key).toBe('app')
    })

    test('clears filters for empty string', () => {
      store.addFilter({ key: 'app', value: 'nginx', type: 'equals' })
      store.setFromSelector('')
      expect(store.filters).toHaveLength(0)
    })

    test('does NOT call syncToUrl during setFromSelector (cycle prevention)', () => {
      const mockRoute = ref({ query: {} })
      const routerReplaceSpy = vi.fn()
      const mockRouter = {
        currentRoute: mockRoute,
        replace: routerReplaceSpy,
      }
      store.initRouter(mockRouter as any)
      store.setFromSelector('app=nginx')
      expect(routerReplaceSpy).not.toHaveBeenCalled()
    })
  })

  describe('syncToUrl (via mutation actions)', () => {
    let routerReplaceSpy: ReturnType<typeof vi.fn>

    beforeEach(() => {
      // Mock route must update when replace is called — otherwise value comparison
      // in syncToUrl() causes false early-returns (currentInUrl stays stale).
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

    test('addFilter calls router.replace with labelSelector', () => {
      store.addFilter({ key: 'app', value: 'nginx', type: 'equals' })
      expect(routerReplaceSpy).toHaveBeenCalledWith(
        expect.objectContaining({ query: expect.objectContaining({ labelSelector: 'app=nginx' }) })
      )
    })

    test('removeFilter calls router.replace with updated selector', () => {
      store.addFilter({ key: 'app', value: 'nginx', type: 'equals' })
      routerReplaceSpy.mockClear()
      const id = store.filters[0].id
      store.removeFilter(id)
      expect(routerReplaceSpy).toHaveBeenCalledWith(
        expect.objectContaining({ query: expect.objectContaining({ labelSelector: undefined }) })
      )
    })

    test('clearAll calls router.replace with no labelSelector', () => {
      store.addFilter({ key: 'app', value: 'nginx', type: 'equals' })
      routerReplaceSpy.mockClear()
      store.clearAll()
      expect(routerReplaceSpy).toHaveBeenCalledWith(
        expect.objectContaining({ query: expect.not.objectContaining({ labelSelector: expect.anything() }) })
      )
    })

    test('preserves other query params (ns) during syncToUrl', () => {
      const mockRouteWithNs = ref({ query: { ns: 'default' } })
      store.initRouter({
        currentRoute: mockRouteWithNs,
        replace: routerReplaceSpy,
      } as any)
      store.addFilter({ key: 'app', value: 'nginx', type: 'equals' })
      expect(routerReplaceSpy).toHaveBeenCalledWith(
        expect.objectContaining({ query: expect.objectContaining({ ns: 'default', labelSelector: 'app=nginx' }) })
      )
    })

    test('does not call router.replace if URL already matches', () => {
      const mockRouteWithSelector = ref({ query: { labelSelector: 'app=nginx' } })
      store.initRouter({
        currentRoute: mockRouteWithSelector,
        replace: routerReplaceSpy,
      } as any)
      store.addFilter({ key: 'app', value: 'nginx', type: 'equals' })
      // URL already has app=nginx, syncToUrl should skip the replace
      expect(routerReplaceSpy).not.toHaveBeenCalled()
    })
  })

  describe('no-op identity contract', () => {
    test('removeFilter(non-existent id) preserves filters identity and does not call router.replace', () => {
      store.addFilter({ key: 'app', value: 'nginx', type: 'equals' })
      const routerReplaceSpy = vi.fn()
      store.initRouter({
        currentRoute: ref({ query: {} }),
        replace: routerReplaceSpy,
      } as unknown as Parameters<typeof store.initRouter>[0])
      const snapshotRef = store.filters

      store.removeFilter('non-existent-id')

      expect(store.filters).toBe(snapshotRef)
      expect(routerReplaceSpy).not.toHaveBeenCalled()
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
      store.addFilter({ key: 'app', value: 'nginx', type: 'equals' })
      const routerReplaceSpy = vi.fn()
      store.initRouter({
        currentRoute: ref({ query: { labelSelector: 'app=nginx' } }),
        replace: routerReplaceSpy,
      } as unknown as Parameters<typeof store.initRouter>[0])
      const snapshotRef = store.filters

      store.addFilter({ key: 'app', value: 'nginx', type: 'equals' }) // dup

      expect(store.filters).toBe(snapshotRef)
      expect(routerReplaceSpy).not.toHaveBeenCalled()
    })

    test('setFromSelector keeps prior IDs for exists/notExists filters with identical content', () => {
      store.setFromSelector('tier') // bare key → exists filter, value undefined
      const idsBefore = store.filters.map(f => f.id)

      store.setFromSelector('tier') // re-parse → fresh UUID minted then discarded

      const idsAfter = store.filters.map(f => f.id)
      expect(idsAfter).toEqual(idsBefore) // old objects kept
    })

    test('content-equal guard treats exists (value undefined) as distinct from equals-empty', () => {
      store.setFromSelector('tier') // exists: { key:'tier', type:'exists' }, value undefined
      const existsRef = store.filters
      expect(store.filters[0].type).toBe('exists')

      // Replacing with an equals-empty filter for the same key is NOT content-equal:
      // the guard must NOT early-return, so identity changes.
      store.clearAll()
      store.addFilter({ key: 'tier', value: '', type: 'equals' })

      expect(store.filters).not.toBe(existsRef)
      expect(store.filters[0]).toMatchObject({ key: 'tier', value: '', type: 'equals' })
    })
  })
})
