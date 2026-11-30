/**
 * healthAggregation-network.test.ts — Unit tests for network analysis functions.
 * Tests cover: analyzeServiceEndpoints, analyzeIngressHealth, analyzeNetworkPolicies.
 */
import { describe, test, expect } from 'vitest'
import {
  analyzeServiceEndpoints,
  analyzeIngressHealth,
  analyzeNetworkPolicies,
} from '../healthAggregation'
import type { ResourceRow } from '@/services/adapters/types-core'
import { makeService, makeIngress, makeNetpol } from './healthAggregation-helpers'

// ============================================================
// analyzeServiceEndpoints
// ============================================================

describe('analyzeServiceEndpoints', () => {
  test('empty input → empty output', () => {
    expect(analyzeServiceEndpoints([])).toEqual([])
  })

  test('all healthy services (all endpoints ready) → empty output', () => {
    const rows: ResourceRow[] = [
      makeService({
        name: 'healthy-svc',
        structuredData: {
          selector: { app: 'web' },
          endpoints: [
            { ip: '10.1.1.1', port: 8080, ready: true },
            { ip: '10.1.1.2', port: 8080, ready: true },
          ],
        },
      }),
    ]
    expect(analyzeServiceEndpoints(rows)).toEqual([])
  })

  test('dead service (all endpoints not ready) → severity dead, readyPercent 0', () => {
    const rows: ResourceRow[] = [
      makeService({
        name: 'dead-svc',
        structuredData: {
          selector: { app: 'broken' },
          endpoints: [
            { ip: '10.1.1.1', port: 8080, ready: false },
            { ip: '10.1.1.2', port: 8080, ready: false },
          ],
        },
      }),
    ]
    const result = analyzeServiceEndpoints(rows)
    expect(result).toHaveLength(1)
    expect(result[0].name).toBe('dead-svc')
    expect(result[0].severity).toBe('dead')
    expect(result[0].readyEndpoints).toBe(0)
    expect(result[0].totalEndpoints).toBe(2)
    expect(result[0].readyPercent).toBe(0)
  })

  test('no-backends service (selector, zero endpoints) → severity no-backends, readyPercent 0', () => {
    const rows: ResourceRow[] = [
      makeService({
        name: 'no-backends-svc',
        structuredData: {
          selector: { app: 'nonexistent' },
          endpoints: [],
        },
      }),
    ]
    const result = analyzeServiceEndpoints(rows)
    expect(result).toHaveLength(1)
    expect(result[0].name).toBe('no-backends-svc')
    expect(result[0].severity).toBe('no-backends')
    expect(result[0].readyEndpoints).toBe(0)
    expect(result[0].totalEndpoints).toBe(0)
    expect(result[0].readyPercent).toBe(0)
  })

  test('degraded service (partial readiness) → severity degraded, correct readyPercent', () => {
    const rows: ResourceRow[] = [
      makeService({
        name: 'degraded-svc',
        structuredData: {
          selector: { app: 'partial' },
          endpoints: [
            { ip: '10.1.1.1', port: 8080, ready: true },
            { ip: '10.1.1.2', port: 8080, ready: false },
            { ip: '10.1.1.3', port: 8080, ready: false },
          ],
        },
      }),
    ]
    const result = analyzeServiceEndpoints(rows)
    expect(result).toHaveLength(1)
    expect(result[0].name).toBe('degraded-svc')
    expect(result[0].severity).toBe('degraded')
    expect(result[0].readyEndpoints).toBe(1)
    expect(result[0].totalEndpoints).toBe(3)
    expect(result[0].readyPercent).toBe(33) // 1/3 ≈ 33%
  })

  test('service without selector (ExternalName) → excluded from results', () => {
    const rows: ResourceRow[] = [
      makeService({
        name: 'external-svc',
        structuredData: {
          // no selector
          endpoints: [],
        },
      }),
    ]
    expect(analyzeServiceEndpoints(rows)).toEqual([])
  })

  test('service without structuredData → excluded from results', () => {
    const rows: ResourceRow[] = [
      {
        uid: 'uid',
        name: 'no-struct',
        namespace: 'default',
        cells: [],
        // no structuredData
      },
    ]
    expect(analyzeServiceEndpoints(rows)).toEqual([])
  })

  test('mixed services → correct filtering and sort order', () => {
    const rows: ResourceRow[] = [
      // healthy (excluded)
      makeService({
        name: 'healthy',
        structuredData: {
          selector: { app: 'ok' },
          endpoints: [{ ip: '10.1.1.1', port: 8080, ready: true }],
        },
      }),
      // dead
      makeService({
        name: 'dead-1',
        structuredData: {
          selector: { app: 'dead' },
          endpoints: [
            { ip: '10.1.1.1', port: 8080, ready: false },
            { ip: '10.1.1.2', port: 8080, ready: false },
          ],
        },
      }),
      // no-backends
      makeService({
        name: 'no-backends-1',
        structuredData: {
          selector: { app: 'none' },
          endpoints: [],
        },
      }),
      // degraded
      makeService({
        name: 'degraded-1',
        structuredData: {
          selector: { app: 'partial' },
          endpoints: [
            { ip: '10.1.1.1', port: 8080, ready: true },
            { ip: '10.1.1.2', port: 8080, ready: false },
          ],
        },
      }),
      // no selector (excluded)
      {
        uid: 'uid',
        name: 'external',
        namespace: 'default',
        cells: [],
        structuredData: { endpoints: [] },
      } as ResourceRow,
    ]
    const result = analyzeServiceEndpoints(rows)
    expect(result).toHaveLength(3)
    expect(result[0].name).toBe('dead-1')
    expect(result[1].name).toBe('no-backends-1')
    expect(result[2].name).toBe('degraded-1')
  })

  test('sort order: dead before no-backends before degraded', () => {
    const rows: ResourceRow[] = [
      // no-backends first in input
      makeService({
        name: 'no-backends',
        structuredData: { selector: { app: 'none' }, endpoints: [] },
      }),
      // dead second
      makeService({
        name: 'dead',
        structuredData: {
          selector: { app: 'dead' },
          endpoints: [{ ip: '10.1.1.1', port: 8080, ready: false }],
        },
      }),
      // degraded third
      makeService({
        name: 'degraded',
        structuredData: {
          selector: { app: 'partial' },
          endpoints: [
            { ip: '10.1.1.1', port: 8080, ready: true },
            { ip: '10.1.1.2', port: 8080, ready: false },
          ],
        },
      }),
    ]
    const result = analyzeServiceEndpoints(rows)
    expect(result.map(r => r.name)).toEqual(['dead', 'no-backends', 'degraded'])
  })

  test('within degraded, sorted by readyPercent ascending', () => {
    const rows: ResourceRow[] = [
      makeService({
        name: 'degraded-50',
        structuredData: {
          selector: { app: 'half' },
          endpoints: [
            { ip: '10.1.1.1', port: 8080, ready: true },
            { ip: '10.1.1.2', port: 8080, ready: false },
          ],
        },
      }),
      makeService({
        name: 'degraded-25',
        structuredData: {
          selector: { app: 'quarter' },
          endpoints: [
            { ip: '10.1.1.1', port: 8080, ready: true },
            { ip: '10.1.1.2', port: 8080, ready: false },
            { ip: '10.1.1.3', port: 8080, ready: false },
            { ip: '10.1.1.4', port: 8080, ready: false },
          ],
        },
      }),
      makeService({
        name: 'degraded-75',
        structuredData: {
          selector: { app: 'mostly' },
          endpoints: [
            { ip: '10.1.1.1', port: 8080, ready: true },
            { ip: '10.1.1.2', port: 8080, ready: true },
            { ip: '10.1.1.3', port: 8080, ready: true },
            { ip: '10.1.1.4', port: 8080, ready: false },
          ],
        },
      }),
    ]
    const result = analyzeServiceEndpoints(rows)
    expect(result).toHaveLength(3)
    expect(result[0].name).toBe('degraded-25')
    expect(result[1].name).toBe('degraded-50')
    expect(result[2].name).toBe('degraded-75')
    expect(result[0].readyPercent).toBe(25)
    expect(result[1].readyPercent).toBe(50)
    expect(result[2].readyPercent).toBe(75)
  })

  test('namespace handling — uses row.namespace or empty string', () => {
    const rows: ResourceRow[] = [
      makeService({
        name: 'svc-with-ns',
        namespace: 'prod',
        structuredData: {
          selector: { app: 'web' },
          endpoints: [{ ip: '10.1.1.1', port: 8080, ready: false }],
        },
      }),
      makeService({
        name: 'svc-no-ns',
        namespace: undefined,
        structuredData: {
          selector: { app: 'web' },
          endpoints: [{ ip: '10.1.1.1', port: 8080, ready: false }],
        },
      }),
    ]
    const result = analyzeServiceEndpoints(rows)
    expect(result).toHaveLength(2)
    expect(result[0].namespace).toBe('prod')
    expect(result[1].namespace).toBe('')
  })

  test('readyPercent rounding — 1/3 → 33%, 2/3 → 67%, 1/2 → 50%', () => {
    const rows: ResourceRow[] = [
      makeService({
        name: 'one-third',
        structuredData: {
          selector: { app: 'a' },
          endpoints: [
            { ip: '10.1.1.1', port: 8080, ready: true },
            { ip: '10.1.1.2', port: 8080, ready: false },
            { ip: '10.1.1.3', port: 8080, ready: false },
          ],
        },
      }),
      makeService({
        name: 'two-thirds',
        structuredData: {
          selector: { app: 'b' },
          endpoints: [
            { ip: '10.1.1.1', port: 8080, ready: true },
            { ip: '10.1.1.2', port: 8080, ready: true },
            { ip: '10.1.1.3', port: 8080, ready: false },
          ],
        },
      }),
    ]
    const result = analyzeServiceEndpoints(rows)
    expect(result[0].readyPercent).toBe(33) // 1/3 = 0.333... → 33
    expect(result[1].readyPercent).toBe(67) // 2/3 = 0.666... → 67
  })
})

