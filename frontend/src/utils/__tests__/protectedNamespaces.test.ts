/**
 * Tests for protectedNamespaces utility.
 */
import { describe, test, expect } from 'vitest'
import { isProtectedNamespace, getProtectionReason } from '../protectedNamespaces'

describe('isProtectedNamespace', () => {
  describe('exact matches', () => {
    test('kube-system is protected', () => {
      expect(isProtectedNamespace('kube-system')).toBe(true)
    })

    test('kube-public is protected', () => {
      expect(isProtectedNamespace('kube-public')).toBe(true)
    })

    test('kube-node-lease is protected', () => {
      expect(isProtectedNamespace('kube-node-lease')).toBe(true)
    })
  })

  describe('prefix matches', () => {
    test('kube- prefix is protected', () => {
      expect(isProtectedNamespace('kube-anything')).toBe(true)
      expect(isProtectedNamespace('kube-custom')).toBe(true)
    })

    test('openshift- prefix is protected', () => {
      expect(isProtectedNamespace('openshift-monitoring')).toBe(true)
      expect(isProtectedNamespace('openshift-operators')).toBe(true)
    })

    test('gke- prefix is protected', () => {
      expect(isProtectedNamespace('gke-system')).toBe(true)
      expect(isProtectedNamespace('gke-managed-cim')).toBe(true)
    })

    test('aws- prefix is protected', () => {
      expect(isProtectedNamespace('aws-observability')).toBe(true)
    })

    test('azure- prefix is protected', () => {
      expect(isProtectedNamespace('azure-arc')).toBe(true)
    })

    test('cattle- prefix is protected', () => {
      expect(isProtectedNamespace('cattle-system')).toBe(true)
      expect(isProtectedNamespace('cattle-fleet-system')).toBe(true)
    })

    test('fleet- prefix is protected', () => {
      expect(isProtectedNamespace('fleet-default')).toBe(true)
      expect(isProtectedNamespace('fleet-local')).toBe(true)
    })
  })

  describe('non-protected namespaces', () => {
    test('default is not protected', () => {
      expect(isProtectedNamespace('default')).toBe(false)
    })

    test('user namespaces are not protected', () => {
      expect(isProtectedNamespace('my-app')).toBe(false)
      expect(isProtectedNamespace('production')).toBe(false)
      expect(isProtectedNamespace('staging')).toBe(false)
      expect(isProtectedNamespace('dev')).toBe(false)
    })

    test('namespaces starting with k but not kube- are not protected', () => {
      expect(isProtectedNamespace('kubernetes')).toBe(false)
      expect(isProtectedNamespace('kafka')).toBe(false)
    })
  })
})

describe('getProtectionReason', () => {
  describe('exact matches have specific reasons', () => {
    test('kube-system reason mentions DNS and networking', () => {
      const reason = getProtectionReason('kube-system')
      expect(reason).toContain('critical cluster components')
      expect(reason).toContain('DNS')
    })

    test('kube-public reason mentions public resources', () => {
      const reason = getProtectionReason('kube-public')
      expect(reason).toContain('public resources')
    })

    test('kube-node-lease reason mentions heartbeats', () => {
      const reason = getProtectionReason('kube-node-lease')
      expect(reason).toContain('heartbeats')
    })
  })

  describe('prefix matches have generic reasons', () => {
    test('kube- prefix mentions Kubernetes system', () => {
      const reason = getProtectionReason('kube-custom')
      expect(reason).toContain('Kubernetes system namespace')
    })

    test('openshift- prefix mentions OpenShift', () => {
      const reason = getProtectionReason('openshift-monitoring')
      expect(reason).toContain('OpenShift system namespace')
    })

    test('gke- prefix mentions GKE', () => {
      const reason = getProtectionReason('gke-system')
      expect(reason).toContain('GKE system namespace')
    })

    test('aws- prefix mentions AWS/EKS', () => {
      const reason = getProtectionReason('aws-observability')
      expect(reason).toContain('AWS/EKS system namespace')
    })

    test('azure- prefix mentions Azure/AKS', () => {
      const reason = getProtectionReason('azure-arc')
      expect(reason).toContain('Azure/AKS system namespace')
    })

    test('cattle- prefix mentions Rancher', () => {
      const reason = getProtectionReason('cattle-system')
      expect(reason).toContain('Rancher system namespace')
    })

    test('fleet- prefix mentions Fleet/Rancher', () => {
      const reason = getProtectionReason('fleet-default')
      expect(reason).toContain('Fleet/Rancher system namespace')
    })
  })

  describe('non-protected namespaces return undefined', () => {
    test('default returns undefined', () => {
      expect(getProtectionReason('default')).toBeUndefined()
    })

    test('user namespaces return undefined', () => {
      expect(getProtectionReason('my-app')).toBeUndefined()
      expect(getProtectionReason('production')).toBeUndefined()
    })
  })
})
