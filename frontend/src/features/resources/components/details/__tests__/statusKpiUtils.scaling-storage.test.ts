/**
 * statusKpiUtils.scaling-storage.test.ts — Unit tests for the KPI compute functions of autoscalers, volumes and budgets.
 *
 * Tests computeHpaKpis, computePvKpis, computePvcKpis, computePdbKpis.
 * Pure functions — no Vue dependencies.
 */

import { describe, test, expect } from 'vitest'
import {
  computeHpaKpis,
  computePvKpis,
  computePvcKpis,
  computePdbKpis,
} from '../statusKpiUtils'

// =============================================================================
// computeHpaKpis
// =============================================================================

describe('computeHpaKpis', () => {
  test('returns target ref from scaleTargetRef', () => {
    const items = computeHpaKpis(
      { scaleTargetRef: { kind: 'Deployment', name: 'web' }, minReplicas: 2, maxReplicas: 10 },
      { currentReplicas: 3, desiredReplicas: 5 },
    )
    expect(items.find(i => i.label === 'Target')?.value).toBe('Deployment/web')
  })

  test('shows min/max replicas', () => {
    const items = computeHpaKpis({ minReplicas: 2, maxReplicas: 10 }, {})
    expect(items.find(i => i.label === 'Min')?.value).toBe('2')
    expect(items.find(i => i.label === 'Max')?.value).toBe('10')
  })

  test('current=0, desired>0 applies error color', () => {
    const items = computeHpaKpis({}, { currentReplicas: 0, desiredReplicas: 3 })
    expect(items.find(i => i.label === 'Current')?.valueClass).toBe('text-status-error')
  })

  test('behavior windows are included when present', () => {
    const items = computeHpaKpis(
      { behavior: { scaleUp: { stabilizationWindowSeconds: 60 }, scaleDown: { stabilizationWindowSeconds: 300 } } },
      {},
    )
    expect(items.find(i => i.label === 'Scale Up Window')?.value).toBe('60s')
    expect(items.find(i => i.label === 'Scale Down Window')?.value).toBe('300s')
  })

  test('no behavior produces no window items', () => {
    const items = computeHpaKpis({}, {})
    expect(items.find(i => i.label === 'Scale Up Window')).toBeUndefined()
  })

  test('missing scaleTargetRef shows dash', () => {
    const items = computeHpaKpis({}, {})
    expect(items.find(i => i.label === 'Target')?.value).toBe('—')
  })
})

// =============================================================================
// computePvKpis
// =============================================================================

describe('computePvKpis', () => {
  test('phase Bound applies success color', () => {
    const items = computePvKpis({}, { phase: 'Bound' })
    expect(items.find(i => i.label === 'Phase')?.valueClass).toBe('text-status-success')
  })

  test('phase Available applies info color', () => {
    const items = computePvKpis({}, { phase: 'Available' })
    expect(items.find(i => i.label === 'Phase')?.valueClass).toBe('text-status-info')
  })

  test('phase Released applies warning color', () => {
    const items = computePvKpis({}, { phase: 'Released' })
    expect(items.find(i => i.label === 'Phase')?.valueClass).toBe('text-status-warning')
  })

  test('phase Failed applies error color', () => {
    const items = computePvKpis({}, { phase: 'Failed' })
    expect(items.find(i => i.label === 'Phase')?.valueClass).toBe('text-status-error')
  })

  test('detects nfs source type', () => {
    const items = computePvKpis({ nfs: { server: '10.0.0.1', path: '/data' } }, {})
    expect(items.find(i => i.label === 'Source')?.value).toBe('nfs')
  })

  test('detects csi source type', () => {
    const items = computePvKpis({ csi: { driver: 'ebs.csi.aws.com' } }, {})
    expect(items.find(i => i.label === 'Source')?.value).toBe('csi')
  })

  test('unknown source type when no source key present', () => {
    const items = computePvKpis({}, {})
    expect(items.find(i => i.label === 'Source')?.value).toBe('unknown')
  })

  test('claim ref formatted as namespace/name', () => {
    const items = computePvKpis({ claimRef: { namespace: 'default', name: 'my-pvc' } }, {})
    expect(items.find(i => i.label === 'Claim')?.value).toBe('default/my-pvc')
  })

  test('no claim ref hides Claim item', () => {
    const items = computePvKpis({}, {})
    expect(items.find(i => i.label === 'Claim')).toBeUndefined()
  })

  test('access modes rendered as chips', () => {
    const items = computePvKpis({ accessModes: ['ReadWriteOnce', 'ReadOnlyMany'] }, {})
    expect(items.find(i => i.label === 'Access Modes')?.chips).toEqual(['ReadWriteOnce', 'ReadOnlyMany'])
  })
})

