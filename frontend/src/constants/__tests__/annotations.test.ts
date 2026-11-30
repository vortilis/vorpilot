/**
 * Unit tests for shared K8s annotation constants module.
 *
 * Validates that every derived key has the `{ANN_DOMAIN}/{kebab-suffix}` shape,
 * uses the single-source-of-truth domain prefix, and that no two keys collide.
 * This keeps the constants module self-checking against accidental edits that
 * could silently break the template-literal structure (e.g. in future domain
 * migrations).
 */

import { describe, it, expect } from 'vitest'
import {
  ANN_DOMAIN,
  ANN_SUSPENDED,
  ANN_SUSPENDED_AT,
  ANN_SUSPEND_STATS,
  ANN_ORIGINAL_NODE_SELECTOR,
  ANN_ORIGINAL_REPLICAS,
  ANN_GITOPS_SUSPENDED,
  ANN_ARGOCD_APPS,
  ANN_FLUX_KUSTOMIZATIONS,
  ANN_FLUX_HELMRELEASES,
} from '../annotations'

describe('constants/annotations', () => {
  it('ANN_DOMAIN is a non-empty string', () => {
    expect(typeof ANN_DOMAIN).toBe('string')
    expect(ANN_DOMAIN.length).toBeGreaterThan(0)
    expect(ANN_DOMAIN).not.toContain('/') // bare domain, no path
  })

  it('every annotation key is {ANN_DOMAIN}/{suffix} and suffix is kebab-case', () => {
    const cases: Array<[string, string]> = [
      [ANN_SUSPENDED, 'suspended'],
      [ANN_SUSPENDED_AT, 'suspended-at'],
      [ANN_SUSPEND_STATS, 'suspend-stats'],
      [ANN_ORIGINAL_NODE_SELECTOR, 'original-node-selector'],
      [ANN_ORIGINAL_REPLICAS, 'original-replicas'],
      [ANN_GITOPS_SUSPENDED, 'gitops-suspended'],
      [ANN_ARGOCD_APPS, 'argocd-apps'],
      [ANN_FLUX_KUSTOMIZATIONS, 'flux-kustomizations'],
      [ANN_FLUX_HELMRELEASES, 'flux-helmreleases'],
    ]
    for (const [actual, expectedSuffix] of cases) {
      expect(actual).toBe(`${ANN_DOMAIN}/${expectedSuffix}`)
      expect(expectedSuffix).toMatch(/^[a-z][a-z0-9-]*[a-z0-9]$/)
    }
  })

  it('all keys start with the ANN_DOMAIN prefix', () => {
    const all = [
      ANN_SUSPENDED,
      ANN_SUSPENDED_AT,
      ANN_SUSPEND_STATS,
      ANN_ORIGINAL_NODE_SELECTOR,
      ANN_ORIGINAL_REPLICAS,
      ANN_GITOPS_SUSPENDED,
      ANN_ARGOCD_APPS,
      ANN_FLUX_KUSTOMIZATIONS,
      ANN_FLUX_HELMRELEASES,
    ]
    for (const key of all) {
      expect(key.startsWith(`${ANN_DOMAIN}/`)).toBe(true)
    }
  })

  it('no two keys collide', () => {
    const all = [
      ANN_SUSPENDED,
      ANN_SUSPENDED_AT,
      ANN_SUSPEND_STATS,
      ANN_ORIGINAL_NODE_SELECTOR,
      ANN_ORIGINAL_REPLICAS,
      ANN_GITOPS_SUSPENDED,
      ANN_ARGOCD_APPS,
      ANN_FLUX_KUSTOMIZATIONS,
      ANN_FLUX_HELMRELEASES,
    ]
    expect(new Set(all).size).toBe(all.length)
  })
})
