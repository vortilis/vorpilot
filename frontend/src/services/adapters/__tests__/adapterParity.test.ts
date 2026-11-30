/**
 * adapterParity.test.ts -- Field parity tests for gRPC-Web adapter listResources.
 * Ensures the adapter forwards all request fields from ListResourcesRequest.
 * Catches hardcoded or missing field mappings (like a dropped labelSelector).
 */

import { describe, test, expect, vi } from 'vitest'

import { listResources as grpcListResources } from '../grpcWeb-actions'
import type { ListResourcesRequest } from '../types-actions'

describe('Adapter Field Parity', () => {
  describe('listResources -- gRPC-Web', () => {
    const fullRequest: ListResourcesRequest = {
      clusterId: 'test-cluster',
      namespace: 'default',
      resourceType: 'pods',
      labelSelector: 'app=nginx,tier=frontend',
      limit: 100,
      continueToken: 'abc123',
    }

    test('forwards all fields from request including labelSelector', async () => {
      const mockClient = {
        listResources: vi.fn().mockResolvedValue({
          objects: [],
          continueToken: '',
        }),
      }

      await grpcListResources(mockClient as any, fullRequest)

      const callArg = mockClient.listResources.mock.calls[0][0]
      expect(callArg.selector.labelSelector).toBe('app=nginx,tier=frontend')
      expect(callArg.selector.clusterId).toBe('test-cluster')
      expect(callArg.selector.namespace).toBe('default')
      expect(callArg.selector.resourceType).toBe('pods')
      expect(callArg.limit).toBe(BigInt(100))
      expect(callArg.continueToken).toBe('abc123')
    })

    test('defaults optional fields to safe values when not provided', async () => {
      const minimalRequest: ListResourcesRequest = {
        clusterId: 'c1',
        namespace: 'ns',
        resourceType: 'pods',
      }

      const mockClient = {
        listResources: vi.fn().mockResolvedValue({
          objects: [],
          continueToken: '',
        }),
      }

      await grpcListResources(mockClient as any, minimalRequest)

      const callArg = mockClient.listResources.mock.calls[0][0]
      expect(callArg.selector.labelSelector).toBe('')
      expect(callArg.limit).toBe(BigInt(0))
      expect(callArg.continueToken).toBe('')
    })
  })
})
