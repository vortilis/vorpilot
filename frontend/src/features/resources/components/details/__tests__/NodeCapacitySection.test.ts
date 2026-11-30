/**
 * NodeCapacitySection.test.ts — Node capacity/allocatable column computation.
 *
 * Exercises buildCapacityRows (nodeCapacityRows.ts) with metrics=null, focusing on the
 * Capacity/Allocatable columns that come from node.status. The generic Requests/Limits
 * behaviour (from enricher metrics) is covered in nodeCapacityRows.test.ts.
 */

import { describe, test, expect } from 'vitest'
import { buildCapacityRows } from '../nodeCapacityRows'

/** metrics=null → Requests/Limits stay "—"; only Capacity/Allocatable are under test here. */
const computeRows = (status: Record<string, unknown> | undefined) => buildCapacityRows(status, null)

describe('NodeCapacitySection — capacity/allocatable columns', () => {
  test('returns empty when status.capacity absent', () => {
    expect(computeRows(undefined)).toEqual([])
    expect(computeRows({})).toEqual([])
  })

  test('renders cpu/memory/pods rows', () => {
    const rows = computeRows({
      capacity: { cpu: '4', memory: '8388608Ki', pods: '110' },
      allocatable: { cpu: '3800m', memory: '8288608Ki', pods: '110' },
    })
    expect(rows).toHaveLength(3)
    expect(rows[0].resource).toBe('cpu')
    expect(rows[1].resource).toBe('memory')
    expect(rows[2].resource).toBe('pods')
  })

  test('formats CPU with formatCpuSmart (200m stays "200m")', () => {
    const rows = computeRows({
      capacity: { cpu: '200m' },
      allocatable: { cpu: '150m' },
    })
    expect(rows[0].capacity).toBe('200m')
    expect(rows[0].allocatable).toBe('150m')
  })

  test('formats large CPU (4 cores = "4.00")', () => {
    const rows = computeRows({
      capacity: { cpu: '4' },
      allocatable: { cpu: '3800m' },
    })
    expect(rows[0].capacity).toBe('4.00')
    expect(rows[0].allocatable).toBe('3.80')
  })

  test('formats Memory with formatMemHuman', () => {
    const rows = computeRows({
      capacity: { memory: '4194304Ki' },
      allocatable: { memory: '4094304Ki' },
    })
    expect(rows[0].capacity).toBe('4096Mi')
    expect(rows[0].allocatable).toBe('3998Mi')
  })

  test('respects RESOURCE_ORDER (cpu first, then memory, then pods)', () => {
    const rows = computeRows({
      capacity: { pods: '110', memory: '16384Ki', cpu: '2' },
    })
    expect(rows[0].resource).toBe('cpu')
    expect(rows[1].resource).toBe('memory')
    expect(rows[2].resource).toBe('pods')
  })

  test('shows dash for missing allocatable', () => {
    const rows = computeRows({
      capacity: { cpu: '4', memory: '8388608Ki' },
    })
    expect(rows[0].allocatable).toBe('—')
    expect(rows[1].allocatable).toBe('—')
  })

  test('includes extra resource keys after standard order (hugepages humanized)', () => {
    const rows = computeRows({
      capacity: { cpu: '4', 'hugepages-2Mi': '0' },
      allocatable: { cpu: '3800m', 'hugepages-2Mi': '0' },
    })
    expect(rows).toHaveLength(2)
    expect(rows[0].resource).toBe('cpu')
    expect(rows[1].resource).toBe('hugepages-2Mi')
    expect(rows[1].capacity).toBe('0Mi') // hugepages now uses the bytes formatter
  })
})