// ============================================================
// analyzeIngressHealth
// ============================================================

describe('analyzeIngressHealth', () => {
  test('empty input → empty output', () => {
    expect(analyzeIngressHealth([])).toEqual([])
  })

  test('healthy ingress (address + backends + TLS) → excluded from results', () => {
    const rows: ResourceRow[] = [
      makeIngress({
        name: 'healthy-ing',
        structuredData: {
          addresses: ['192.168.1.10'],
          backends: [{ host: 'api.example.com', serviceName: 'api', servicePort: '8080' }],
          hasTLS: true,
        },
      }),
    ]
    expect(analyzeIngressHealth(rows)).toEqual([])
  })

  test('healthy ingress (defaultBackend only, no named hosts) → excluded even without TLS', () => {
    const rows: ResourceRow[] = [
      makeIngress({
        name: 'default-backend-ing',
        structuredData: {
          addresses: ['192.168.1.10'],
          backends: [{ host: '', serviceName: 'default', servicePort: '8080' }],
        },
      }),
    ]
    expect(analyzeIngressHealth(rows)).toEqual([])
  })

  test('no-address → addresses absent', () => {
    const rows: ResourceRow[] = [
      makeIngress({
        name: 'pending-ing',
        structuredData: {
          backends: [{ host: 'api.example.com', serviceName: 'api', servicePort: '8080' }],
          hasTLS: true,
        },
      }),
    ]
    const result = analyzeIngressHealth(rows)
    expect(result).toHaveLength(1)
    expect(result[0].severity).toBe('no-address')
    expect(result[0].addresses).toBe('')
  })

  test('no-address → addresses empty array', () => {
    const rows: ResourceRow[] = [
      makeIngress({
        name: 'pending-ing',
        structuredData: {
          addresses: [],
          backends: [{ host: 'api.example.com', serviceName: 'api', servicePort: '8080' }],
          hasTLS: true,
        },
      }),
    ]
    const result = analyzeIngressHealth(rows)
    expect(result).toHaveLength(1)
    expect(result[0].severity).toBe('no-address')
  })

  test('no-backends → backends absent', () => {
    const rows: ResourceRow[] = [
      makeIngress({
        name: 'no-routes-ing',
        structuredData: {
          addresses: ['192.168.1.10'],
          hasTLS: true,
        },
      }),
    ]
    const result = analyzeIngressHealth(rows)
    expect(result).toHaveLength(1)
    expect(result[0].severity).toBe('no-backends')
  })

  test('no-backends → backends empty array', () => {
    const rows: ResourceRow[] = [
      makeIngress({
        name: 'no-routes-ing',
        structuredData: {
          addresses: ['192.168.1.10'],
          backends: [],
          hasTLS: true,
        },
      }),
    ]
    const result = analyzeIngressHealth(rows)
    expect(result).toHaveLength(1)
    expect(result[0].severity).toBe('no-backends')
  })

  test('no-tls → has address, backends with named hosts, hasTLS absent', () => {
    const rows: ResourceRow[] = [
      makeIngress({
        name: 'insecure-ing',
        structuredData: {
          addresses: ['192.168.1.10'],
          backends: [
            { host: 'api.example.com', serviceName: 'api', servicePort: '8080' },
            { host: 'web.example.com', serviceName: 'web', servicePort: '80' },
          ],
        },
      }),
    ]
    const result = analyzeIngressHealth(rows)
    expect(result).toHaveLength(1)
    expect(result[0].severity).toBe('no-tls')
    expect(result[0].hosts).toBe('api.example.com, web.example.com')
  })

  test('no-tls → skipped when hasTLS present', () => {
    const rows: ResourceRow[] = [
      makeIngress({
        name: 'secure-ing',
        structuredData: {
          addresses: ['192.168.1.10'],
          backends: [{ host: 'api.example.com', serviceName: 'api', servicePort: '8080' }],
          hasTLS: true,
        },
      }),
    ]
    expect(analyzeIngressHealth(rows)).toEqual([])
  })

  test('no-tls → skipped when only defaultBackend (no named hosts)', () => {
    const rows: ResourceRow[] = [
      makeIngress({
        name: 'default-ing',
        structuredData: {
          addresses: ['192.168.1.10'],
          backends: [{ host: '', serviceName: 'default', servicePort: '8080' }],
        },
      }),
    ]
    expect(analyzeIngressHealth(rows)).toEqual([])
  })

  test('worst-pick: missing address over missing backends', () => {
    const rows: ResourceRow[] = [
      makeIngress({
        name: 'both-issues',
        structuredData: { hasTLS: true },
      }),
    ]
    const result = analyzeIngressHealth(rows)
    expect(result).toHaveLength(1)
    expect(result[0].severity).toBe('no-address') // worst wins
  })

  test('worst-pick: missing backends over no-tls', () => {
    const rows: ResourceRow[] = [
      makeIngress({
        name: 'both-issues',
        structuredData: { addresses: ['192.168.1.10'] },
      }),
    ]
    const result = analyzeIngressHealth(rows)
    expect(result).toHaveLength(1)
    expect(result[0].severity).toBe('no-backends') // worst of remaining
  })

  test('sort order: no-address before no-backends before no-tls', () => {
    const rows: ResourceRow[] = [
      makeIngress({
        name: 'no-tls-ing',
        structuredData: {
          addresses: ['192.168.1.10'],
          backends: [{ host: 'example.com', serviceName: 'svc', servicePort: '80' }],
        },
      }),
      makeIngress({
        name: 'no-address-ing',
        structuredData: {
          backends: [{ host: 'example.com', serviceName: 'svc', servicePort: '80' }],
          hasTLS: true,
        },
      }),
      makeIngress({
        name: 'no-backends-ing',
        structuredData: {
          addresses: ['192.168.1.10'],
          hasTLS: true,
        },
      }),
    ]
    const result = analyzeIngressHealth(rows)
    expect(result.map(r => r.name)).toEqual(['no-address-ing', 'no-backends-ing', 'no-tls-ing'])
  })

  test('field mapping: hosts comma-joins non-empty hosts (skips empty-string host)', () => {
    const rows: ResourceRow[] = [
      makeIngress({
        name: 'mixed-hosts',
        structuredData: {
          addresses: ['192.168.1.10'],
          backends: [
            { host: 'api.example.com', serviceName: 'api', servicePort: '8080' },
            { host: '', serviceName: 'default', servicePort: '8080' },
            { host: 'web.example.com', serviceName: 'web', servicePort: '80' },
          ],
          hasTLS: true,
        },
      }),
    ]
    const result = analyzeIngressHealth(rows)
    expect(result).toHaveLength(0) // healthy (all good)

    // Now without TLS to trigger no-tls
    const rows2: ResourceRow[] = [
      makeIngress({
        name: 'mixed-hosts',
        structuredData: {
          addresses: ['192.168.1.10'],
          backends: [
            { host: 'api.example.com', serviceName: 'api', servicePort: '8080' },
            { host: '', serviceName: 'default', servicePort: '8080' },
            { host: 'web.example.com', serviceName: 'web', servicePort: '80' },
          ],
        },
      }),
    ]
    const result2 = analyzeIngressHealth(rows2)
    expect(result2).toHaveLength(1)
    expect(result2[0].hosts).toBe('api.example.com, web.example.com')
  })

  test('field mapping: addresses comma-joins sd.addresses', () => {
    const rows: ResourceRow[] = [
      makeIngress({
        name: 'multi-addr',
        structuredData: {
          addresses: ['192.168.1.10', '192.168.1.11', 'example-lb.cloud.com'],
          backends: [],
          hasTLS: true,
        },
      }),
    ]
    const result = analyzeIngressHealth(rows)
    expect(result).toHaveLength(1)
    expect(result[0].addresses).toBe('192.168.1.10, 192.168.1.11, example-lb.cloud.com')
  })

  test('field mapping: hasTLS false when absent, true when present', () => {
    const rows: ResourceRow[] = [
      makeIngress({
        name: 'no-tls-ing',
        structuredData: {
          addresses: ['192.168.1.10'],
          backends: [{ host: 'example.com', serviceName: 'svc', servicePort: '80' }],
        },
      }),
      makeIngress({
        name: 'with-tls-ing',
        structuredData: {
          addresses: ['192.168.1.10'],
          backends: [{ host: 'example.com', serviceName: 'svc', servicePort: '80' }],
          hasTLS: true,
        },
      }),
    ]
    const result = analyzeIngressHealth(rows)
    expect(result).toHaveLength(1)
    expect(result[0].name).toBe('no-tls-ing')
    expect(result[0].hasTLS).toBe(false)
  })

  test('namespace handling — uses row.namespace or empty string', () => {
    const rows: ResourceRow[] = [
      makeIngress({
        name: 'ing-with-ns',
        namespace: 'prod',
        structuredData: {
          backends: [{ host: 'example.com', serviceName: 'svc', servicePort: '80' }],
        },
      }),
      makeIngress({
        name: 'ing-no-ns',
        namespace: undefined,
        structuredData: {
          backends: [{ host: 'example.com', serviceName: 'svc', servicePort: '80' }],
        },
      }),
    ]
    const result = analyzeIngressHealth(rows)
    expect(result).toHaveLength(2)
    expect(result[0].namespace).toBe('prod')
    expect(result[1].namespace).toBe('')
  })

  test('no structuredData → skipped', () => {
    const rows: ResourceRow[] = [
      {
        uid: 'ing-uid',
        name: 'no-struct-ing',
        namespace: 'default',
        cells: [],
      },
    ]
    expect(analyzeIngressHealth(rows)).toEqual([])
  })
})

