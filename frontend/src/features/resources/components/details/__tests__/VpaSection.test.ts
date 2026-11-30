/**
 * VpaSection.test.ts — Unit tests for VerticalPodAutoscaler section parsing.
 *
 * Tests targetRef, updateMode, containerPolicies, and recommendations extraction.
 * Uses formatCpuSmart/formatMemHuman from k8sResourceParsers.
 */

import { describe, test, expect } from 'vitest'
import { formatCpuSmart, formatMemHuman } from '@/lib/k8sResourceParsers'

interface ContainerPolicy {
  container: string; mode: string
  minCpu: string; maxCpu: string; minMem: string; maxMem: string
}
interface Recommendation {
  container: string
  cpuTarget: string; cpuLower: string; cpuUpper: string
  memTarget: string; memLower: string; memUpper: string
}

function parseTargetRef(spec: Record<string, unknown> | undefined): string | null {
  const ref = spec?.targetRef as Record<string, string> | undefined
  return ref ? `${ref.kind}/${ref.name}` : null
}

function parseUpdateMode(spec: Record<string, unknown> | undefined): string | null {
  const policy = spec?.updatePolicy as Record<string, string> | undefined
  return policy?.updateMode ?? null
}

function parseContainerPolicies(spec: Record<string, unknown> | undefined): ContainerPolicy[] {
  const raw = spec?.resourcePolicy as Record<string, unknown> | undefined
  const containers = raw?.containerPolicies as Record<string, unknown>[] | undefined
  if (!containers) return []
  return containers.map(c => {
    const minAllowed = c.minAllowed as Record<string, string> | undefined
    const maxAllowed = c.maxAllowed as Record<string, string> | undefined
    return {
      container: (c.containerName as string) ?? '—',
      mode: (c.mode as string) ?? 'Auto',
      minCpu: minAllowed?.cpu ? formatCpuSmart(minAllowed.cpu) : '—',
      maxCpu: maxAllowed?.cpu ? formatCpuSmart(maxAllowed.cpu) : '—',
      minMem: minAllowed?.memory ? formatMemHuman(minAllowed.memory) : '—',
      maxMem: maxAllowed?.memory ? formatMemHuman(maxAllowed.memory) : '—',
    }
  })
}

function parseRecommendations(status: Record<string, unknown> | undefined): Recommendation[] {
  const recs = status?.recommendation as Record<string, unknown> | undefined
  const containerRecs = recs?.containerRecommendations as Record<string, unknown>[] | undefined
  if (!containerRecs) return []
  function res(obj: Record<string, string> | undefined, key: 'cpu' | 'memory', fmt: (v: string) => string): string {
    return obj?.[key] ? fmt(obj[key]) : '—'
  }
  return containerRecs.map(c => ({
    container: (c.containerName as string) ?? '—',
    cpuTarget: res(c.target as Record<string, string>, 'cpu', formatCpuSmart),
    cpuLower: res(c.lowerBound as Record<string, string>, 'cpu', formatCpuSmart),
    cpuUpper: res(c.upperBound as Record<string, string>, 'cpu', formatCpuSmart),
    memTarget: res(c.target as Record<string, string>, 'memory', formatMemHuman),
    memLower: res(c.lowerBound as Record<string, string>, 'memory', formatMemHuman),
    memUpper: res(c.upperBound as Record<string, string>, 'memory', formatMemHuman),
  }))
}

describe('VpaSection — parseTargetRef', () => {
  test('formats kind/name', () => {
    expect(parseTargetRef({ targetRef: { kind: 'Deployment', name: 'web' } })).toBe('Deployment/web')
  })

  test('returns null when absent', () => {
    expect(parseTargetRef({})).toBeNull()
  })
})

describe('VpaSection — parseUpdateMode', () => {
  test('returns updateMode', () => {
    expect(parseUpdateMode({ updatePolicy: { updateMode: 'Auto' } })).toBe('Auto')
  })

  test('returns null when absent', () => {
    expect(parseUpdateMode({})).toBeNull()
  })
})

describe('VpaSection — parseContainerPolicies', () => {
  test('returns empty when no resourcePolicy', () => {
    expect(parseContainerPolicies({})).toEqual([])
  })

  test('formats CPU and memory using formatCpuSmart/formatMemHuman', () => {
    const policies = parseContainerPolicies({
      resourcePolicy: {
        containerPolicies: [{
          containerName: 'app',
          mode: 'Auto',
          minAllowed: { cpu: '100m', memory: '128Mi' },
          maxAllowed: { cpu: '2', memory: '4Gi' },
        }],
      },
    })
    expect(policies).toHaveLength(1)
    expect(policies[0].container).toBe('app')
    expect(policies[0].minCpu).toBe('100m')
    expect(policies[0].maxCpu).toBe(formatCpuSmart('2'))
    expect(policies[0].minMem).toBe(formatMemHuman('128Mi'))
    expect(policies[0].maxMem).toBe(formatMemHuman('4Gi'))
  })

  test('missing limits show dash', () => {
    const policies = parseContainerPolicies({
      resourcePolicy: {
        containerPolicies: [{ containerName: 'sidecar' }],
      },
    })
    expect(policies[0].minCpu).toBe('—')
    expect(policies[0].maxMem).toBe('—')
  })
})

describe('VpaSection — parseRecommendations', () => {
  test('returns empty when no recommendation', () => {
    expect(parseRecommendations({})).toEqual([])
  })

  test('formats target/lower/upper bounds', () => {
    const recs = parseRecommendations({
      recommendation: {
        containerRecommendations: [{
          containerName: 'app',
          target: { cpu: '250m', memory: '256Mi' },
          lowerBound: { cpu: '100m', memory: '128Mi' },
          upperBound: { cpu: '500m', memory: '512Mi' },
        }],
      },
    })
    expect(recs).toHaveLength(1)
    expect(recs[0].container).toBe('app')
    expect(recs[0].cpuTarget).toBe('250m')
    expect(recs[0].memTarget).toBe(formatMemHuman('256Mi'))
  })

  test('missing bounds show dash', () => {
    const recs = parseRecommendations({
      recommendation: {
        containerRecommendations: [{ containerName: 'app', target: { cpu: '100m' } }],
      },
    })
    expect(recs[0].cpuLower).toBe('—')
    expect(recs[0].memTarget).toBe('—')
  })
})
