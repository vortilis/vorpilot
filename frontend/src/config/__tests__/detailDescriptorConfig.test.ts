/**
 * detailDescriptorConfig.test.ts - Unit tests for getDetailDescriptor lookup
 */
import { describe, test, expect } from 'vitest'
import { getDetailDescriptor } from '@/config/detailDescriptorConfig'

describe('getDetailDescriptor', () => {
  test('Pod: returns descriptor with events subscription and pod envSource', () => {
    const descriptor = getDetailDescriptor('Pod')
    expect(descriptor.envSource).toBe('pod')
    expect(descriptor.subscriptions).toContain('events')
    expect(descriptor.subscriptions).not.toContain('pod-containers')
    expect(descriptor.sections).toContain('conditions')
  })

  test('ConfigMap: sections do not contain conditions, spec-tree, status-tree; does contain data', () => {
    const descriptor = getDetailDescriptor('ConfigMap')
    expect(descriptor.sections).not.toContain('conditions')
    expect(descriptor.sections).not.toContain('spec-tree')
    expect(descriptor.sections).not.toContain('status-tree')
    expect(descriptor.sections).toContain('data')
    expect(descriptor.subscriptions).toHaveLength(0)
  })

  test('UnknownCRD: returns fallback with conditions and events', () => {
    const descriptor = getDetailDescriptor('UnknownCRD')
    expect(descriptor.sections).toContain('conditions')
    expect(descriptor.subscriptions).toContain('events')
    expect(descriptor.envSource).toBeUndefined()
  })

  test('Node: sections contain conditions, no env; envSource is undefined', () => {
    const descriptor = getDetailDescriptor('Node')
    expect(descriptor.sections).toContain('conditions')
    expect(descriptor.envSource).toBeUndefined()
  })
})