// ============================================================
// analyzeNetworkPolicies
// ============================================================

describe('analyzeNetworkPolicies', () => {
  test('empty input → empty output', () => {
    expect(analyzeNetworkPolicies([])).toEqual([])
  })

  test('policy with policyTypes absent, isSelectAll=false → excluded (unremarkable)', () => {
    const rows: ResourceRow[] = [
      makeNetpol({
        name: 'unremarkable-netpol',
        structuredData: {
          hasIngressRules: true,
          hasEgressRules: true,
          isSelectAll: false,
        },
      }),
    ]
    expect(analyzeNetworkPolicies(rows)).toEqual([])
  })

  test('policy with policyTypes=[Ingress], hasIngressRules=true, isSelectAll=false → excluded (not default-deny)', () => {
    const rows: ResourceRow[] = [
      makeNetpol({
        name: 'allow-ingress',
        structuredData: {
          policyTypes: ['Ingress'],
          hasIngressRules: true,
          hasEgressRules: false,
          isSelectAll: false,
        },
      }),
    ]
    expect(analyzeNetworkPolicies(rows)).toEqual([])
  })

  test('default-deny ingress → policyTypes=[Ingress], hasIngressRules=false', () => {
    const rows: ResourceRow[] = [
      makeNetpol({
        name: 'deny-ingress',
        structuredData: {
          policyTypes: ['Ingress'],
          hasIngressRules: false,
          hasEgressRules: true,
          isSelectAll: false,
        },
      }),
    ]
    const result = analyzeNetworkPolicies(rows)
    expect(result).toHaveLength(1)
    expect(result[0].isDefaultDenyIngress).toBe(true)
    expect(result[0].isDefaultDenyEgress).toBe(false)
  })

  test('default-deny egress → policyTypes=[Egress], hasEgressRules=false', () => {
    const rows: ResourceRow[] = [
      makeNetpol({
        name: 'deny-egress',
        structuredData: {
          policyTypes: ['Egress'],
          hasIngressRules: true,
          hasEgressRules: false,
          isSelectAll: false,
        },
      }),
    ]
    const result = analyzeNetworkPolicies(rows)
    expect(result).toHaveLength(1)
    expect(result[0].isDefaultDenyIngress).toBe(false)
    expect(result[0].isDefaultDenyEgress).toBe(true)
  })

  test('default-deny both → policyTypes=[Ingress,Egress], both rules false', () => {
    const rows: ResourceRow[] = [
      makeNetpol({
        name: 'deny-both',
        structuredData: {
          policyTypes: ['Ingress', 'Egress'],
          hasIngressRules: false,
          hasEgressRules: false,
          isSelectAll: false,
        },
      }),
    ]
    const result = analyzeNetworkPolicies(rows)
    expect(result).toHaveLength(1)
    expect(result[0].isDefaultDenyIngress).toBe(true)
    expect(result[0].isDefaultDenyEgress).toBe(true)
  })

  test('namespace-wide only (isSelectAll without default-deny)', () => {
    const rows: ResourceRow[] = [
      makeNetpol({
        name: 'namespace-wide',
        structuredData: {
          isSelectAll: true,
        },
      }),
    ]
    const result = analyzeNetworkPolicies(rows)
    expect(result).toHaveLength(1)
    expect(result[0].isSelectAll).toBe(true)
    expect(result[0].isDefaultDenyIngress).toBe(false)
    expect(result[0].isDefaultDenyEgress).toBe(false)
  })

  test('policyTypes optional chaining safety → policyTypes absent, hasIngressRules=false', () => {
    const rows: ResourceRow[] = [
      makeNetpol({
        name: 'no-policytypes',
        structuredData: {
          hasIngressRules: false,
          hasEgressRules: true,
          isSelectAll: false,
        },
      }),
    ]
    expect(analyzeNetworkPolicies(rows)).toEqual([])
  })

  test('sort order: deny-both first, then deny-ingress, then deny-egress, then isSelectAll-only', () => {
    const rows: ResourceRow[] = [
      makeNetpol({
        name: 'namespace-wide',
        structuredData: {
          isSelectAll: true,
          policyTypes: undefined,
        },
      }),
      makeNetpol({
        name: 'deny-egress',
        structuredData: {
          policyTypes: ['Egress'],
          hasEgressRules: false,
          hasIngressRules: true,
          isSelectAll: false,
        },
      }),
      makeNetpol({
        name: 'deny-both',
        structuredData: {
          policyTypes: ['Ingress', 'Egress'],
          hasIngressRules: false,
          hasEgressRules: false,
          isSelectAll: false,
        },
      }),
      makeNetpol({
        name: 'deny-ingress',
        structuredData: {
          policyTypes: ['Ingress'],
          hasIngressRules: false,
          hasEgressRules: true,
          isSelectAll: false,
        },
      }),
    ]
    const result = analyzeNetworkPolicies(rows)
    expect(result.map(p => p.name)).toEqual(['deny-both', 'deny-ingress', 'deny-egress', 'namespace-wide'])
  })

  test('namespace handling — uses row.namespace or empty string', () => {
    const rows: ResourceRow[] = [
      makeNetpol({
        name: 'netpol-with-ns',
        namespace: 'prod',
        structuredData: {
          policyTypes: ['Ingress'],
          hasIngressRules: false,
          isSelectAll: false,
        },
      }),
      makeNetpol({
        name: 'netpol-no-ns',
        namespace: undefined,
        structuredData: {
          policyTypes: ['Ingress'],
          hasIngressRules: false,
          isSelectAll: false,
        },
      }),
    ]
    const result = analyzeNetworkPolicies(rows)
    expect(result).toHaveLength(2)
    expect(result[0].namespace).toBe('prod')
    expect(result[1].namespace).toBe('')
  })

  test('no structuredData → skipped', () => {
    const rows: ResourceRow[] = [
      {
        uid: 'netpol-uid',
        name: 'no-struct-netpol',
        namespace: 'default',
        cells: [],
      },
    ]
    expect(analyzeNetworkPolicies(rows)).toEqual([])
  })

  test('mixed policies → correct filtering and sort order', () => {
    const rows: ResourceRow[] = [
      // exclude: unremarkable
      makeNetpol({
        name: 'allow-policy',
        structuredData: {
          policyTypes: ['Ingress', 'Egress'],
          hasIngressRules: true,
          hasEgressRules: true,
          isSelectAll: false,
        },
      }),
      // include: deny-both
      makeNetpol({
        name: 'deny-both',
        structuredData: {
          policyTypes: ['Ingress', 'Egress'],
          hasIngressRules: false,
          hasEgressRules: false,
          isSelectAll: false,
        },
      }),
      // include: namespace-wide
      makeNetpol({
        name: 'namespace-wide',
        structuredData: {
          policyTypes: ['Ingress'],
          hasIngressRules: true,
          isSelectAll: true,
        },
      }),
      // include: deny-egress
      makeNetpol({
        name: 'deny-egress',
        structuredData: {
          policyTypes: ['Egress'],
          hasEgressRules: false,
          hasIngressRules: true,
          isSelectAll: false,
        },
      }),
    ]
    const result = analyzeNetworkPolicies(rows)
    expect(result).toHaveLength(3)
    expect(result[0].name).toBe('deny-both')
    expect(result[1].name).toBe('deny-egress')
    expect(result[2].name).toBe('namespace-wide')
  })
})
