/**
 * statusKpiUtils.wave1.test.ts — Unit tests for the partial-resource KPI compute functions.
 *
 * Tests computePodStatusKpis, computeServiceKpis, computeNodeKpis,
 * computeNamespaceKpis, computeSecretKpis.
 * Pure functions — no Vue dependencies.
 */

import { describe, test, expect } from 'vitest'
import {
  computePodStatusKpis,
  computeServiceKpis,
  computeNodeKpis,
  computeNamespaceKpis,
  computeSecretKpis,
} from '../statusKpiUtils'

// =============================================================================
// computePodStatusKpis
// =============================================================================

describe('computePodStatusKpis', () => {
  test('Running pod has phase=Running with success color', () => {
    const items = computePodStatusKpis(
      { nodeName: 'node-1' },
      { phase: 'Running', qosClass: 'Burstable', startTime: '2026-01-01T00:00:00Z' },
    )
    const phase = items.find(i => i.label === 'Phase')
    expect(phase?.value).toBe('Running')
    expect(phase?.valueClass).toBe('text-status-success')
  })

  test('Failed pod has error color', () => {
    const items = computePodStatusKpis({}, { phase: 'Failed' })
    expect(items.find(i => i.label === 'Phase')?.valueClass).toBe('text-status-error')
  })

  test('Pending pod has warning color', () => {
    const items = computePodStatusKpis({}, { phase: 'Pending' })
    expect(items.find(i => i.label === 'Phase')?.valueClass).toBe('text-status-warning')
  })

  test('Succeeded pod has info color', () => {
    const items = computePodStatusKpis({}, { phase: 'Succeeded' })
    expect(items.find(i => i.label === 'Phase')?.valueClass).toBe('text-status-info')
  })

  test('Unknown phase has no color class', () => {
    const items = computePodStatusKpis({}, { phase: 'Unknown' })
    expect(items.find(i => i.label === 'Phase')?.valueClass).toBeUndefined()
  })

  test('Pod with podIPs renders chips', () => {
    const items = computePodStatusKpis(
      {},
      { phase: 'Running', podIPs: [{ ip: '10.0.0.1' }, { ip: '10.0.0.2' }] },
    )
    const ipItem = items.find(i => i.label === 'Pod IPs')
    expect(ipItem?.chips).toEqual(['10.0.0.1', '10.0.0.2'])
  })

  test('Pod without startTime has no Start Time item', () => {
    const items = computePodStatusKpis({}, { phase: 'Pending' })
    expect(items.find(i => i.label === 'Start Time')).toBeUndefined()
  })

  test('Pod with startTime includes Start Time item', () => {
    const items = computePodStatusKpis(
      {},
      { phase: 'Running', startTime: '2026-01-01T00:00:00Z' },
    )
    expect(items.find(i => i.label === 'Start Time')).toBeDefined()
  })

  test('reads nodeName from spec (not status)', () => {
    const items = computePodStatusKpis(
      { nodeName: 'worker-3' },
      { phase: 'Running' },
    )
    expect(items.find(i => i.label === 'Node')?.value).toBe('worker-3')
  })

  test('missing spec/status produces dashes', () => {
    const items = computePodStatusKpis(undefined, undefined)
    expect(items.find(i => i.label === 'Phase')?.value).toBe('—')
    expect(items.find(i => i.label === 'Node')?.value).toBe('—')
    expect(items.find(i => i.label === 'QoS Class')?.value).toBe('—')
  })
})

// =============================================================================
// computeServiceKpis
// =============================================================================

describe('computeServiceKpis', () => {
  test('ClusterIP service shows type/clusterIP/sessionAffinity', () => {
    const items = computeServiceKpis(
      { type: 'ClusterIP', clusterIP: '10.96.0.1', sessionAffinity: 'None' },
      {},
    )
    expect(items.find(i => i.label === 'Type')?.value).toBe('ClusterIP')
    expect(items.find(i => i.label === 'Cluster IP')?.value).toBe('10.96.0.1')
    expect(items.find(i => i.label === 'Session Affinity')?.value).toBe('None')
  })

  test('Service with ports shows port chips formatted as port:target/proto', () => {
    const items = computeServiceKpis(
      { ports: [{ port: 80, targetPort: 8080, protocol: 'TCP' }] },
      {},
    )
    expect(items.find(i => i.label === 'Ports')?.chips).toEqual(['80:8080/TCP'])
  })

  test('Port without targetPort shows port/proto only', () => {
    const items = computeServiceKpis(
      { ports: [{ port: 443 }] },
      {},
    )
    expect(items.find(i => i.label === 'Ports')?.chips).toEqual(['443/TCP'])
  })

  test('LoadBalancer shows externalIPs from status.loadBalancer.ingress', () => {
    const items = computeServiceKpis(
      { type: 'LoadBalancer' },
      { loadBalancer: { ingress: [{ ip: '34.120.0.1' }, { hostname: 'lb.example.com' }] } },
    )
    expect(items.find(i => i.label === 'External IPs')?.chips).toEqual(['34.120.0.1', 'lb.example.com'])
  })

  test('Service with flat selector shows selector chips (not matchLabels)', () => {
    const items = computeServiceKpis(
      { selector: { app: 'web', tier: 'frontend' } },
      {},
    )
    expect(items.find(i => i.label === 'Selector')?.chips).toEqual(['app=web', 'tier=frontend'])
  })

  test('Headless service (clusterIP=None) shows None', () => {
    const items = computeServiceKpis(
      { type: 'ClusterIP', clusterIP: 'None' },
      {},
    )
    expect(items.find(i => i.label === 'Cluster IP')?.value).toBe('None')
  })

  test('defaults to ClusterIP/None when spec absent', () => {
    const items = computeServiceKpis(undefined, undefined)
    expect(items.find(i => i.label === 'Type')?.value).toBe('ClusterIP')
    expect(items.find(i => i.label === 'Session Affinity')?.value).toBe('None')
  })
})

