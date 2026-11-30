/**
 * CSINodeSection.test.ts - Unit tests for CSINode driver parsing logic
 *
 * Tests the driver extraction that CSINodeSection.vue uses.
 * Mirrors the component's computed logic for spec.drivers parsing.
 */

import { describe, test, expect } from 'vitest'

interface CSINodeDriver {
  name: string
  nodeID: string
  allocatable?: { count?: number }
}

function parseDrivers(spec: Record<string, unknown> | undefined): CSINodeDriver[] {
  const raw = spec?.drivers
  return Array.isArray(raw) ? (raw as CSINodeDriver[]) : []
}

describe('CSINodeSection — parseDrivers', () => {
  test('empty drivers returns empty array', () => {
    expect(parseDrivers({ drivers: [] })).toEqual([])
  })

  test('absent drivers returns empty array', () => {
    expect(parseDrivers(undefined)).toEqual([])
    expect(parseDrivers({})).toEqual([])
  })

  test('two drivers produce two entries', () => {
    const spec = {
      drivers: [
        { name: 'ebs.csi.aws.com', nodeID: 'i-12345', allocatable: { count: 25 } },
        { name: 'efs.csi.aws.com', nodeID: 'i-12345' },
      ],
    }
    const drivers = parseDrivers(spec)
    expect(drivers).toHaveLength(2)
    expect(drivers[0].name).toBe('ebs.csi.aws.com')
    expect(drivers[0].allocatable?.count).toBe(25)
  })

  test('missing allocatable produces undefined', () => {
    const spec = {
      drivers: [{ name: 'test-driver', nodeID: 'node1' }],
    }
    const drivers = parseDrivers(spec)
    expect(drivers[0].allocatable).toBeUndefined()
  })
})
