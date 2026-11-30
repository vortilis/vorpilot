/**
 * ResourceView - Table State Persistence Tests
 *
 * Tests sorting state persistence across resource/cluster switches
 * and navigation flows within a session.
 */

import { describe, test, expect } from 'vitest'
import { useTableStateStore, buildTableStateKey, serializeRowRef, FOCUS_RESET_SENTINEL, type TableState } from '@/stores/tableStateStore'

/**
 * Test suite for table state persistence
 */
describe('ResourceView - Table State Persistence', () => {

  describe('buildTableStateKey', () => {
    test('should build correct key with namespace', () => {
      const key = buildTableStateKey('cluster-1', 'pods', 'default')
      expect(key).toBe('cluster-1/pods/default')
    })

    test('should build correct key without namespace', () => {
      const key = buildTableStateKey('cluster-1', 'nodes', null)
      expect(key).toBe('cluster-1/nodes/all')
    })

    test('should build correct key for cluster-scoped resource', () => {
      const key = buildTableStateKey('cluster-2', 'clusterroles', null)
      expect(key).toBe('cluster-2/clusterroles/all')
    })
  })

  describe('serializeRowRef', () => {
    test('same name in different namespaces yields distinct keys', () => {
      const prod = serializeRowRef('shop-prod', 'catalog-api')
      const staging = serializeRowRef('shop-staging', 'catalog-api')
      expect(prod).not.toBe(staging)
    })

    test('cluster-scoped (no namespace) uses empty prefix but stays distinct', () => {
      const a = serializeRowRef(undefined, 'node-a')
      const b = serializeRowRef(undefined, 'node-b')
      expect(a).toBe(`\0node-a`)
      expect(a).not.toBe(b)
    })

    test('a real key never equals the focus-reset sentinel', () => {
      expect(serializeRowRef('ns', 'name')).not.toBe(FOCUS_RESET_SENTINEL)
      expect(serializeRowRef(undefined, 'name')).not.toBe(FOCUS_RESET_SENTINEL)
    })
  })

  describe('tableStateStore', () => {
    describe('save and get', () => {
      test('should save state and retrieve it', () => {
        const store = useTableStateStore()
        const key = 'cluster-1/pods/default'
        const state: TableState = {
          focusedKey: 'nginx-pod',
          selectedKeys: ['nginx-pod', 'nginx-pod-2'],
          scrollTop: 100,
          sortColumnKey: 'name',
          sortDirection: 'asc',

        }

        store.save(key, state)
        const retrieved = store.get(key)

        expect(retrieved).toEqual(state)
        expect(retrieved?.sortColumnKey).toBe('name')
        expect(retrieved?.sortDirection).toBe('asc')
      })

      test('should overwrite existing state', () => {
        const store = useTableStateStore()
        const key = 'cluster-1/pods/default'

        const state1: TableState = {
          focusedKey: 'pod-1',
          selectedKeys: [],
          scrollTop: 0,
          sortColumnKey: 'name',
          sortDirection: 'asc',

        }

        const state2: TableState = {
          focusedKey: 'pod-2',
          selectedKeys: ['pod-2'],
          scrollTop: 200,
          sortColumnKey: 'age',
          sortDirection: 'desc',

        }

        store.save(key, state1)
        expect(store.get(key)?.sortColumnKey).toBe('name')

        store.save(key, state2)
        expect(store.get(key)?.sortColumnKey).toBe('age')
        expect(store.get(key)?.sortDirection).toBe('desc')
      })

      test('should return null for missing key', () => {
        const store = useTableStateStore()
        const retrieved = store.get('nonexistent/key')

        expect(retrieved).toBeNull()
      })
    })

    describe('clear', () => {
      test('should remove saved state', () => {
        const store = useTableStateStore()
        const key = 'cluster-1/pods/default'
        const state: TableState = {
          focusedKey: 'nginx-pod',
          selectedKeys: [],
          scrollTop: 0,
          sortColumnKey: 'name',
          sortDirection: 'asc',

        }

        store.save(key, state)
        expect(store.get(key)).not.toBeNull()

        store.clear(key)
        expect(store.get(key)).toBeNull()
      })

      test('should be safe to clear nonexistent key', () => {
        const store = useTableStateStore()
        expect(() => store.clear('nonexistent')).not.toThrow()
      })
    })

    describe('has', () => {
      test('should return true for saved keys', () => {
        const store = useTableStateStore()
        const key = 'cluster-1/pods/default'
        const state: TableState = {
          focusedKey: 'nginx-pod',
          selectedKeys: [],
          scrollTop: 0,
          sortColumnKey: null,
          sortDirection: 'asc',

        }

        store.save(key, state)
        expect(store.has(key)).toBe(true)
      })

      test('should return false for missing keys', () => {
        const store = useTableStateStore()
        expect(store.has('nonexistent')).toBe(false)
      })

      test('should return false after clear', () => {
        const store = useTableStateStore()
        const key = 'cluster-1/pods/default'
        const state: TableState = {
          focusedKey: null,
          selectedKeys: [],
          scrollTop: 0,
          sortColumnKey: null,
          sortDirection: 'asc',

        }

        store.save(key, state)
        store.clear(key)
        expect(store.has(key)).toBe(false)
      })
    })
  })

  describe('Sorting State Persistence', () => {
    test('should preserve sort column across resource type changes', () => {
      const store = useTableStateStore()

      // User sorts Pods by "age" (descending)
      const podsKey = buildTableStateKey('cluster-1', 'pods', 'default')
      const podsState: TableState = {
        focusedKey: null,
        selectedKeys: [],
        scrollTop: 0,
        sortColumnKey: 'age',
        sortDirection: 'desc',

      }
      store.save(podsKey, podsState)

      // Switch to Deployments
      const deploymentsKey = buildTableStateKey('cluster-1', 'deployments', 'default')
      expect(store.get(deploymentsKey)).toBeNull()

      // Return to Pods - state should be preserved
      const restoredPods = store.get(podsKey)
      expect(restoredPods?.sortColumnKey).toBe('age')
      expect(restoredPods?.sortDirection).toBe('desc')
    })

    test('should preserve sort state across namespace changes', () => {
      const store = useTableStateStore()

      // User sorts Pods in "default" by status
      const defaultKey = buildTableStateKey('cluster-1', 'pods', 'default')
      const defaultState: TableState = {
        focusedKey: null,
        selectedKeys: [],
        scrollTop: 0,
        sortColumnKey: 'status',
        sortDirection: 'asc',

      }
      store.save(defaultKey, defaultState)

      // Switch to "kube-system" namespace
      const kubeSystemKey = buildTableStateKey('cluster-1', 'pods', 'kube-system')
      expect(store.get(kubeSystemKey)).toBeNull()

      // Return to "default" - state should be preserved
      const restoredDefault = store.get(defaultKey)
      expect(restoredDefault?.sortColumnKey).toBe('status')
      expect(restoredDefault?.sortDirection).toBe('asc')
    })

    test('should preserve sort state across cluster changes', () => {
      const store = useTableStateStore()

      // User sorts Pods in cluster-1 by name
      const cluster1Key = buildTableStateKey('cluster-1', 'pods', 'default')
      const cluster1State: TableState = {
        focusedKey: null,
        selectedKeys: [],
        scrollTop: 0,
        sortColumnKey: 'name',
        sortDirection: 'asc',

      }
      store.save(cluster1Key, cluster1State)

      // Switch to cluster-2
      const cluster2Key = buildTableStateKey('cluster-2', 'pods', 'default')
      expect(store.get(cluster2Key)).toBeNull()

      // Return to cluster-1 - state should be preserved
      const restoredCluster1 = store.get(cluster1Key)
      expect(restoredCluster1?.sortColumnKey).toBe('name')
      expect(restoredCluster1?.sortDirection).toBe('asc')
    })

    test('should handle null sort column (default sort)', () => {
      const store = useTableStateStore()

      // User returns to default sort
      const key = buildTableStateKey('cluster-1', 'pods', 'default')
      const state: TableState = {
        focusedKey: null,
        selectedKeys: [],
        scrollTop: 0,
        sortColumnKey: null,
        sortDirection: 'asc',

      }
      store.save(key, state)

      const retrieved = store.get(key)
      expect(retrieved?.sortColumnKey).toBeNull()
      expect(retrieved?.sortDirection).toBe('asc')
    })
  })

  describe('Detail Page Navigation Flow', () => {
    test('should preserve state before navigating to detail page', () => {
      const store = useTableStateStore()

      // User has sorted table
      const key = buildTableStateKey('cluster-1', 'pods', 'default')
      const state: TableState = {
        focusedKey: 'nginx-pod',
        selectedKeys: ['nginx-pod'],
        scrollTop: 150,
        sortColumnKey: 'cpu',
        sortDirection: 'desc',

      }
      store.save(key, state)

      // Open detail page for a pod
      // Detail page navigates away (KeepAlive deactivates or route changes)
      // handleOpenDetail should have saved the state

      // Later, return from detail page
      const restoredState = store.get(key)
      expect(restoredState?.sortColumnKey).toBe('cpu')
      expect(restoredState?.sortDirection).toBe('desc')
      expect(restoredState?.focusedKey).toBe('nginx-pod')
    })

    test('should clear state after restoration', () => {
      const store = useTableStateStore()

      // Save state for detail navigation
      const key = buildTableStateKey('cluster-1', 'pods', 'default')
      const state: TableState = {
        focusedKey: 'nginx-pod',
        selectedKeys: [],
        scrollTop: 50,
        sortColumnKey: 'memory',
        sortDirection: 'asc',

      }
      store.save(key, state)

      // Restore (component does this in watcher with requestAnimationFrame)
      const restored = store.get(key)
      expect(restored).not.toBeNull()

      // Clear after restoration (component clears in restore watcher)
      store.clear(key)

      // Subsequent restoration attempts should not find state
      const afterClear = store.get(key)
      expect(afterClear).toBeNull()
    })
  })

  describe('Multiple Resource States', () => {
    test('should maintain independent state for different resources', () => {
      const store = useTableStateStore()

      // Set up states for multiple resources
      const podsKey = buildTableStateKey('cluster-1', 'pods', 'default')
      const deploymentsKey = buildTableStateKey('cluster-1', 'deployments', 'default')
      const servicesKey = buildTableStateKey('cluster-1', 'services', 'default')

      const podsState: TableState = {
        focusedKey: 'nginx',
        selectedKeys: [],
        scrollTop: 0,
        sortColumnKey: 'status',
        sortDirection: 'asc',

      }

      const deploymentsState: TableState = {
        focusedKey: 'nginx-deploy',
        selectedKeys: [],
        scrollTop: 0,
        sortColumnKey: 'replicas',
        sortDirection: 'desc',

      }

      const servicesState: TableState = {
        focusedKey: 'my-service',
        selectedKeys: [],
        scrollTop: 0,
        sortColumnKey: 'type',
        sortDirection: 'asc',

      }

      store.save(podsKey, podsState)
      store.save(deploymentsKey, deploymentsState)
      store.save(servicesKey, servicesState)

      // Verify each maintains independent state
      expect(store.get(podsKey)?.sortColumnKey).toBe('status')
      expect(store.get(deploymentsKey)?.sortColumnKey).toBe('replicas')
      expect(store.get(servicesKey)?.sortColumnKey).toBe('type')

      // Clear one should not affect others
      store.clear(podsKey)
      expect(store.get(podsKey)).toBeNull()
      expect(store.get(deploymentsKey)?.sortColumnKey).toBe('replicas')
      expect(store.get(servicesKey)?.sortColumnKey).toBe('type')
    })

    test('should handle same resource type in different namespaces', () => {
      const store = useTableStateStore()

      const defaultKey = buildTableStateKey('cluster-1', 'pods', 'default')
      const kubeSystemKey = buildTableStateKey('cluster-1', 'pods', 'kube-system')

      const defaultState: TableState = {
        focusedKey: null,
        selectedKeys: [],
        scrollTop: 0,
        sortColumnKey: 'name',
        sortDirection: 'asc',

      }

      const kubeSystemState: TableState = {
        focusedKey: null,
        selectedKeys: [],
        scrollTop: 0,
        sortColumnKey: 'age',
        sortDirection: 'desc',

      }

      store.save(defaultKey, defaultState)
      store.save(kubeSystemKey, kubeSystemState)

      // Each namespace maintains its own sort state
      expect(store.get(defaultKey)?.sortColumnKey).toBe('name')
      expect(store.get(kubeSystemKey)?.sortColumnKey).toBe('age')
      expect(store.get(kubeSystemKey)?.sortDirection).toBe('desc')
    })
  })

  describe('Edge Cases', () => {
    test('should handle empty selected names', () => {
      const store = useTableStateStore()
      const key = buildTableStateKey('cluster-1', 'pods', 'default')
      const state: TableState = {
        focusedKey: null,
        selectedKeys: [],
        scrollTop: 0,
        sortColumnKey: 'name',
        sortDirection: 'asc',

      }

      store.save(key, state)
      const retrieved = store.get(key)

      expect(retrieved?.selectedKeys).toEqual([])
      expect(retrieved?.focusedKey).toBeNull()
    })

    test('should handle null focused name', () => {
      const store = useTableStateStore()
      const key = buildTableStateKey('cluster-1', 'pods', 'default')
      const state: TableState = {
        focusedKey: null,
        selectedKeys: ['pod-1', 'pod-2'],
        scrollTop: 200,
        sortColumnKey: 'memory',
        sortDirection: 'desc',

      }

      store.save(key, state)
      const retrieved = store.get(key)

      expect(retrieved?.focusedKey).toBeNull()
      expect(retrieved?.selectedKeys).toEqual(['pod-1', 'pod-2'])
    })

    test('should handle large scroll position', () => {
      const store = useTableStateStore()
      const key = buildTableStateKey('cluster-1', 'pods', 'default')
      const largeScroll = 10000
      const state: TableState = {
        focusedKey: null,
        selectedKeys: [],
        scrollTop: largeScroll,
        sortColumnKey: 'name',
        sortDirection: 'asc',

      }

      store.save(key, state)
      const retrieved = store.get(key)

      expect(retrieved?.scrollTop).toBe(largeScroll)
    })

    test('should handle ascending and descending sort directions', () => {
      const store = useTableStateStore()
      const ascKey = buildTableStateKey('cluster-1', 'pods', 'default')
      const descKey = buildTableStateKey('cluster-1', 'deployments', 'default')

      const ascState: TableState = {
        focusedKey: null,
        selectedKeys: [],
        scrollTop: 0,
        sortColumnKey: 'name',
        sortDirection: 'asc',

      }

      const descState: TableState = {
        focusedKey: null,
        selectedKeys: [],
        scrollTop: 0,
        sortColumnKey: 'name',
        sortDirection: 'desc',

      }

      store.save(ascKey, ascState)
      store.save(descKey, descState)

      expect(store.get(ascKey)?.sortDirection).toBe('asc')
      expect(store.get(descKey)?.sortDirection).toBe('desc')
    })
  })
})
