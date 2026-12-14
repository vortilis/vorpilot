/**
 * upgradeMarkdown.test.ts — the report as Markdown: the whole path whatever
 * the target, sections in the tab's order, every listed object and the rest
 * counted, the support and coverage tables, stale data, the reports with
 * nothing to show, text from the cluster that cannot break the markup, and
 * the file name.
 */
import { describe, expect, it } from 'vitest'
import type { UpgradeReport } from '@/services/adapters/types-upgrade'
import { code, escapeText, escapeWithLinks, upgradeMarkdown, upgradeMarkdownFileName } from '../upgradeMarkdown'
import { finding, sampleReport, thirdPartyComponent } from './upgradeFixtures'

const ctx = { clusterId: 'prod', clusterName: 'prod', target: '1.32', now: new Date('2026-12-14T10:00:00Z') }

function small(): UpgradeReport {
  return sampleReport({
    steps: [{ from: '1.31', to: '1.32', available: true, noApiData: false }],
    findings: [
      finding('', 'blocker', {
        check: 'drain-local-volumes', title: 'Pods on node-local volumes', detail: 'EKS replaces the node.',
        action: 'Move the data.', timing: 'before-nodes', evidence: ['Seen on 2 nodes.'],
        objects: [{ kind: 'Pod', resourceType: 'pods', namespace: 'db', name: 'db-0' }], moreObjects: 3,
      }),
      finding('1.32', 'warning', { title: 'Writers of flowcontrol v1beta3', action: 'Update flux.' }),
    ],
    coverage: [
      { check: 'support', state: 'checked', note: '', scanned: 0, total: 0 },
      { check: 'drain-pods', state: 'partial', note: 'Too many pods to read them all.', scanned: 20000, total: 25000 },
    ],
    support: [
      { minor: '1.31', product: 'Amazon EKS', listed: true, released: '2024-09-26', phases: [{ name: 'Standard support', end: '2025-11-26' }] },
      { minor: '1.32', product: 'Amazon EKS', listed: false, released: '', phases: [] },
    ],
    components: [],
  })
}

