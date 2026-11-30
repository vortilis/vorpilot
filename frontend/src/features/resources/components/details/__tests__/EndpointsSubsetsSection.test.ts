/**
 * EndpointsSubsetsSection.test.ts - Unit tests for Endpoints subset parsing logic
 *
 * Tests the subset extraction and structure that EndpointsSubsetsSection.vue uses.
 * Mirrors the component's computed logic for subset parsing.
 */

import { describe, test, expect } from 'vitest'

// Mirror the component's parse logic for direct testing
interface EndpointAddress {
  ip: string
  nodeName?: string
  targetRef?: { kind: string; name: string }
}
interface EndpointPort {
  name?: string
  port: number
  protocol?: string
}
interface EndpointSubset {
  addresses?: EndpointAddress[]
  notReadyAddresses?: EndpointAddress[]
  ports?: EndpointPort[]
}

function parseSubsets(resource: Record<string, unknown>): EndpointSubset[] {
  const raw = resource.subsets
  return Array.isArray(raw) ? (raw as EndpointSubset[]) : []
}

describe('EndpointsSubsetsSection — parseSubsets', () => {
  test('empty subsets returns empty array', () => {
    expect(parseSubsets({ subsets: [] })).toEqual([])
  })

  test('absent subsets returns empty array', () => {
    expect(parseSubsets({})).toEqual([])
  })

  test('one subset with two addresses and one port', () => {
    const resource = {
      subsets: [{
        addresses: [
          { ip: '10.0.0.1', nodeName: 'node1', targetRef: { kind: 'Pod', name: 'pod-a' } },
          { ip: '10.0.0.2', nodeName: 'node2' },
        ],
        ports: [{ name: 'http', port: 80, protocol: 'TCP' }],
      }],
    }
    const subsets = parseSubsets(resource)
    expect(subsets).toHaveLength(1)
    expect(subsets[0].addresses).toHaveLength(2)
    expect(subsets[0].ports).toHaveLength(1)
    expect(subsets[0].addresses![0].ip).toBe('10.0.0.1')
    expect(subsets[0].addresses![0].targetRef?.kind).toBe('Pod')
  })

  test('notReadyAddresses are present but not shown in addresses', () => {
    const resource = {
      subsets: [{
        addresses: [{ ip: '10.0.0.1' }],
        notReadyAddresses: [{ ip: '10.0.0.99' }],
        ports: [{ port: 80 }],
      }],
    }
    const subsets = parseSubsets(resource)
    // notReadyAddresses exist in data but component only renders addresses
    expect(subsets[0].addresses).toHaveLength(1)
    expect(subsets[0].notReadyAddresses).toHaveLength(1)
  })

  test('missing nodeName and targetRef produce undefined', () => {
    const resource = {
      subsets: [{
        addresses: [{ ip: '10.0.0.5' }],
        ports: [],
      }],
    }
    const subsets = parseSubsets(resource)
    expect(subsets[0].addresses![0].nodeName).toBeUndefined()
    expect(subsets[0].addresses![0].targetRef).toBeUndefined()
  })
})
