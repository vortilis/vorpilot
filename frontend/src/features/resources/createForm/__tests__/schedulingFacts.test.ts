/**
 * schedulingFacts.test.ts — the Scheduling section's facts: how many nodes the
 * pods can run on (a DaemonSet's extra tolerations counted; a node by name
 * replacing the count), and pod rules whose labels went stale after a rename.
 */
import { describe, expect, it } from 'vitest'
import { nodeFit, staleRuleLabels } from '../schedulingFacts'
import { daemonSetTolerations, type NodeInfo } from '../../affinity/nodeScheduling'
import { formFromPodSpec, type PodRule } from '../../affinity/affinityModel'

const node = (name: string, taints: NodeInfo['taints'] = []): NodeInfo => ({ name, labels: {}, taints, unschedulable: false })
const tainted = node('busy', [{ key: 'node.kubernetes.io/disk-pressure', value: '', effect: 'NoSchedule' }])

describe('nodeFit', () => {
  it('counts the nodes the rules allow, a DaemonSet’s own tolerations included', () => {
    const nodes = [node('a'), tainted]
    const rules = formFromPodSpec({})
    expect(nodeFit(nodes, rules, [], '')).toEqual({ kind: 'count', fitting: 1, total: 2 })
    expect(nodeFit(nodes, rules, daemonSetTolerations(false), '')).toEqual({ kind: 'count', fitting: 2, total: 2 })
  })

  it('says where the pods go when a node is named, rules aside', () => {
    expect(nodeFit([tainted], formFromPodSpec({ nodeSelector: { disk: 'ssd' } }), [], 'busy')).toEqual({ kind: 'named', name: 'busy', exists: true })
    expect(nodeFit([tainted], formFromPodSpec({}), [], 'gone')).toEqual({ kind: 'named', name: 'gone', exists: false })
  })
})

describe('staleRuleLabels', () => {
  const rule = (labels: Record<string, string>): PodRule => ({
    kind: 'anti-affinity', mode: 'preferred', weight: 100, topologyKey: 'kubernetes.io/hostname',
    matchLabels: Object.entries(labels).map(([key, value]) => ({ key, value })), expressions: [], kept: {},
  })

  it('points out a rule naming a key of the pods with another value', () => {
    expect(staleRuleLabels([rule({ app: 'web' })], { app: 'web-api' })).toEqual(['app=web'])
  })

  it('leaves alone rules about other pods and rules that match', () => {
    expect(staleRuleLabels([rule({ app: 'web-api' }), rule({ role: 'cache' })], { app: 'web-api' })).toEqual([])
  })
})