// =============================================================================
// computePvcKpis
// =============================================================================

describe('computePvcKpis', () => {
  test('phase Bound applies success color', () => {
    const items = computePvcKpis({}, { phase: 'Bound' })
    expect(items.find(i => i.label === 'Phase')?.valueClass).toBe('text-status-success')
  })

  test('phase Pending applies warning color', () => {
    const items = computePvcKpis({}, { phase: 'Pending' })
    expect(items.find(i => i.label === 'Phase')?.valueClass).toBe('text-status-warning')
  })

  test('phase Lost applies error color', () => {
    const items = computePvcKpis({}, { phase: 'Lost' })
    expect(items.find(i => i.label === 'Phase')?.valueClass).toBe('text-status-error')
  })

  test('capacity falls back to spec.resources.requests.storage', () => {
    const items = computePvcKpis({ resources: { requests: { storage: '10Gi' } } }, {})
    expect(items.find(i => i.label === 'Capacity')?.value).toBe('10Gi')
  })

  test('capacity from status.capacity preferred over spec', () => {
    const items = computePvcKpis(
      { resources: { requests: { storage: '10Gi' } } },
      { capacity: { storage: '20Gi' } },
    )
    expect(items.find(i => i.label === 'Capacity')?.value).toBe('20Gi')
  })

  test('accessModes from status preferred over spec', () => {
    const items = computePvcKpis(
      { accessModes: ['ReadWriteOnce'] },
      { accessModes: ['ReadWriteMany'] },
    )
    expect(items.find(i => i.label === 'Access Modes')?.chips).toEqual(['ReadWriteMany'])
  })

  test('default volumeMode is Filesystem', () => {
    const items = computePvcKpis({}, {})
    expect(items.find(i => i.label === 'Volume Mode')?.value).toBe('Filesystem')
  })
})

// =============================================================================
// computePdbKpis
// =============================================================================

describe('computePdbKpis', () => {
  test('minAvailable only (no maxUnavailable)', () => {
    const items = computePdbKpis({ minAvailable: 2 }, {})
    expect(items.find(i => i.label === 'Min Available')?.value).toBe('2')
    expect(items.find(i => i.label === 'Max Unavailable')).toBeUndefined()
  })

  test('maxUnavailable only (no minAvailable)', () => {
    const items = computePdbKpis({ maxUnavailable: 1 }, {})
    expect(items.find(i => i.label === 'Max Unavailable')?.value).toBe('1')
    expect(items.find(i => i.label === 'Min Available')).toBeUndefined()
  })

  test('healthy ratio with correct color (warning when partial)', () => {
    const items = computePdbKpis({}, { currentHealthy: 2, desiredHealthy: 3 })
    const healthy = items.find(i => i.label === 'Healthy')
    expect(healthy?.value).toBe('2/3')
    expect(healthy?.valueClass).toBe('text-status-warning')
  })

  test('disruptions allowed > 0 shows success', () => {
    const items = computePdbKpis({}, { disruptionsAllowed: 1 })
    expect(items.find(i => i.label === 'Disruptions Allowed')?.valueClass).toBe('text-status-success')
  })

  test('disruptions allowed = 0 shows warning', () => {
    const items = computePdbKpis({}, { disruptionsAllowed: 0 })
    expect(items.find(i => i.label === 'Disruptions Allowed')?.valueClass).toBe('text-status-warning')
  })

  test('selector chips from spec.selector.matchLabels', () => {
    const items = computePdbKpis(
      { selector: { matchLabels: { app: 'web' } } },
      {},
    )
    expect(items.find(i => i.label === 'Selector')?.chips).toEqual(['app=web'])
  })

  test('no selector produces no Selector item', () => {
    const items = computePdbKpis({}, {})
    expect(items.find(i => i.label === 'Selector')).toBeUndefined()
  })
})
