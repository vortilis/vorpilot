/**
 * statusKpiUtils.classes.test.ts - Unit tests for the KPI utilities of the less common kinds
 *
 * Tests the 6 pure compute functions for ServiceAccount, PriorityClass,
 * IngressClass, StorageClass, CertificateSigningRequest, and ReplicationController.
 * No Vue dependencies — all logic tested in isolation.
 */

import { describe, test, expect } from 'vitest'
import {
  computeServiceAccountKpis,
  computePriorityClassKpis,
  computeIngressClassKpis,
  computeStorageClassKpis,
  computeCsrKpis,
  computeReplicationControllerKpis,
} from '../statusKpiUtils'

// =============================================================================
// computeServiceAccountKpis tests
// =============================================================================

describe('computeServiceAccountKpis', () => {
  test('empty imagePullSecrets returns value 0', () => {
    const items = computeServiceAccountKpis(undefined, { imagePullSecrets: [], secrets: [] })
    const pullCard = items.find(i => i.label === 'Image Pull Secrets')
    expect(pullCard?.value).toBe('0')
  })

  test('3 pull secrets returns value 3 and chips with names', () => {
    const resource = {
      imagePullSecrets: [{ name: 'reg1' }, { name: 'reg2' }, { name: 'reg3' }],
      secrets: [],
    }
    const items = computeServiceAccountKpis(undefined, resource)
    const pullCard = items.find(i => i.label === 'Image Pull Secrets')
    expect(pullCard?.value).toBe('3')
    const chipsCard = items.find(i => i.label === 'Pull Secret Names')
    expect(chipsCard?.chips).toEqual(['reg1', 'reg2', 'reg3'])
  })

  test('more than 5 pull secrets produces no chips (overflow guard)', () => {
    const resource = {
      imagePullSecrets: Array.from({ length: 6 }, (_, i) => ({ name: `reg${i}` })),
      secrets: [],
    }
    const items = computeServiceAccountKpis(undefined, resource)
    expect(items.find(i => i.label === 'Pull Secret Names')).toBeUndefined()
  })

  test('mountable secrets count is correct', () => {
    const resource = {
      imagePullSecrets: [],
      secrets: [{ name: 's1' }, { name: 's2' }],
    }
    const items = computeServiceAccountKpis(undefined, resource)
    const secretsCard = items.find(i => i.label === 'Mountable Secrets')
    expect(secretsCard?.value).toBe('2')
  })

  test('handles undefined resource gracefully', () => {
    const items = computeServiceAccountKpis(undefined, undefined)
    expect(items.find(i => i.label === 'Image Pull Secrets')?.value).toBe('0')
    expect(items.find(i => i.label === 'Mountable Secrets')?.value).toBe('0')
  })
})

// =============================================================================
// computePriorityClassKpis tests
// =============================================================================

describe('computePriorityClassKpis', () => {
  test('standard value and globalDefault=false', () => {
    const items = computePriorityClassKpis({ value: 1000, globalDefault: false })
    expect(items.find(i => i.label === 'Value')?.value).toBe('1000')
    const gdCard = items.find(i => i.label === 'Global Default')
    expect(gdCard?.value).toBe('No')
    expect(gdCard?.valueClass).toBeUndefined()
  })

  test('globalDefault=true applies warning class', () => {
    const items = computePriorityClassKpis({ value: 0, globalDefault: true })
    const gdCard = items.find(i => i.label === 'Global Default')
    expect(gdCard?.value).toBe('Yes')
    expect(gdCard?.valueClass).toBe('text-status-warning')
  })

  test('missing value shows dash', () => {
    const items = computePriorityClassKpis({})
    expect(items.find(i => i.label === 'Value')?.value).toBe('—')
  })

  test('default preemptionPolicy is PreemptLowerPriority', () => {
    const items = computePriorityClassKpis({})
    expect(items.find(i => i.label === 'Preemption')?.value).toBe('PreemptLowerPriority')
  })

  test('custom preemptionPolicy is shown', () => {
    const items = computePriorityClassKpis({ preemptionPolicy: 'Never' })
    expect(items.find(i => i.label === 'Preemption')?.value).toBe('Never')
  })
})

