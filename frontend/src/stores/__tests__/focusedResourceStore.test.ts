import { describe, test, expect } from 'vitest'
import { useFocusedResourceStore } from '../focusedResourceStore'
import type { ResourceRow } from '@/services/adapters/types'

describe('focusedResourceStore', () => {

  describe('initial state', () => {
    test('should have null resource initially', () => {
      const store = useFocusedResourceStore()
      expect(store.resource).toBeNull()
      expect(store.resourceType).toBeNull()
    })

    test('should have isEnabled true by default', () => {
      const store = useFocusedResourceStore()
      expect(store.isEnabled).toBe(true)
    })
  })

  describe('setFocused', () => {
    test('should set resource from ResourceRow', () => {
      const store = useFocusedResourceStore()
      const row: ResourceRow = {
        uid: 'pod-123',
        name: 'nginx-pod',
        namespace: 'default',
        cells: ['nginx-pod', 'default', 'Running'],
        structuredData: {
          labels: { app: 'nginx', env: 'prod' },
        },
        creationTimestamp: new Date('2026-01-01T00:00:00Z'),
      }

      store.setFocused(row, 'pods')

      expect(store.resource).not.toBeNull()
      expect(store.resource?.name).toBe('nginx-pod')
      expect(store.resource?.namespace).toBe('default')
      expect(store.resource?.labels).toEqual({ app: 'nginx', env: 'prod' })
      expect(store.resourceType).toBe('pods')
    })

    test('should extract pod status from structuredData', () => {
      const store = useFocusedResourceStore()
      const row: ResourceRow = {
        uid: 'pod-456',
        name: 'web-pod',
        namespace: 'default',
        cells: [],
        structuredData: {
          labels: { app: 'web' },
          status: {
            phase: 'Running',
            podIP: '10.0.0.5',
            containerStatuses: [
              { name: 'web', ready: true, restartCount: 2 },
            ],
          },
        },
      }

      store.setFocused(row, 'pods')

      expect(store.resource?.podStatus?.phase).toBe('Running')
      expect(store.resource?.podStatus?.podIP).toBe('10.0.0.5')
      expect(store.resource?.podStatus?.containerStatuses).toHaveLength(1)
      expect(store.resource?.podStatus?.containerStatuses?.[0].restartCount).toBe(2)
    })

    test('should extract node taints from structuredData', () => {
      const store = useFocusedResourceStore()
      const row: ResourceRow = {
        uid: 'node-789',
        name: 'worker-1',
        cells: [],
        structuredData: {
          labels: { 'kubernetes.io/hostname': 'worker-1' },
          taints: [
            { key: 'node.kubernetes.io/disk-pressure', effect: 'NoSchedule' },
          ],
        },
      }

      store.setFocused(row, 'nodes')

      expect(store.resource?.taints).toHaveLength(1)
      expect(store.resource?.taints?.[0].key).toBe('node.kubernetes.io/disk-pressure')
      expect(store.resource?.taints?.[0].effect).toBe('NoSchedule')
    })

    test('should extract service endpoints from structuredData', () => {
      const store = useFocusedResourceStore()
      const row: ResourceRow = {
        uid: 'svc-abc',
        name: 'my-service',
        namespace: 'default',
        cells: [],
        structuredData: {
          labels: { app: 'my-app' },
          externalIPs: ['1.2.3.4'],
          selector: { app: 'my-app' },
          endpoints: [
            { ip: '10.0.0.1', port: 80, ready: true, podName: 'pod-1' },
            { ip: '10.0.0.2', port: 80, ready: false, podName: 'pod-2' },
          ],
        },
      }

      store.setFocused(row, 'services')

      expect(store.resource?.externalIPs).toEqual(['1.2.3.4'])
      expect(store.resource?.selector).toEqual({ app: 'my-app' })
      expect(store.resource?.endpoints).toHaveLength(2)
      expect(store.resource?.endpoints?.[0].ready).toBe(true)
      expect(store.resource?.endpoints?.[1].ready).toBe(false)
    })

    test('should handle ResourceRow without structuredData', () => {
      const store = useFocusedResourceStore()
      const row: ResourceRow = {
        uid: 'cm-123',
        name: 'my-config',
        namespace: 'default',
        cells: ['my-config', 'default'],
      }

      store.setFocused(row, 'configmaps')

      expect(store.resource).not.toBeNull()
      expect(store.resource?.name).toBe('my-config')
      expect(store.resource?.labels).toBeUndefined()
      expect(store.resourceType).toBe('configmaps')
    })

    test('should clear when called with null', () => {
      const store = useFocusedResourceStore()

      // First set a resource
      store.setFocused({
        uid: 'pod-123',
        name: 'nginx',
        cells: [],
      }, 'pods')
      expect(store.resource).not.toBeNull()

      // Then clear with null
      store.setFocused(null)
      expect(store.resource).toBeNull()
      expect(store.resourceType).toBeNull()
    })

    test('should use undefined resourceType if not provided', () => {
      const store = useFocusedResourceStore()
      const row: ResourceRow = {
        uid: 'test-1',
        name: 'test',
        cells: [],
      }

      store.setFocused(row)
      expect(store.resourceType).toBeNull()
    })
  })

  describe('clear', () => {
    test('should reset state to initial', () => {
      const store = useFocusedResourceStore()

      // Set some data first
      store.setFocused({
        uid: 'pod-123',
        name: 'nginx',
        namespace: 'default',
        cells: [],
        structuredData: { labels: { app: 'test' } },
      }, 'pods')

      expect(store.resource).not.toBeNull()
      expect(store.resourceType).toBe('pods')

      // Clear
      store.clear()

      expect(store.resource).toBeNull()
      expect(store.resourceType).toBeNull()
    })

    test('should be safe to call multiple times', () => {
      const store = useFocusedResourceStore()

      store.clear()
      store.clear()
      store.clear()

      expect(store.resource).toBeNull()
      expect(store.resourceType).toBeNull()
    })
  })

  describe('toggleEnabled', () => {
    test('should toggle from true to false', () => {
      const store = useFocusedResourceStore()
      expect(store.isEnabled).toBe(true)

      store.toggleEnabled()

      expect(store.isEnabled).toBe(false)
    })

    test('should toggle from false back to true', () => {
      const store = useFocusedResourceStore()

      store.toggleEnabled() // true -> false
      store.toggleEnabled() // false -> true

      expect(store.isEnabled).toBe(true)
    })

    test('should not affect resource or resourceType', () => {
      const store = useFocusedResourceStore()

      store.setFocused({
        uid: 'pod-1',
        name: 'nginx',
        cells: [],
      }, 'pods')

      store.toggleEnabled()

      expect(store.resource?.name).toBe('nginx')
      expect(store.resourceType).toBe('pods')
    })
  })
})
