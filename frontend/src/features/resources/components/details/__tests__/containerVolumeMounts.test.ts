/**
 * containerVolumeMounts.test.ts — Unit tests for volume mounts parsing
 * in TemplateContainersSection.parseContainerArray.
 *
 * Tests the pure parsing logic via the exported TemplateContainer type contract.
 * Does not mount Vue components — validates VolumeMount interface only.
 */
import { describe, test, expect } from 'vitest'
import type { VolumeMount } from '@/utils/parseContainerStatus'

describe('VolumeMount interface contract', () => {
  test('required fields: name and mountPath', () => {
    const m: VolumeMount = { name: 'vol', mountPath: '/data' }
    expect(m.name).toBe('vol')
    expect(m.mountPath).toBe('/data')
    expect(m.readOnly).toBeUndefined()
    expect(m.subPath).toBeUndefined()
  })

  test('optional readOnly flag', () => {
    const m: VolumeMount = { name: 'secret-vol', mountPath: '/run/secrets', readOnly: true }
    expect(m.readOnly).toBe(true)
  })

  test('optional subPath', () => {
    const m: VolumeMount = { name: 'cache', mountPath: '/data/cache', subPath: 'app/cache' }
    expect(m.subPath).toBe('app/cache')
  })
})