// =============================================================================
// computeIngressClassKpis tests
// =============================================================================

describe('computeIngressClassKpis', () => {
  test('controller only, no parameters', () => {
    const items = computeIngressClassKpis({ controller: 'nginx.org/ingress-controller' })
    expect(items.find(i => i.label === 'Controller')?.value).toBe('nginx.org/ingress-controller')
    expect(items.find(i => i.label === 'Parameters')).toBeUndefined()
  })

  test('with parameters group/kind/name', () => {
    const items = computeIngressClassKpis({
      controller: 'example.com/controller',
      parameters: { apiGroup: 'v1', kind: 'ConfigMap', name: 'my-config' },
    })
    const paramCard = items.find(i => i.label === 'Parameters')
    expect(paramCard?.value).toBe('v1/ConfigMap/my-config')
  })

  test('with scope field', () => {
    const items = computeIngressClassKpis({
      controller: 'example.com/controller',
      parameters: { kind: 'ConfigMap', name: 'my-config', scope: 'Namespace' },
    })
    expect(items.find(i => i.label === 'Scope')?.value).toBe('Namespace')
  })

  test('missing controller shows dash', () => {
    const items = computeIngressClassKpis({})
    expect(items.find(i => i.label === 'Controller')?.value).toBe('—')
  })
})

// =============================================================================
// computeStorageClassKpis tests
// =============================================================================

describe('computeStorageClassKpis', () => {
  test('provisioner + reclaimPolicy + bindingMode defaults', () => {
    const items = computeStorageClassKpis({ provisioner: 'ebs.csi.aws.com' })
    expect(items.find(i => i.label === 'Provisioner')?.value).toBe('ebs.csi.aws.com')
    expect(items.find(i => i.label === 'Reclaim Policy')?.value).toBe('Delete')
    expect(items.find(i => i.label === 'Binding Mode')?.value).toBe('Immediate')
  })

  test('allowVolumeExpansion=true applies success class', () => {
    const items = computeStorageClassKpis({ provisioner: 'x', allowVolumeExpansion: true })
    const expandCard = items.find(i => i.label === 'Allow Expansion')
    expect(expandCard?.value).toBe('Yes')
    expect(expandCard?.valueClass).toBe('text-status-success')
  })

  test('allowVolumeExpansion=false has no valueClass', () => {
    const items = computeStorageClassKpis({ provisioner: 'x' })
    const expandCard = items.find(i => i.label === 'Allow Expansion')
    expect(expandCard?.value).toBe('No')
    expect(expandCard?.valueClass).toBeUndefined()
  })

  test('parameters present shows count', () => {
    const items = computeStorageClassKpis({
      provisioner: 'x',
      parameters: { type: 'gp3', encrypted: 'true' },
    })
    expect(items.find(i => i.label === 'Parameters')?.value).toBe('2')
  })

  test('no parameters hides Parameters card', () => {
    const items = computeStorageClassKpis({ provisioner: 'x' })
    expect(items.find(i => i.label === 'Parameters')).toBeUndefined()
  })
})

// =============================================================================
// computeCsrKpis tests
// =============================================================================

