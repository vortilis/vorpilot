/**
 * containerKindMeta.test.ts — Unit tests for container kind visual metadata.
 *
 * Tests getContainerKindMeta returns correct icon, label, and colorClass
 * for each ContainerKind value.
 */
import { describe, test, expect } from 'vitest'
import { Play, Box, Zap, RefreshCw } from 'lucide-vue-next'
import { getContainerKindMeta } from '@/utils/containerKindMeta'
import type { ContainerKind } from '@/utils/parseContainerStatus'

describe('getContainerKindMeta', () => {
  test('returns Play icon, "Init" label, and info color for init kind', () => {
    const meta = getContainerKindMeta('init')
    expect(meta.icon).toBe(Play)
    expect(meta.label).toBe('Init')
    expect(meta.colorClass).toBe('text-muted-foreground')
  })

  test('returns RefreshCw icon, "Sidecar" label, and info color for sidecar kind', () => {
    const meta = getContainerKindMeta('sidecar')
    expect(meta.icon).toBe(RefreshCw)
    expect(meta.label).toBe('Sidecar')
    expect(meta.colorClass).toBe('text-muted-foreground')
  })

  test('returns Box icon, "Regular" label, and muted color for regular kind', () => {
    const meta = getContainerKindMeta('regular')
    expect(meta.icon).toBe(Box)
    expect(meta.label).toBe('Regular')
    expect(meta.colorClass).toBe('text-muted-foreground')
  })

  test('returns Zap icon, "Ephemeral" label, and warning color for ephemeral kind', () => {
    const meta = getContainerKindMeta('ephemeral')
    expect(meta.icon).toBe(Zap)
    expect(meta.label).toBe('Ephemeral')
    expect(meta.colorClass).toBe('text-status-warning')
  })

  test('all four ContainerKind values have metadata entries', () => {
    const kinds: ContainerKind[] = ['init', 'sidecar', 'regular', 'ephemeral']
    for (const kind of kinds) {
      const meta = getContainerKindMeta(kind)
      expect(meta).toBeDefined()
      expect(meta.icon).toBeDefined()
      expect(meta.label).toBeTruthy()
      expect(meta.colorClass).toBeTruthy()
    }
  })
})
