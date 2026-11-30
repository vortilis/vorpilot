/**
 * EndpointSliceSection.test.ts - Unit tests for EndpointSlice parsing logic
 *
 * Tests the endpoint/port extraction that EndpointSliceSection.vue uses.
 * Mirrors the component's computed logic for parsing root-level fields.
 */

import { describe, test, expect } from 'vitest'

interface SlicePort {
  name?: string
  port: number
  protocol?: string
}
interface SliceEndpoint {
  addresses?: string[]
  conditions?: { ready?: boolean; serving?: boolean; terminating?: boolean }
  hostname?: string
  nodeName?: string
  zone?: string
}

function parseEndpointSlice(resource: Record<string, unknown>) {
  const addressType = resource.addressType as string | undefined
  const ports = Array.isArray(resource.ports) ? (resource.ports as SlicePort[]) : []
  const endpoints = Array.isArray(resource.endpoints) ? (resource.endpoints as SliceEndpoint[]) : []
  return { addressType, ports, endpoints }
}

describe('EndpointSliceSection — parsing', () => {
  test('addressType chip rendered', () => {
    const { addressType } = parseEndpointSlice({ addressType: 'IPv4', endpoints: [] })
    expect(addressType).toBe('IPv4')
  })

  test('endpoints with conditions shown', () => {
    const resource = {
      addressType: 'IPv4',
      endpoints: [
        {
          addresses: ['10.0.0.1'],
          conditions: { ready: true },
          hostname: 'host1',
          nodeName: 'node1',
          zone: 'us-east-1a',
        },
      ],
      ports: [{ name: 'http', port: 80, protocol: 'TCP' }],
    }
    const { endpoints, ports } = parseEndpointSlice(resource)
    expect(endpoints).toHaveLength(1)
    expect(endpoints[0].conditions?.ready).toBe(true)
    expect(endpoints[0].hostname).toBe('host1')
    expect(endpoints[0].nodeName).toBe('node1')
    expect(endpoints[0].zone).toBe('us-east-1a')
    expect(ports).toHaveLength(1)
  })

  test('missing hostname/zone returns undefined', () => {
    const resource = {
      addressType: 'IPv4',
      endpoints: [{ addresses: ['10.0.0.1'] }],
    }
    const { endpoints } = parseEndpointSlice(resource)
    expect(endpoints[0].hostname).toBeUndefined()
    expect(endpoints[0].zone).toBeUndefined()
  })

  test('empty endpoints returns empty array', () => {
    const { endpoints } = parseEndpointSlice({})
    expect(endpoints).toEqual([])
  })

  test('multiple endpoints parsed correctly', () => {
    const resource = {
      endpoints: [
        { addresses: ['10.0.0.1'], conditions: { ready: true } },
        { addresses: ['10.0.0.2'], conditions: { ready: false } },
      ],
    }
    const { endpoints } = parseEndpointSlice(resource)
    expect(endpoints).toHaveLength(2)
    expect(endpoints[1].conditions?.ready).toBe(false)
  })
})
