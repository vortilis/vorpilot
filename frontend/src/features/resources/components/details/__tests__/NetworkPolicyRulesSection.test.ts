/**
 * NetworkPolicyRulesSection.test.ts — Unit tests for NetworkPolicy rules parsing.
 *
 * Tests podSelector chip generation, policyTypes, ingress/egress rule parsing.
 */

import { describe, test, expect } from 'vitest'

interface PolicyRow { peers: string[]; ports: string }

function parsePodSelectorChips(spec: Record<string, unknown> | undefined): string[] {
  const sel = spec?.podSelector as Record<string, unknown> | undefined
  if (!sel) return []
  const ml = sel.matchLabels as Record<string, string> | undefined
  if (!ml) return []
  return Object.entries(ml).map(([k, v]) => `${k}=${v}`)
}

function parsePolicyRules(ruleArray: unknown, peerKey: 'from' | 'to'): PolicyRow[] {
  if (!Array.isArray(ruleArray)) return []
  return (ruleArray as Record<string, unknown>[]).map(rule => {
    const peers: string[] = []
    const peerList = rule[peerKey] as Record<string, unknown>[] | undefined
    for (const p of peerList ?? []) {
      if (p.ipBlock) {
        const ipb = p.ipBlock as Record<string, string>
        peers.push(`cidr:${ipb.cidr}`)
      } else if (p.podSelector) {
        const ml = (p.podSelector as Record<string, Record<string, string>>).matchLabels
        if (ml) peers.push(...Object.entries(ml).map(([k, v]) => `pod:${k}=${v}`))
        else peers.push('pod:any')
      } else if (p.namespaceSelector) {
        const ml = (p.namespaceSelector as Record<string, Record<string, string>>).matchLabels
        if (ml) peers.push(...Object.entries(ml).map(([k, v]) => `ns:${k}=${v}`))
        else peers.push('ns:any')
      }
    }
    const portList = rule.ports as Record<string, unknown>[] | undefined
    const portsStr = (portList ?? []).map(p => {
      const proto = (p.protocol as string) ?? 'TCP'
      const port = p.port != null ? String(p.port) : 'any'
      return `${proto}:${port}`
    }).join(', ')
    return { peers, ports: portsStr }
  })
}

describe('NetworkPolicyRulesSection — parsePodSelectorChips', () => {
  test('empty podSelector returns empty', () => {
    expect(parsePodSelectorChips({ podSelector: {} })).toEqual([])
  })

  test('absent podSelector returns empty', () => {
    expect(parsePodSelectorChips({})).toEqual([])
  })

  test('matchLabels rendered as key=value chips', () => {
    const chips = parsePodSelectorChips({ podSelector: { matchLabels: { app: 'web', tier: 'frontend' } } })
    expect(chips).toContain('app=web')
    expect(chips).toContain('tier=frontend')
  })
})

describe('NetworkPolicyRulesSection — parsePolicyRules', () => {
  test('absent ingress returns empty', () => {
    expect(parsePolicyRules(undefined, 'from')).toEqual([])
  })

  test('ipBlock CIDR peer', () => {
    const rows = parsePolicyRules(
      [{ from: [{ ipBlock: { cidr: '10.0.0.0/8' } }], ports: [{ protocol: 'TCP', port: 443 }] }],
      'from',
    )
    expect(rows[0].peers).toEqual(['cidr:10.0.0.0/8'])
    expect(rows[0].ports).toBe('TCP:443')
  })

  test('podSelector peer with matchLabels', () => {
    const rows = parsePolicyRules(
      [{ from: [{ podSelector: { matchLabels: { role: 'db' } } }] }],
      'from',
    )
    expect(rows[0].peers).toEqual(['pod:role=db'])
  })

  test('podSelector without matchLabels produces pod:any', () => {
    const rows = parsePolicyRules(
      [{ from: [{ podSelector: {} }] }],
      'from',
    )
    expect(rows[0].peers).toEqual(['pod:any'])
  })

  test('namespaceSelector peer', () => {
    const rows = parsePolicyRules(
      [{ to: [{ namespaceSelector: { matchLabels: { env: 'prod' } } }] }],
      'to',
    )
    expect(rows[0].peers).toEqual(['ns:env=prod'])
  })

  test('no peers produces empty peers array', () => {
    const rows = parsePolicyRules([{ ports: [{ port: 80 }] }], 'from')
    expect(rows[0].peers).toEqual([])
  })

  test('no ports produces empty ports string', () => {
    const rows = parsePolicyRules([{ from: [{ podSelector: {} }] }], 'from')
    expect(rows[0].ports).toBe('')
  })
})
