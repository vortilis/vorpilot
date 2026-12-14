/**
 * upgradeMarkdown.ts — the whole upgrade report as Markdown, for a ticket, a
 * change request or a chat: every step up to the newest known minor (the
 * target picked in the tab named in the header), each finding with its
 * detail, evidence, action and every object the report lists, the support
 * dates, the recognised components with their status on each step, and what
 * was checked. Text that comes from the cluster (names, evidence, notes) is
 * escaped so it cannot break the markup or a table. Pure: the tab calls it
 * when asked, nothing keeps the text.
 */
import type { UpgradeFinding, UpgradeObject, UpgradeReport } from '@/services/adapters/types-upgrade'
import { fileStamp } from '@/lib/tableCsv'
import {
  CHECK_TITLES, COMPONENT_STATUS_LABELS, COVERAGE_LABELS, INSTALL_LABELS, PLATFORM_TITLES, SEVERITY_LABELS,
  STALE_DATA_DAYS, TIMING_LABELS, countedText, dataAsOf, isStale, phasesText, viewOf,
} from './upgradeView'

export interface UpgradeMarkdownContext {
  /** The cluster's id (its key in the app's URLs). */
  clusterId: string
  /** The cluster's display name; the id when it has none. */
  clusterName: string
  /** The target picked in the tab; null when there is none. */
  target: string | null
  now: Date
}

/** Any CommonMark line ending: \r\n, \r or \n. */
const LINE_ENDING = /\r\n?|\n/g

/**
 * Escapes text for Markdown prose, headings, list items and table cells: one
 * line, no leading spaces (an indented code block); emphasis, strikethrough,
 * code, links, HTML, headings, table pipes and entities kept literal; a list,
 * rule or setext marker at its start too.
 */
export function escapeText(text: string): string {
  return text
    .replace(LINE_ENDING, ' ')
    .trim()
    .replace(/[\\`*_[\]<>|~#]/g, '\\$&')
    .replace(/&(?=#?[A-Za-z0-9]+;)/g, '&amp;')
    .replace(/^([+=-])/, '\\$1')
    .replace(/^(\d+)([.)])(?=\s|$)/, '$1\\$2')
}

/** An https address in evidence, without the punctuation that ends a sentence. */
const URL_PATTERN = /https:\/\/[^\s<>`|]*[^\s<>`|.,;:)]/g

/**
 * escapeText, with every https address an autolink: escaping inside one
 * ("Release\_Management.md") would break it, an autolink keeps it literal.
 * Addresses in evidence are the check's own (where its data comes from):
 * Kubernetes names cannot hold one.
 */
export function escapeWithLinks(text: string): string {
  let out = escapeText(text)
  for (const url of new Set(text.match(URL_PATTERN) ?? [])) {
    out = out.split(escapeText(url)).join(`<${url}>`)
  }
  return out
}

/** Inline code, fenced by more backticks than the text holds; '' for no text. */
export function code(text: string): string {
  const flat = text.replace(LINE_ENDING, ' ')
  if (!flat) return ''
  const longest = Math.max(0, ...(flat.match(/`+/g) ?? []).map((run) => run.length))
  const fence = '`'.repeat(longest + 1)
  const pad = flat.startsWith('`') || flat.endsWith('`') ? ' ' : ''
  return `${fence}${pad}${flat}${pad}${fence}`
}

/** The report as Markdown. */
export function upgradeMarkdown(report: UpgradeReport, ctx: UpgradeMarkdownContext): string {
  const lines: string[] = []
  const platform = PLATFORM_TITLES[report.platform] ?? report.platform
  header(lines, report, ctx, platform)
  if (report.notApplicable) {
    lines.push('', escapeText(report.notApplicable))
    coverage(lines, report)
    return finish(lines)
  }

  const last = report.steps.at(-1)?.to ?? null
  const view = viewOf(report, last)
  summary(lines, view, platform)
  support(lines, report)
  if (view.general.length > 0) {
    lines.push('', '## Whatever the target')
    view.general.forEach((f) => finding(lines, f))
  }
  for (const { step, findings } of view.steps) {
    lines.push('', `## ${step.from} → ${step.to}${step.to === ctx.target ? ' (target)' : ''}`)
    if (!step.available) lines.push('', `_Not available on ${escapeText(platform)} yet._`)
    if (step.noApiData) lines.push('', '_API checks do not cover this step._')
    if (findings.length === 0) lines.push('', 'Nothing found for this step.')
    findings.forEach((f) => finding(lines, f))
  }
  if (view.addons.length > 0) {
    lines.push('', '## Add-on APIs — not removed by this upgrade')
    view.addons.forEach((f) => finding(lines, f))
  }
  components(lines, report)
  coverage(lines, report)
  return finish(lines)
}

