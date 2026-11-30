/**
 * kindMeta.test.ts — Unit tests for getKindMeta (pure, router-free).
 *
 * Contract:
 *  - a known Kind maps by display name → family + icon + colorClass;
 *  - an unknown/CRD Kind falls through display-name → kindKey → Box/Other
 *    WITHOUT throwing.
 */
import { describe, it, expect } from 'vitest'
import { getKindMeta } from '@/features/resources/lib/kindMeta'

describe('getKindMeta', () => {
  it('maps a known kind by display name to family + icon + colorClass', () => {
    const meta = getKindMeta('Service')
    expect(meta.family).toBe('network')
    expect(meta.icon).toBeTruthy()
    expect(meta.colorClass).toBe('text-family-network')
  })

  it('falls back display-name → kindKey → Box/Other for CRD/unknown without throwing', () => {
    expect(() => getKindMeta('FooBar', 'cert-manager.io.certificates')).not.toThrow()
    const meta = getKindMeta('FooBar', 'totally.unknown.crd')
    expect(meta.family).toBe('other')
    expect(meta.colorClass).toBe('text-primary')
  })
})