describe('computeCsrKpis', () => {
  test('pending (no conditions)', () => {
    const items = computeCsrKpis({ signerName: 'k8s.io/kube-apiserver-client' }, {})
    const statusCard = items.find(i => i.label === 'Status')
    expect(statusCard?.value).toBe('Pending')
    expect(statusCard?.valueClass).toBe('text-status-warning')
  })

  test('approved condition applies success class', () => {
    const items = computeCsrKpis(
      { signerName: 'k8s.io/kube-apiserver-client' },
      { conditions: [{ type: 'Approved', status: 'True' }] },
    )
    const statusCard = items.find(i => i.label === 'Status')
    expect(statusCard?.value).toBe('Approved')
    expect(statusCard?.valueClass).toBe('text-status-success')
  })

  test('denied condition applies error class', () => {
    const items = computeCsrKpis(
      { signerName: 'k8s.io/kube-apiserver-client' },
      { conditions: [{ type: 'Denied', status: 'True' }] },
    )
    const statusCard = items.find(i => i.label === 'Status')
    expect(statusCard?.value).toBe('Denied')
    expect(statusCard?.valueClass).toBe('text-status-error')
  })

  test('usages present renders chips', () => {
    const items = computeCsrKpis(
      { signerName: 'x', usages: ['client auth', 'digital signature'] },
      {},
    )
    const usagesCard = items.find(i => i.label === 'Usages')
    expect(usagesCard?.chips).toEqual(['client auth', 'digital signature'])
  })

  test('no usages hides Usages card', () => {
    const items = computeCsrKpis({ signerName: 'x' }, {})
    expect(items.find(i => i.label === 'Usages')).toBeUndefined()
  })

  test('signer and requestor displayed', () => {
    const items = computeCsrKpis(
      { signerName: 'k8s.io/kubelet-serving', username: 'system:node:node1' },
      {},
    )
    expect(items.find(i => i.label === 'Signer')?.value).toBe('k8s.io/kubelet-serving')
    expect(items.find(i => i.label === 'Requestor')?.value).toBe('system:node:node1')
  })
})

// =============================================================================
// computeReplicationControllerKpis tests
// =============================================================================

describe('computeReplicationControllerKpis', () => {
  test('ready/desired ratio with correct color class', () => {
    const items = computeReplicationControllerKpis(
      { replicas: 3 },
      { readyReplicas: 2 },
    )
    const readyCard = items.find(i => i.label === 'Ready')
    expect(readyCard?.value).toBe('2/3')
    expect(readyCard?.valueClass).toBe('text-status-warning')
  })

  test('flat spec.selector produces chips', () => {
    const items = computeReplicationControllerKpis(
      { replicas: 1, selector: { app: 'nginx', tier: 'frontend' } },
      { readyReplicas: 1 },
    )
    const selectorCard = items.find(i => i.label === 'Selector')
    expect(selectorCard?.chips).toContain('app=nginx')
    expect(selectorCard?.chips).toContain('tier=frontend')
  })

  test('no selector produces no chips item', () => {
    const items = computeReplicationControllerKpis(
      { replicas: 1 },
      { readyReplicas: 1 },
    )
    expect(items.find(i => i.label === 'Selector')).toBeUndefined()
  })

  test('fullyLabeled and available counts propagated', () => {
    const items = computeReplicationControllerKpis(
      { replicas: 3 },
      { readyReplicas: 3, availableReplicas: 3, fullyLabeledReplicas: 3 },
    )
    expect(items.find(i => i.label === 'Available')?.value).toBe('3')
    expect(items.find(i => i.label === 'Fully Labeled')?.value).toBe('3')
  })

  test('zero replicas desired with zero ready returns success (not error)', () => {
    const items = computeReplicationControllerKpis(
      { replicas: 0 },
      { readyReplicas: 0 },
    )
    const readyCard = items.find(i => i.label === 'Ready')
    expect(readyCard?.value).toBe('0/0')
    // computeReadyColor(0, 0) → success (both zero is not an error)
    expect(readyCard?.valueClass).toBe('text-status-success')
  })

  test('all replicas ready returns success', () => {
    const items = computeReplicationControllerKpis(
      { replicas: 5 },
      { readyReplicas: 5 },
    )
    expect(items.find(i => i.label === 'Ready')?.valueClass).toBe('text-status-success')
  })
})
