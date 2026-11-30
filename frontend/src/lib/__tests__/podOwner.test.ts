/**
 * podOwner.test.ts — the mark of each kind of pod owner.
 */
import { describe, expect, test } from 'vitest'
import { CircleDashed, Layers, Pin, Puzzle } from 'lucide-vue-next'
import { podOwnerMark } from '@/lib/podOwner'

describe('podOwnerMark', () => {
  test('nothing from a Scout that does not report the owner', () => {
    expect(podOwnerMark(undefined)).toBeUndefined()
  })

  test('a pod nobody owns', () => {
    expect(podOwnerMark({})).toEqual({ icon: CircleDashed, label: 'No owner' })
  })

  test('a built-in workload', () => {
    expect(podOwnerMark({ kind: 'Deployment', name: 'web' })).toEqual({ icon: Layers, label: 'Deployment web' })
  })

  test.each(['ReplicaSet', 'DaemonSet', 'StatefulSet', 'Job'])('%s has its own icon', (kind) => {
    expect(podOwnerMark({ kind, name: 'x' })?.icon).not.toBe(Puzzle)
  })

  test('a static pod', () => {
    expect(podOwnerMark({ kind: 'Node', name: 'n1' })).toEqual({ icon: Pin, label: 'Static pod of node n1' })
  })

  test('an operator, even under a built-in name', () => {
    expect(podOwnerMark({ kind: 'Job', name: 'train', custom: true }))
      .toEqual({ icon: Puzzle, label: 'Job train (custom resource)' })
  })

  test('a built-in kind this map does not know', () => {
    expect(podOwnerMark({ kind: 'ReplicationController', name: 'rc' }))
      .toEqual({ icon: Puzzle, label: 'ReplicationController rc' })
  })
})