describe('upgradeMarkdown', () => {
  it('writes the report in the tab order', () => {
    expect(upgradeMarkdown(small(), ctx)).toBe(`# Upgrade readiness: prod

- Cluster: \`prod\`
- Platform: Amazon EKS, Kubernetes \`v1.31.4-eks-a737599\`
- Checked: 2026-12-13 12:00 UTC
- Built-in data as of 2026-12-13
- Path: 1.31 → 1.32, one minor at a time; target picked in the app: 1.32
- API checks cover Kubernetes up to 1.37

## Summary

| | Blockers | Warnings | Info | Notes |
|---|---:|---:|---:|---|
| Whatever the target | 1 | 0 | 0 |  |
| 1.31 → 1.32 | 0 | 1 | 0 |  |

## Support

| Version | Product | Released | Support |
|---|---|---|---|
| 1.31 (current) | Amazon EKS | 2024-09-26 | Standard support until 2025-11-26 |
| 1.32 | Amazon EKS |  | No dates in the data. |

## Whatever the target

### Blocker: Pods on node-local volumes

EKS replaces the node.

- Seen on 2 nodes.

**Before the node upgrade:** Move the data.

Objects:

- Pod \`db/db-0\`
- and 3 more not listed

## 1.31 → 1.32 (target)

### Warning: Writers of flowcontrol v1beta3

Update flux.

## What was checked

| Check | Result | Note | Scanned |
|---|---|---|---|
| Support dates | Checked |  |  |
| Pods a drain cannot move | Partly checked | Too many pods to read them all. | 20000 of 25000 |
`)
  })

  it('covers every step whatever the target, the steps the platform lacks, the add-ons apart', () => {
    const text = upgradeMarkdown(sampleReport(), { ...ctx, target: '1.33' })
    expect(text).toContain('## 1.31 → 1.32\n')
    expect(text).toContain('## 1.32 → 1.33 (target)')
    expect(text).toContain('## 1.33 → 1.34\n\n_Not available on Amazon EKS yet._')
    expect(text).toContain('| 1.33 → 1.34 | 1 | 0 | 0 | Not available on Amazon EKS yet |')
    expect(text).toContain('| Add-on APIs | 0 | 0 | 1 | Not removed by this upgrade |')
    expect(text.indexOf('## Add-on APIs — not removed by this upgrade')).toBeGreaterThan(text.indexOf('## 1.33 → 1.34'))
    expect(text).toContain('- Installed by Helm release kube-system/widget-operator.')
    expect(text).toContain('| PodDisruptionBudgets | No access | No permission to list PodDisruptionBudgets. |  |')
  })

  it('lists the components with their status on every step, before what was checked', () => {
    const text = upgradeMarkdown(sampleReport(), ctx)
    expect(text).toContain([
      '## Components',
      '',
      '| Component | Version | Installed as | Default now | 1.32 | 1.33 | 1.34 |',
      '|---|---|---|---|---|---|---|',
      '| [CoreDNS](https://docs.aws.amazon.com/eks/) | `v1.11.1-eksbuild.3` | EKS add-on | `v1.11.1-eksbuild.3` | Runs | Does not run | Does not run |',
      '| kube-proxy | unknown | By hand or another tool | `v1.31.2-eksbuild.3` | Unknown | Unknown | Unknown |',
    ].join('\n'))
    expect(text.indexOf('## Components')).toBeLessThan(text.indexOf('## What was checked'))
    const helm = sampleReport()
    helm.components[0] = { ...helm.components[0], install: 'helm', helmRelease: 'kube-system/dns', defaultVersion: '' }
    expect(upgradeMarkdown(helm, ctx)).toContain('| `v1.11.1-eksbuild.3` | Helm `kube-system/dns` | — |')
    expect(upgradeMarkdown(sampleReport({ components: [] }), ctx)).not.toContain('## Components')

    // A tag or a release annotation is the cluster's text: a pipe must not split the row.
    const piped = sampleReport()
    piped.components[0] = { ...piped.components[0], version: 'v1|x', install: 'helm', helmRelease: 'ns/a|b' }
    expect(upgradeMarkdown(piped, ctx)).toContain('| `v1\\|x` | Helm `ns/a\\|b` |')
  })

  it('keeps an address in evidence a working link, the rest escaped', () => {
    const url = 'https://github.com/example/project/blob/master/docs/Release_Management.md#supported-kubernetes-versions'
    expect(escapeWithLinks(`Compatibility: ${url} (checked 2026-12-14).`)).toBe(`Compatibility: <${url}> (checked 2026-12-14).`)
    expect(escapeWithLinks('Announcement: https://kubernetes.io/blog/2025/11/11/ingress-nginx-retirement/'))
      .toBe('Announcement: <https://kubernetes.io/blog/2025/11/11/ingress-nginx-retirement/>')
    expect(escapeWithLinks('Image a_b:1 at https://x.test/a_b.')).toBe('Image a\\_b:1 at <https://x.test/a_b>.')
    expect(escapeWithLinks('No address *here*')).toBe(escapeText('No address *here*'))
    const report = sampleReport({ findings: [finding('1.32', 'warning', { evidence: [`Compatibility: ${url} (checked 2026-12-14).`] })] })
    expect(upgradeMarkdown(report, ctx)).toContain(`- Compatibility: <${url}> (checked 2026-12-14).`)
  })

  it('has no Default now column without a default, says Not declared, links only an https source', () => {
    const text = upgradeMarkdown(sampleReport({ components: [thirdPartyComponent()] }), ctx)
    expect(text).toContain([
      '| Component | Version | Installed as | 1.32 | 1.33 | 1.34 |',
      '|---|---|---|---|---|---|',
      '| [cert-manager](https://cert-manager.io/docs/releases/) | `v1.15.3` | Helm `infra/cm` | Runs | Not declared | Not declared |',
    ].join('\n'))
    const odd = thirdPartyComponent()
    odd.source = 'javascript:alert(1)'
    expect(upgradeMarkdown(sampleReport({ components: [odd] }), ctx)).toContain('| cert-manager | `v1.15.3` |')
    odd.source = 'https://example.test/a_(b)|c'
    expect(upgradeMarkdown(sampleReport({ components: [odd] }), ctx)).toContain('| [cert-manager](https://example.test/a_%28b%29%7Cc) |')
  })

  it('says when a step found nothing and when no API data covers it', () => {
    const text = upgradeMarkdown(sampleReport({
      steps: [{ from: '1.31', to: '1.32', available: true, noApiData: true }], findings: [],
    }), ctx)
    expect(text).toContain('## 1.31 → 1.32 (target)\n\n_API checks do not cover this step._\n\nNothing found for this step.')
  })

  it('names the cluster and its id apart, marks old data, says when nothing is newer', () => {
    const text = upgradeMarkdown(sampleReport({ steps: [], findings: [], dataDate: '2026-01-01' }), {
      ...ctx, clusterName: 'Production', target: null,
    })
    expect(text).toContain('# Upgrade readiness: Production')
    expect(text).toContain('- Cluster: Production (`prod`)')
    expect(text).toContain('- Built-in data as of 2026-01-01 (older than 120 days: may be out of date)')
    expect(text).toContain('- No newer Kubernetes version is known as of 2026-01-01.')
    expect(text).not.toContain('## Summary')
  })

  it('gives only the reason when the check does not apply', () => {
    const text = upgradeMarkdown(sampleReport({
      platform: 'openshift', notApplicable: 'OpenShift upgrades go through its own update channels and checks.', coverage: [],
    }), ctx)
    expect(text).toContain('- Platform: OpenShift')
    expect(text).toContain('\n\nOpenShift upgrades go through its own update channels and checks.\n')
    expect(text).not.toContain('Path:')
    expect(text).not.toContain('##')
  })

  it('shows a check the app does not know by its id', () => {
    const text = upgradeMarkdown(sampleReport({ coverage: [{ check: 'new-check', state: 'checked', note: '', scanned: 0, total: 0 }] }), ctx)
    expect(text).toContain('| new-check | Checked |')
  })

  it('keeps text from the cluster from breaking the markup', () => {
    const text = upgradeMarkdown(sampleReport({
      findings: [finding('', 'warning', {
        title: 'Written by *flux* | `kubectl`', evidence: ['Manager <script>\nline two'],
        objects: [{ kind: 'ConfigMap', resourceType: '', namespace: 'a', name: 'odd`name' }],
      })],
      coverage: [{ check: 'drain-pdb', state: 'failed', note: 'Could not list: a|b\nc', scanned: 0, total: 0 }],
    }), ctx)
    expect(text).toContain('### Warning: Written by \\*flux\\* \\| \\`kubectl\\`')
    expect(text).toContain('- Manager \\<script\\> line two')
    expect(text).toContain('- ConfigMap ``a/odd`name``')
    expect(text).toContain('| Could not list: a\\|b c |')
  })
})

