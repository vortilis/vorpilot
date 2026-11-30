/**
 * taintUtils.test.ts — Unit tests for node taint severity classification.
 *
 * Covers: red/amber pattern matching, severity ranking (red > amber > none),
 * benign-taint muting, empty/absent handling, and color-class mapping.
 */

import { describe, test, expect } from 'vitest'
import { classifyNodeTaints, getNodeTaintColorClass, type TaintLike } from '../taintUtils'

const t = (key: string, effect = 'NoSchedule', value?: string): TaintLike => ({ key, effect, value })

describe('classifyNodeTaints', () => {
  test('empty / undefined → none', () => {
    expect(classifyNodeTaints(undefined)).toBe('none')
    expect(classifyNodeTaints([])).toBe('none')
  })

  test('benign pool / role taints → none (not colored)', () => {
    expect(classifyNodeTaints([t('node-role.kubernetes.io/control-plane')])).toBe('none')
    expect(classifyNodeTaints([t('dedicated', 'NoSchedule', 'gpu')])).toBe('none')
    expect(classifyNodeTaints([t('nvidia.com/gpu', 'NoSchedule')])).toBe('none')
  })

  describe('red — node torn down / down', () => {
    test('ToBeDeletedByClusterAutoscaler → error', () => {
      expect(classifyNodeTaints([t('ToBeDeletedByClusterAutoscaler', 'NoSchedule', '1784710033')])).toBe('error')
    })
    test('node.kubernetes.io/not-ready → error', () => {
      expect(classifyNodeTaints([t('node.kubernetes.io/not-ready', 'NoExecute')])).toBe('error')
    })
    test('node.kubernetes.io/unreachable → error', () => {
      expect(classifyNodeTaints([t('node.kubernetes.io/unreachable', 'NoExecute')])).toBe('error')
    })
    test('kubelet resource pressure (memory/disk/pid) → error', () => {
      expect(classifyNodeTaints([t('node.kubernetes.io/memory-pressure')])).toBe('error')
      expect(classifyNodeTaints([t('node.kubernetes.io/disk-pressure')])).toBe('error')
      expect(classifyNodeTaints([t('node.kubernetes.io/pid-pressure')])).toBe('error')
    })
  })

  describe('amber — candidate / cordoned', () => {
    test('DeletionCandidateOfClusterAutoscaler → warning', () => {
      expect(classifyNodeTaints([t('DeletionCandidateOfClusterAutoscaler', 'PreferNoSchedule', '1784709423')])).toBe('warning')
    })
    test('node.kubernetes.io/unschedulable (cordoned) → warning', () => {
      expect(classifyNodeTaints([t('node.kubernetes.io/unschedulable', 'NoSchedule')])).toBe('warning')
    })
  })

  describe('severity ranking', () => {
    test('red outranks amber when both present', () => {
      expect(classifyNodeTaints([
        t('DeletionCandidateOfClusterAutoscaler', 'PreferNoSchedule'),
        t('ToBeDeletedByClusterAutoscaler', 'NoSchedule'),
      ])).toBe('error')
    })
    test('amber outranks none (benign) when both present', () => {
      expect(classifyNodeTaints([
        t('node-role.kubernetes.io/control-plane'),
        t('node.kubernetes.io/unschedulable'),
      ])).toBe('warning')
    })
  })
})

describe('getNodeTaintColorClass', () => {
  test('maps severity → status token', () => {
    expect(getNodeTaintColorClass([t('ToBeDeletedByClusterAutoscaler')])).toBe('text-status-error')
    expect(getNodeTaintColorClass([t('node.kubernetes.io/unschedulable')])).toBe('text-status-warning')
    expect(getNodeTaintColorClass([t('dedicated', 'NoSchedule', 'gpu')])).toBe('text-muted-foreground')
    expect(getNodeTaintColorClass([])).toBe('text-muted-foreground')
  })
})
