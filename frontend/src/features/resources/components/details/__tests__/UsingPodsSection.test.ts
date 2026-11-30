/**
 * UsingPodsSection.test.ts — Unit tests for PVC pod filter logic.
 *
 * Tests the client-side filter: spec.volumes[].persistentVolumeClaim.claimName === pvcName.
 */

import { describe, test, expect } from 'vitest'

// =============================================================================
// Extracted filter logic — mirrors UsingPodsSection.vue computed
// =============================================================================

interface PodRow {
  name: string
  phase: string
  nodeName: string | undefined
}

function filterPodsByPvc(
  allPods: Record<string, unknown>[],
  pvcName: string,
): PodRow[] {
  return allPods
    .filter(pod => {
      const spec = pod.spec as Record<string, unknown> | undefined
      const volumes = (spec?.volumes ?? []) as Array<Record<string, unknown>>
      return volumes.some(v => {
        const pvc = v.persistentVolumeClaim as Record<string, unknown> | undefined
        return pvc?.claimName === pvcName
      })
    })
    .map(pod => {
      const metadata = pod.metadata as Record<string, unknown> | undefined
      const status = pod.status as Record<string, unknown> | undefined
      const spec = pod.spec as Record<string, unknown> | undefined
      return {
        name: (metadata?.name as string) ?? '—',
        phase: (status?.phase as string) ?? 'Unknown',
        nodeName: spec?.nodeName as string | undefined,
      }
    })
}

// =============================================================================
// Helpers
// =============================================================================

function makePod(
  name: string,
  claimNames: string[],
  phase: string = 'Running',
  nodeName?: string,
): Record<string, unknown> {
  return {
    metadata: { name },
    spec: {
      nodeName,
      volumes: claimNames.map((cn, i) => ({
        name: `vol-${i}`,
        persistentVolumeClaim: { claimName: cn },
      })),
    },
    status: { phase },
  }
}

// =============================================================================
// Tests
// =============================================================================

describe('UsingPodsSection — filterPodsByPvc', () => {
  test('includes pod with matching PVC claimName', () => {
    const pods = [makePod('pod-1', ['my-pvc'])]
    const result = filterPodsByPvc(pods, 'my-pvc')
    expect(result).toHaveLength(1)
    expect(result[0].name).toBe('pod-1')
  })

  test('excludes pod with different claimName', () => {
    const pods = [makePod('pod-1', ['other-pvc'])]
    const result = filterPodsByPvc(pods, 'my-pvc')
    expect(result).toHaveLength(0)
  })

  test('excludes pod with no PVC volumes', () => {
    const pods = [{
      metadata: { name: 'pod-no-pvc' },
      spec: {
        volumes: [{ name: 'config', configMap: { name: 'cfg' } }],
      },
      status: { phase: 'Running' },
    }]
    const result = filterPodsByPvc(pods, 'my-pvc')
    expect(result).toHaveLength(0)
  })

  test('excludes pod with no volumes at all', () => {
    const pods = [{ metadata: { name: 'pod-no-vol' }, spec: {}, status: { phase: 'Running' } }]
    const result = filterPodsByPvc(pods, 'my-pvc')
    expect(result).toHaveLength(0)
  })

  test('includes pod when one of multiple volumes matches', () => {
    const pods = [makePod('pod-multi', ['other-pvc', 'my-pvc'])]
    const result = filterPodsByPvc(pods, 'my-pvc')
    expect(result).toHaveLength(1)
  })

  test('returns correct fields (name, phase, nodeName)', () => {
    const pods = [makePod('pod-1', ['my-pvc'], 'Pending', 'node-1')]
    const result = filterPodsByPvc(pods, 'my-pvc')
    expect(result[0]).toEqual({
      name: 'pod-1',
      phase: 'Pending',
      nodeName: 'node-1',
    })
  })

  test('returns undefined nodeName when not scheduled', () => {
    const pods = [makePod('pod-1', ['my-pvc'], 'Pending')]
    const result = filterPodsByPvc(pods, 'my-pvc')
    expect(result[0].nodeName).toBeUndefined()
  })

  test('returns empty for empty input', () => {
    expect(filterPodsByPvc([], 'my-pvc')).toEqual([])
  })
})