function finish(lines: string[]): string {
  return `${lines.join('\n')}\n`
}

function header(lines: string[], report: UpgradeReport, ctx: UpgradeMarkdownContext, platform: string) {
  const name = ctx.clusterName || ctx.clusterId
  lines.push(`# Upgrade readiness: ${escapeText(name)}`, '')
  lines.push(name === ctx.clusterId
    ? `- Cluster: ${code(ctx.clusterId)}`
    : `- Cluster: ${escapeText(name)} (${code(ctx.clusterId)})`)
  lines.push(`- Platform: ${escapeText(platform)}, Kubernetes ${code(report.serverVersion)}`)
  const checked = utcMinute(report.checkedAt)
  if (checked) lines.push(`- Checked: ${checked}`)
  const asOf = dataAsOf(report)
  lines.push(`- Built-in data as of ${asOf}${isStale(asOf, ctx.now) ? ` (older than ${STALE_DATA_DAYS} days: may be out of date)` : ''}`)
  if (report.notApplicable) return
  const first = report.steps[0]
  const last = report.steps.at(-1)
  if (first && last) {
    lines.push(`- Path: ${first.from} → ${last.to}, one minor at a time${ctx.target ? `; target picked in the app: ${ctx.target}` : ''}`)
  } else {
    lines.push(`- No newer Kubernetes version is known as of ${report.dataDate}.`)
  }
  lines.push(`- API checks cover Kubernetes up to ${report.apiDataMinor}`)
}

function summary(lines: string[], view: ReturnType<typeof viewOf>, platform: string) {
  if (view.steps.length === 0 && view.general.length === 0 && view.addons.length === 0) return
  lines.push('', '## Summary', '', '| | Blockers | Warnings | Info | Notes |', '|---|---:|---:|---:|---|')
  const row = (label: string, findings: UpgradeFinding[], notes: string[]) => {
    const count = (severity: UpgradeFinding['severity']) => findings.filter((f) => f.severity === severity).length
    lines.push(`| ${label} | ${count('blocker')} | ${count('warning')} | ${count('info')} | ${notes.join('; ')} |`)
  }
  if (view.general.length > 0) row('Whatever the target', view.general, [])
  for (const { step, findings } of view.steps) {
    const notes = [
      ...(step.available ? [] : [`Not available on ${escapeText(platform)} yet`]),
      ...(step.noApiData ? ['API checks do not cover this step'] : []),
    ]
    row(`${step.from} → ${step.to}`, findings, notes)
  }
  if (view.addons.length > 0) row('Add-on APIs', view.addons, ['Not removed by this upgrade'])
}

function support(lines: string[], report: UpgradeReport) {
  if (report.support.length === 0) return
  lines.push('', '## Support', '', '| Version | Product | Released | Support |', '|---|---|---|---|')
  report.support.forEach((s, i) => {
    const version = i === 0 ? `${s.minor} (current)` : s.minor
    lines.push(`| ${version} | ${escapeText(s.product)} | ${escapeText(s.released)} | ${escapeText(phasesText(s))} |`)
  })
}

function finding(lines: string[], f: UpgradeFinding) {
  lines.push('', `### ${SEVERITY_LABELS[f.severity]}: ${escapeText(f.title)}`)
  if (f.detail) lines.push('', escapeText(f.detail))
  if (f.evidence.length > 0) {
    lines.push('')
    f.evidence.forEach((line) => lines.push(`- ${escapeWithLinks(line)}`))
  }
  if (f.action) {
    const timing = TIMING_LABELS[f.timing]
    lines.push('', timing ? `**${timing}:** ${escapeText(f.action)}` : escapeText(f.action))
  }
  if (f.objects.length > 0 || f.moreObjects > 0) {
    lines.push('', 'Objects:', '')
    f.objects.forEach((o) => lines.push(`- ${objectText(o)}`))
    if (f.moreObjects > 0) lines.push(`- and ${f.moreObjects} more not listed`)
  }
}