// =============================================================================
// computeNodeKpis
// =============================================================================

describe('computeNodeKpis', () => {
  const fullStatus = {
    nodeInfo: {
      osImage: 'Ubuntu 22.04',
      kernelVersion: '5.15.0',
      containerRuntimeVersion: 'containerd://1.6.0',
      kubeletVersion: 'v1.28.3',
    },
    addresses: [
      { type: 'InternalIP', address: '10.0.0.5' },
      { type: 'Hostname', address: 'node-1' },
    ],
  }

  test('Node with full nodeInfo renders all 6 fields', () => {
    const items = computeNodeKpis(undefined, fullStatus)
    expect(items).toHaveLength(6)
    expect(items.find(i => i.label === 'Internal IP')?.value).toBe('10.0.0.5')
    expect(items.find(i => i.label === 'Hostname')?.value).toBe('node-1')
    expect(items.find(i => i.label === 'OS Image')?.value).toBe('Ubuntu 22.04')
    expect(items.find(i => i.label === 'Kernel')?.value).toBe('5.15.0')
    expect(items.find(i => i.label === 'Runtime')?.value).toBe('containerd://1.6.0')
    expect(items.find(i => i.label === 'Kubelet')?.value).toBe('v1.28.3')
  })

  test('Missing InternalIP shows dash', () => {
    const items = computeNodeKpis(undefined, { addresses: [] })
    expect(items.find(i => i.label === 'Internal IP')?.value).toBe('—')
  })

  test('Returns exactly 6 items always', () => {
    const items = computeNodeKpis(undefined, undefined)
    expect(items).toHaveLength(6)
  })

  test('All values are dashes when status is undefined', () => {
    const items = computeNodeKpis(undefined, undefined)
    for (const item of items) {
      expect(item.value).toBe('—')
    }
  })
})

// =============================================================================
// computeNamespaceKpis
// =============================================================================

describe('computeNamespaceKpis', () => {
  test('Active phase has success color, 1 item (auto-compact eligible)', () => {
    const items = computeNamespaceKpis(undefined, { phase: 'Active' })
    expect(items).toHaveLength(1)
    expect(items[0].value).toBe('Active')
    expect(items[0].valueClass).toBe('text-status-success')
  })

  test('Terminating phase has error color', () => {
    const items = computeNamespaceKpis(undefined, { phase: 'Terminating' })
    expect(items[0].valueClass).toBe('text-status-error')
  })

  test('Unknown phase has no color class', () => {
    const items = computeNamespaceKpis(undefined, { phase: 'SomeOther' })
    expect(items[0].valueClass).toBeUndefined()
  })

  test('Missing status defaults to dash', () => {
    const items = computeNamespaceKpis(undefined, undefined)
    expect(items[0].value).toBe('—')
  })
})

// =============================================================================
// computeSecretKpis
// =============================================================================

describe('computeSecretKpis', () => {
  test('Opaque secret shows type=Opaque, 1 item (auto-compact eligible)', () => {
    const items = computeSecretKpis({ type: 'Opaque' })
    expect(items).toHaveLength(1)
    expect(items[0].value).toBe('Opaque')
  })

  test('TLS secret shows type=kubernetes.io/tls', () => {
    const items = computeSecretKpis({ type: 'kubernetes.io/tls' })
    expect(items[0].value).toBe('kubernetes.io/tls')
  })

  test('Missing type defaults to Opaque', () => {
    const items = computeSecretKpis({})
    expect(items[0].value).toBe('Opaque')
  })

  test('undefined resource defaults to Opaque', () => {
    const items = computeSecretKpis(undefined)
    expect(items[0].value).toBe('Opaque')
  })
})