describe('escapeText and code', () => {
  it('escapes markup, entities and line-start markers', () => {
    expect(escapeText('a_b [x](y) &amp; & c')).toBe('a\\_b \\[x\\](y) &amp;amp; & c')
    expect(escapeText('# not a heading')).toBe('\\# not a heading')
    expect(escapeText('## nor this')).toBe('\\#\\# nor this')
    expect(escapeText('Upgrade to C #'), 'not a closing sequence of a heading').toBe('Upgrade to C \\#')
    expect(escapeText('- not a list')).toBe('\\- not a list')
    expect(escapeText('---'), 'not a rule').toBe('\\---')
    expect(escapeText('--'), 'not a rule after a list marker').toBe('\\--')
    expect(escapeText('=')).toBe('\\=')
    expect(escapeText('1. not a list')).toBe('1\\. not a list')
    expect(escapeText('1.31 is fine')).toBe('1.31 is fine')
    expect(escapeText('my~tool~ and ~~~'), 'no strikethrough, no fence').toBe('my\\~tool\\~ and \\~\\~\\~')
    expect(escapeText('    indented\tcode'), 'no indented code block').toBe('indented\tcode')
    expect(escapeText('a\rb\r\nc\nd'), 'every line ending').toBe('a b c d')
  })

  it('fences inline code past its backticks, nothing for no text', () => {
    expect(code('db/db-0')).toBe('`db/db-0`')
    expect(code('a``b')).toBe('```a``b```')
    expect(code('`edge')).toBe('`` `edge ``')
    expect(code('a\rb')).toBe('`a b`')
    expect(code('')).toBe('')
  })

  it('keeps every table row to its columns', () => {
    const text = upgradeMarkdown(sampleReport({
      coverage: [{ check: 'drain-pdb', state: 'failed', note: 'a\rb | c', scanned: 0, total: 0 }],
      support: [{ minor: '1.31', product: 'EKS|x', listed: true, released: '2024|01', phases: [] }],
    }), ctx)
    // Each table: every row has its header's count of unescaped pipes.
    for (const table of text.split(/\n(?!\|)/).filter((block) => block.startsWith('|'))) {
      const pipes = table.split('\n').map((row) => row.replace(/\\\|/g, '').split('|').length)
      expect(new Set(pipes).size, table).toBe(1)
    }
    expect(text).toContain('| 1.31 (current) | EKS\\|x | 2024\\|01 |')
    expect(text).toContain('| PodDisruptionBudgets | Failed | a b \\| c |  |')
  })

  it('counts a fully read check as the tab does', () => {
    const text = upgradeMarkdown(sampleReport({ coverage: [{ check: 'drain-pods', state: 'checked', note: '', scanned: 120, total: 120 }] }), ctx)
    expect(text).toContain('| Pods a drain cannot move | Checked |  | 120 |')
  })
})

describe('upgradeMarkdownFileName', () => {
  it('names the cluster, the minor and the local time, unsafe characters replaced', () => {
    const now = new Date(2026, 11, 14, 9, 5, 7)
    expect(upgradeMarkdownFileName('prod', '1.31', now)).toBe('upgrade-readiness-prod-1.31-20261214-090507.md')
    expect(upgradeMarkdownFileName('arn:aws:eks:eu-west-1:123:cluster/prod', '1.31', now))
      .toBe('upgrade-readiness-arn-aws-eks-eu-west-1-123-cluster-prod-1.31-20261214-090507.md')
    expect(upgradeMarkdownFileName('../', '1.31', now)).toBe('upgrade-readiness-cluster-1.31-20261214-090507.md')
    expect(upgradeMarkdownFileName('x'.repeat(300), '1.31', now)).toBe(`upgrade-readiness-${'x'.repeat(100)}-1.31-20261214-090507.md`)
  })
})
