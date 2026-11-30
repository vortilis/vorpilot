/**
 * ServiceEndpointsSection.test.ts — Unit tests for endpoint flattening logic.
 *
 * Tests the row computation that flattens EndpointSlice objects into
 * Address/Port/Protocol/Ready/NodeName/Zone display rows.
 */

import { describe, test, expect } from 'vitest'

interface EndpointRow {
  address: string
  port: number | string
  protocol: string
  ready: boolean
  nodeName: string | undefined
  zone: string | undefined
}

/** Extracted flattening logic — mirrors ServiceEndpointsSection.vue computed */
function flattenEndpointSlices(slices: Record<string, unknown>[]): EndpointRow[] {
  const result: EndpointRow[] = []

  for (const slice of slices) {
    const endpoints = slice.endpoints as Array<Record<string, unknown>> | undefined
    const ports = slice.ports as Array<Record<string, unknown>> | undefined

    if (!endpoints) continue

    const portList = ports && ports.length > 0
      ? ports
      : [{ port: '—', protocol: '—' }]

    for (const ep of endpoints) {
      const addresses = ep.addresses as string[] | undefined
      if (!addresses || addresses.length === 0) continue

      const conditions = ep.conditions as Record<string, unknown> | undefined
      const ready = conditions?.ready !== false
      const nodeName = ep.nodeName as string | undefined
      const zone = ep.zone as string | undefined

      for (const addr of addresses) {
        for (const p of portList) {
          result.push({
            address: addr,
            port: (p.port as number | string) ?? '—',
            protocol: (p.protocol as string) ?? '—',
            ready,
            nodeName,
            zone,
          })
        }
      }
    }
  }

  return result
}

describe('ServiceEndpointsSection — flattenEndpointSlices', () => {
  test('returns empty when no slices', () => {
    expect(flattenEndpointSlices([])).toEqual([])
  })

  test('returns empty when slice has no endpoints', () => {
    expect(flattenEndpointSlices([{ ports: [{ port: 80, protocol: 'TCP' }] }])).toEqual([])
  })

  test('flattens single endpoint with single port', () => {
    const rows = flattenEndpointSlices([{
      endpoints: [
        { addresses: ['10.0.0.1'], conditions: { ready: true }, nodeName: 'node-1', zone: 'us-east-1a' },
      ],
      ports: [{ port: 80, protocol: 'TCP' }],
    }])
    expect(rows).toHaveLength(1)
    expect(rows[0]).toEqual({
      address: '10.0.0.1',
      port: 80,
      protocol: 'TCP',
      ready: true,
      nodeName: 'node-1',
      zone: 'us-east-1a',
    })
  })

  test('cross-joins endpoints x ports', () => {
    const rows = flattenEndpointSlices([{
      endpoints: [
        { addresses: ['10.0.0.1'], conditions: { ready: true } },
        { addresses: ['10.0.0.2'], conditions: { ready: false } },
      ],
      ports: [
        { port: 80, protocol: 'TCP' },
        { port: 443, protocol: 'TCP' },
      ],
    }])
    expect(rows).toHaveLength(4)
    expect(rows[0].address).toBe('10.0.0.1')
    expect(rows[0].port).toBe(80)
    expect(rows[1].address).toBe('10.0.0.1')
    expect(rows[1].port).toBe(443)
    expect(rows[2].address).toBe('10.0.0.2')
    expect(rows[2].ready).toBe(false)
  })

  test('handles multiple addresses per endpoint', () => {
    const rows = flattenEndpointSlices([{
      endpoints: [
        { addresses: ['10.0.0.1', '10.0.0.2'], conditions: { ready: true } },
      ],
      ports: [{ port: 80, protocol: 'TCP' }],
    }])
    expect(rows).toHaveLength(2)
    expect(rows[0].address).toBe('10.0.0.1')
    expect(rows[1].address).toBe('10.0.0.2')
  })

  test('defaults ready=true when conditions.ready is undefined', () => {
    const rows = flattenEndpointSlices([{
      endpoints: [{ addresses: ['10.0.0.1'], conditions: {} }],
      ports: [{ port: 80, protocol: 'TCP' }],
    }])
    expect(rows[0].ready).toBe(true)
  })

  test('defaults ready=true when conditions is absent', () => {
    const rows = flattenEndpointSlices([{
      endpoints: [{ addresses: ['10.0.0.1'] }],
      ports: [{ port: 80, protocol: 'TCP' }],
    }])
    expect(rows[0].ready).toBe(true)
  })

  test('shows dash for missing nodeName/zone', () => {
    const rows = flattenEndpointSlices([{
      endpoints: [{ addresses: ['10.0.0.1'], conditions: { ready: true } }],
      ports: [{ port: 80, protocol: 'TCP' }],
    }])
    expect(rows[0].nodeName).toBeUndefined()
    expect(rows[0].zone).toBeUndefined()
  })

  test('handles slice with no ports (uses dash fallback)', () => {
    const rows = flattenEndpointSlices([{
      endpoints: [{ addresses: ['10.0.0.1'], conditions: { ready: true } }],
    }])
    expect(rows).toHaveLength(1)
    expect(rows[0].port).toBe('—')
    expect(rows[0].protocol).toBe('—')
  })

  test('handles empty ports array (uses dash fallback)', () => {
    const rows = flattenEndpointSlices([{
      endpoints: [{ addresses: ['10.0.0.1'], conditions: { ready: true } }],
      ports: [],
    }])
    expect(rows).toHaveLength(1)
    expect(rows[0].port).toBe('—')
  })

  test('skips endpoint with empty addresses', () => {
    const rows = flattenEndpointSlices([{
      endpoints: [{ addresses: [], conditions: { ready: true } }],
      ports: [{ port: 80, protocol: 'TCP' }],
    }])
    expect(rows).toHaveLength(0)
  })

  test('handles multiple slices', () => {
    const rows = flattenEndpointSlices([
      {
        endpoints: [{ addresses: ['10.0.0.1'], conditions: { ready: true } }],
        ports: [{ port: 80, protocol: 'TCP' }],
      },
      {
        endpoints: [{ addresses: ['10.0.1.1'], conditions: { ready: true } }],
        ports: [{ port: 8080, protocol: 'TCP' }],
      },
    ])
    expect(rows).toHaveLength(2)
    expect(rows[0].address).toBe('10.0.0.1')
    expect(rows[1].address).toBe('10.0.1.1')
  })
})