function objectText(o: UpgradeObject): string {
  return `${escapeText(o.kind)} ${code(o.namespace ? `${o.namespace}/${o.name}` : o.name)}`
}

/**
 * The components with their status on every step; what to do is in the steps'
 * findings. Each title links to its compatibility data; the EKS default
 * version has a column only when some component has one.
 */
function components(lines: string[], report: UpgradeReport) {
  if (report.components.length === 0) return
  const steps = report.steps.map((s) => s.to)
  const defaults = report.components.some((c) => c.defaultVersion)
  lines.push('', '## Components', '',
    `| Component | Version | Installed as |${defaults ? ' Default now |' : ''}${steps.map((to) => ` ${to} |`).join('')}`,
    `|---|---|---|${defaults ? '---|' : ''}${steps.map(() => '---|').join('')}`)
  for (const c of report.components) {
    const title = sourceLink(escapeText(c.title), c.source)
    const version = c.version ? cellCode(c.version) : 'unknown'
    const installed = escapeText(INSTALL_LABELS[c.install] ?? c.install) + (c.helmRelease ? ` ${cellCode(c.helmRelease)}` : '')
    const defaultCell = defaults ? ` ${cellCode(c.defaultVersion) || '—'} |` : ''
    const cells = steps.map((to) => {
      const step = c.steps.find((s) => s.to === to)
      return step ? ` ${COMPONENT_STATUS_LABELS[step.status] ?? step.status} |` : ' |'
    })
    lines.push(`| ${title} | ${version} | ${installed} |${defaultCell}${cells.join('')}`)
  }
}

/** Characters that would end a Markdown link or a GFM cell, percent-encoded. */
const LINK_ESCAPES: Record<string, string> = { '(': '%28', ')': '%29', '|': '%7C' }

/** text linked to an https source; text alone for anything else. */
function sourceLink(text: string, source: string): string {
  if (!/^https:\/\/[^\s]+$/.test(source)) return text
  return `[${text}](${source.replace(/[()|]/g, (ch) => LINK_ESCAPES[ch])})`
}

/** Inline code in a table cell: a pipe, even inside code, ends a GFM cell unless escaped. */
export function cellCode(text: string): string {
  return code(text).replace(/\|/g, '\\|')
}

function coverage(lines: string[], report: UpgradeReport) {
  if (report.coverage.length === 0) return
  lines.push('', '## What was checked', '', '| Check | Result | Note | Scanned |', '|---|---|---|---|')
  for (const c of report.coverage) {
    const result = COVERAGE_LABELS[c.state] ?? c.state
    lines.push(`| ${escapeText(CHECK_TITLES[c.check] ?? c.check)} | ${escapeText(result)} | ${escapeText(c.note)} | ${countedText(c)} |`)
  }
}

/** "2026-12-13 12:00 UTC" of an RFC 3339 time; '' when it does not parse. */
function utcMinute(rfc3339: string): string {
  const time = Date.parse(rfc3339)
  if (!rfc3339 || Number.isNaN(time)) return ''
  return `${new Date(time).toISOString().slice(0, 16).replace('T', ' ')} UTC`
}

/** The longest cluster part of a file name: file systems take 255 bytes a name. */
const MAX_CLUSTER_IN_NAME = 100

/**
 * The export's file name: `upgrade-readiness-<cluster>-<minor>-<local time>.md`,
 * anything unsafe in the cluster's name turned into '-', a long name cut.
 */
export function upgradeMarkdownFileName(clusterName: string, currentMinor: string, now: Date): string {
  const cluster = clusterName.replace(/[^A-Za-z0-9._-]+/g, '-').slice(0, MAX_CLUSTER_IN_NAME).replace(/^[-.]+|-+$/g, '') || 'cluster'
  return `upgrade-readiness-${cluster}-${currentMinor}-${fileStamp(now)}.md`
}
