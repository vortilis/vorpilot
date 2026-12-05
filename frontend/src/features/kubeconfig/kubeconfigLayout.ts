/**
 * kubeconfigLayout.ts — the kubeconfig page's three columns (users, contexts,
 * clusters) and the links between them, as pure data: every row's position is
 * computed here, so the links need no measuring and nothing moves on resize.
 *
 * Contexts are grouped by their user, cluster or file (or not at all): a group
 * of two or more is a header followed by its contexts by name, the contexts
 * alone in their group follow under one header of their own; a collapsed
 * group shows its header only. An overridden definition sits right after the
 * one in effect.
 *
 * A user or cluster row is placed beside the first context that uses it, not
 * packed to the top of its column: one-to-one links run straight across, and
 * a user many contexts share sits at the top of their group. Rows never
 * overlap, so a row whose place is taken moves down; the ones no shown
 * context uses follow at the end. Links are elbows: one-to-many reads as a
 * bus — one vertical line along the group with a branch to each context —
 * and buses whose spans overlap get lanes of their own.
 *
 * In a collapsed group the group's own user or cluster links to the header;
 * a user or cluster only its hidden contexts use is hidden too. Search keeps
 * a row that matches and every row linked to it; a file filter keeps the
 * chosen files' definitions and what their contexts link to; both together
 * keep what each keeps.
 */
import type { backend } from '../../../wailsjs/go/models'

/** Height of a context, user or cluster row, px. */
export const ROW_HEIGHT = 48
/** Height of a group header row, px. */
export const GROUP_HEIGHT = 32

export type GroupBy = 'user' | 'cluster' | 'file' | 'none'
export const GROUP_BY_OPTIONS: readonly GroupBy[] = ['user', 'cluster', 'file', 'none']

export type ColumnKind = 'user' | 'context' | 'cluster'

export interface LayoutRow {
  id: string
  kind: ColumnKind | 'group'
  name: string
  /** 1-based merge order of the file holding the definition; 0 for placeholders and headers */
  fileOrder: number
  /** A definition an earlier file overrides */
  shadowed: boolean
  /** A cluster or user in effect that no context uses */
  unused: boolean
  /** Placeholder for a name contexts use that no file defines */
  missing: boolean
  /** For an overridden definition, the id of the one in effect */
  winnerId: string
  top: number
  height: number
  /** Center of the row from the top of its column, px */
  y: number
  /** A group header's contexts (all of them, shown or not) and whether it is collapsed */
  count: number
  collapsed: boolean
}

/** A link from a context (or a collapsed group's header) to a cluster or user. */
export interface LayoutEdge {
  contextId: string
  targetId: string
  contextY: number
  targetY: number
  /** The target is a placeholder: no file defines the name */
  missing: boolean
  /** Lane of the target's bus in the gutter (0 = the middle) */
  lane: number
}

export interface KubeconfigLayout {
  users: LayoutRow[]
  contexts: LayoutRow[]
  clusters: LayoutRow[]
  userEdges: LayoutEdge[]
  clusterEdges: LayoutEdge[]
  /** A group header's contexts in effect, by header id */
  members: Map<string, string[]>
  /** Height of the tallest column, px */
  height: number
}

export interface LayoutOptions {
  groupBy: GroupBy
  /** Ids of the collapsed group headers */
  collapsed: ReadonlySet<string>
}

type Entity = { id: string; name: string; file: string; shadowedBy: string }
type Context = backend.KubeconfigViewContext
type TargetKind = 'user' | 'cluster'

/** Id of the placeholder row for a name no file defines. */
export function missingId(kind: TargetKind, name: string): string {
  return `missing:${kind}:${name}`
}

/** Id of the header of the contexts alone in their group. */
export const OTHER_GROUP_ID = 'group:other'

/** The cluster or user row a context in effect links to, '' for none (an empty name). */
function targetOf(context: Context, kind: TargetKind): string {
  const id = kind === 'user' ? context.userId : context.clusterId
  const name = kind === 'user' ? context.user : context.cluster
  if (id) return id
  return name ? missingId(kind, name) : ''
}

function includesQuery(query: string, ...fields: string[]): boolean {
  return fields.some(field => field.toLowerCase().includes(query))
}

/**
 * The ids search keeps: matching rows and every row linked to them. Null
 * (all) for an empty query.
 */
export function visibleIds(view: backend.KubeconfigView, query: string): Set<string> | null {
  const q = query.trim().toLowerCase()
  if (!q) return null
  const matched = new Set<string>()
  for (const c of view.contexts) {
    if (includesQuery(q, c.name, c.cluster, c.user, c.namespace)) matched.add(c.id)
  }
  for (const c of view.clusters) {
    if (includesQuery(q, c.name, c.server)) matched.add(c.id)
  }
  for (const u of view.users) {
    if (includesQuery(q, u.name)) matched.add(u.id)
  }
  const visible = new Set(matched)
  for (const c of view.contexts) {
    if (c.shadowedBy) continue
    const targets = [targetOf(c, 'cluster'), targetOf(c, 'user')].filter(Boolean)
    if (matched.has(c.id) || targets.some(t => matched.has(t))) {
      visible.add(c.id)
      targets.forEach(t => visible.add(t))
    }
  }
  return visible
}

/**
 * The ids a file filter keeps: the definitions the chosen files hold and what
 * their contexts link to, wherever it is defined. Null (all) with no file
 * chosen.
 */
export function fileFilterIds(view: backend.KubeconfigView, files: ReadonlySet<string>): Set<string> | null {
  if (files.size === 0) return null
  const kept = new Set<string>()
  for (const e of [...view.contexts, ...view.clusters, ...view.users]) {
    if (files.has(e.file)) kept.add(e.id)
  }
  for (const c of view.contexts) {
    if (c.shadowedBy || !files.has(c.file)) continue
    for (const target of [targetOf(c, 'cluster'), targetOf(c, 'user')]) {
      if (target) kept.add(target)
    }
  }
  return kept
}

/** What both filters keep; null stands for "all". */
export function intersectVisible(a: Set<string> | null, b: Set<string> | null): Set<string> | null {
  if (a === null) return b
  if (b === null) return a
  return new Set([...a].filter(id => b.has(id)))
}

function makeRow(kind: ColumnKind, e: Entity, fileOrders: Map<string, number>, winners: Map<string, string>, unused: boolean): LayoutRow {
  return {
    id: e.id, kind, name: e.name, fileOrder: fileOrders.get(e.file) ?? 0,
    shadowed: !!e.shadowedBy, unused, missing: false,
    winnerId: e.shadowedBy ? winners.get(e.name) ?? '' : '',
    top: 0, height: ROW_HEIGHT, y: 0, count: 0, collapsed: false,
  }
}

function placeholderRow(kind: TargetKind, id: string, name: string): LayoutRow {
  return {
    id, kind, name, fileOrder: 0, shadowed: false, unused: false, missing: true, winnerId: '',
    top: 0, height: ROW_HEIGHT, y: 0, count: 0, collapsed: false,
  }
}

/** The id of the definition in effect of each name. */
function winnerIds(entities: readonly Entity[]): Map<string, string> {
  const winners = new Map<string, string>()
  for (const e of entities) {
    if (!e.shadowedBy) winners.set(e.name, e.id)
  }
  return winners
}

/** Places a row at top (or below the previous row) and returns its bottom. */
function place(row: LayoutRow, top: number): number {
  row.top = top
  row.y = top + row.height / 2
  return top + row.height
}

interface ContextGroup {
  /** Header id ('' without a header: grouping off) */
  id: string
  label: string
  /** The group's own user or cluster ('' for file groups and the rest) */
  keyTarget: string
  contexts: Context[]
}

/** The key and label of a context's group. */
function groupOf(context: Context, groupBy: GroupBy, fileLabels: Map<string, string>): { key: string; label: string; keyTarget: string } {
  if (groupBy === 'file') {
    return { key: `file:${context.file}`, label: fileLabels.get(context.file) ?? context.file, keyTarget: '' }
  }
  const kind = groupBy as TargetKind
  const target = targetOf(context, kind)
  const name = kind === 'user' ? context.user : context.cluster
  if (!target) return { key: `${kind}:`, label: kind === 'user' ? 'No user' : 'No cluster', keyTarget: '' }
  return { key: target, label: target.startsWith('missing:') ? `${name} (not defined)` : name, keyTarget: target }
}

/** Contexts in effect split into groups: shared ones by label, then the rest. */
function contextGroups(contexts: Context[], options: LayoutOptions, fileLabels: Map<string, string>): ContextGroup[] {
  const byName = (a: Context, b: Context) => a.name.localeCompare(b.name)
  if (options.groupBy === 'none') return [{ id: '', label: '', keyTarget: '', contexts: [...contexts].sort(byName) }]
  const groups = new Map<string, ContextGroup>()
  for (const context of contexts) {
    const { key, label, keyTarget } = groupOf(context, options.groupBy, fileLabels)
    const group = groups.get(key) ?? { id: `group:${key}`, label, keyTarget, contexts: [] }
    group.contexts.push(context)
    groups.set(key, group)
  }
  const shared = [...groups.values()].filter(g => g.contexts.length > 1).sort((a, b) => a.label.localeCompare(b.label))
  const alone = [...groups.values()].filter(g => g.contexts.length === 1).flatMap(g => g.contexts)
  shared.forEach(g => g.contexts.sort(byName))
  if (alone.length === 0) return shared
  return [...shared, { id: OTHER_GROUP_ID, label: 'Other contexts', keyTarget: '', contexts: alone.sort(byName) }]
}

interface ContextColumn {
  rows: LayoutRow[]
  members: Map<string, string[]>
  /** Where each context in effect links from: its own row, or its collapsed group's header */
  anchors: Map<string, { row: LayoutRow; keyTarget: string; hidden: boolean }>
}

/** The contexts column: group headers, contexts, overridden ones after their winner. */
function contextColumn(view: backend.KubeconfigView, isVisible: (id: string) => boolean, options: LayoutOptions): ContextColumn {
  const fileOrders = new Map(view.files.map(f => [f.path, f.order]))
  const fileLabels = new Map(view.files.map(f => [f.path, f.label]))
  const winners = winnerIds(view.contexts)
  const shadowed = new Map<string, LayoutRow[]>()
  for (const c of view.contexts) {
    if (!c.shadowedBy || !isVisible(c.id)) continue
    const row = makeRow('context', c, fileOrders, winners, false)
    shadowed.set(row.winnerId, [...(shadowed.get(row.winnerId) ?? []), row].sort((a, b) => a.fileOrder - b.fileOrder))
  }
  const inEffect = view.contexts.filter(c => !c.shadowedBy && isVisible(c.id))
  const column: ContextColumn = { rows: [], members: new Map(), anchors: new Map() }
  let top = 0
  for (const group of contextGroups(inEffect, options, fileLabels)) {
    let header: LayoutRow | null = null
    if (group.id) {
      header = {
        id: group.id, kind: 'group', name: group.label, fileOrder: 0, shadowed: false, unused: false, missing: false,
        winnerId: '', top: 0, height: GROUP_HEIGHT, y: 0, count: group.contexts.length, collapsed: options.collapsed.has(group.id),
      }
      top = place(header, top)
      column.rows.push(header)
      column.members.set(group.id, group.contexts.map(c => c.id))
    }
    for (const context of group.contexts) {
      if (header?.collapsed) {
        column.anchors.set(context.id, { row: header, keyTarget: group.keyTarget, hidden: true })
        continue
      }
      const row = makeRow('context', context, fileOrders, winners, false)
      top = place(row, top)
      column.rows.push(row)
      column.anchors.set(context.id, { row, keyTarget: group.keyTarget, hidden: false })
      for (const overridden of shadowed.get(row.id) ?? []) {
        top = place(overridden, top)
        column.rows.push(overridden)
      }
      shadowed.delete(row.id)
    }
  }
  // Overridden contexts search kept without the one in effect: at the end.
  for (const [winnerId, rows] of shadowed) {
    if (column.anchors.has(winnerId)) continue // its group is collapsed
    for (const row of rows) {
      top = place(row, top)
      column.rows.push(row)
    }
  }
  return column
}

interface Link {
  fromId: string
  fromY: number
  targetId: string
}

/** The links of one target kind: from shown contexts, and from collapsed headers to their own target. */
function targetLinks(view: backend.KubeconfigView, kind: TargetKind, column: ContextColumn): { links: Link[]; hiddenOnly: Set<string> } {
  const links: Link[] = []
  const seen = new Set<string>()
  const shownTargets = new Set<string>()
  const hiddenTargets = new Set<string>()
  for (const context of view.contexts) {
    const anchor = column.anchors.get(context.id)
    const target = targetOf(context, kind)
    if (!anchor || !target) continue
    if (anchor.hidden && anchor.keyTarget !== target) {
      hiddenTargets.add(target)
      continue
    }
    const key = `${anchor.row.id}>${target}`
    shownTargets.add(target)
    if (seen.has(key)) continue
    seen.add(key)
    links.push({ fromId: anchor.row.id, fromY: anchor.row.y, targetId: target })
  }
  const hiddenOnly = new Set([...hiddenTargets].filter(t => !shownTargets.has(t)))
  return { links, hiddenOnly }
}

/**
 * A cluster or user column: rows beside their first link, then the rest by
 * name, an overridden definition right after the one in effect.
 */
function targetColumn<T extends Entity & { used: boolean }>(
  kind: TargetKind,
  entities: readonly T[],
  links: Link[],
  hiddenOnly: Set<string>,
  isVisible: (id: string) => boolean,
  fileOrders: Map<string, number>,
): LayoutRow[] {
  const winners = winnerIds(entities)
  const anchor = new Map<string, number>()
  for (const link of links) anchor.set(link.targetId, Math.min(anchor.get(link.targetId) ?? Infinity, link.fromY))
  const byId = new Map(entities.map(e => [e.id, e]))
  const linked = [...anchor.keys()].map(id => {
    const entity = byId.get(id)
    return entity ? makeRow(kind, entity, fileOrders, winners, false) : placeholderRow(kind, id, id.slice(`missing:${kind}:`.length))
  }).sort((a, b) => anchor.get(a.id)! - anchor.get(b.id)! || a.name.localeCompare(b.name))
  const rest = entities
    .filter(e => !e.shadowedBy && !anchor.has(e.id) && !hiddenOnly.has(e.id) && isVisible(e.id))
    .map(e => makeRow(kind, e, fileOrders, winners, !e.used))
    .sort((a, b) => a.name.localeCompare(b.name))
  const shadowed = new Map<string, LayoutRow[]>()
  for (const e of entities) {
    if (!e.shadowedBy || !isVisible(e.id)) continue
    const row = makeRow(kind, e, fileOrders, winners, false)
    shadowed.set(row.winnerId, [...(shadowed.get(row.winnerId) ?? []), row])
  }
  const rows: LayoutRow[] = []
  let bottom = 0
  for (const row of [...linked, ...rest]) {
    const wanted = anchor.has(row.id) ? anchor.get(row.id)! - row.height / 2 : bottom
    bottom = place(row, Math.max(wanted, bottom))
    rows.push(row)
    for (const overridden of shadowed.get(row.id) ?? []) {
      bottom = place(overridden, bottom)
      rows.push(overridden)
    }
  }
  return rows
}

/**
 * Gives each target's bus a lane: buses whose vertical spans overlap get
 * different lanes, so two of them never share a line.
 */
function assignLanes(edges: LayoutEdge[]): void {
  const spans = new Map<string, { from: number; to: number }>()
  for (const edge of edges) {
    const span = spans.get(edge.targetId) ?? { from: edge.targetY, to: edge.targetY }
    span.from = Math.min(span.from, edge.contextY)
    span.to = Math.max(span.to, edge.contextY)
    spans.set(edge.targetId, span)
  }
  const laneEnds: number[] = []
  const lanes = new Map<string, number>()
  for (const [id, span] of [...spans].sort((a, b) => a[1].from - b[1].from)) {
    if (span.from === span.to) {
      lanes.set(id, 0) // a straight line: no vertical to keep apart
      continue
    }
    let lane = laneEnds.findIndex(end => end < span.from)
    if (lane === -1) lane = laneEnds.length
    laneEnds[lane] = span.to
    lanes.set(id, lane)
  }
  for (const edge of edges) edge.lane = lanes.get(edge.targetId) ?? 0
}

function edgesOf(links: Link[], targets: LayoutRow[]): LayoutEdge[] {
  const targetY = new Map(targets.map(r => [r.id, r.y]))
  const edges = links
    .filter(link => targetY.has(link.targetId))
    .map(link => ({
      contextId: link.fromId,
      targetId: link.targetId,
      contextY: link.fromY,
      targetY: targetY.get(link.targetId)!,
      missing: link.targetId.startsWith('missing:'),
      lane: 0,
    }))
  assignLanes(edges)
  return edges
}

/** Lays out view, keeping only the rows search keeps (null: all). */
export function buildLayout(view: backend.KubeconfigView, visible: Set<string> | null, options: LayoutOptions): KubeconfigLayout {
  const isVisible = (id: string) => visible === null || visible.has(id)
  const fileOrders = new Map(view.files.map(f => [f.path, f.order]))
  const contexts = contextColumn(view, isVisible, options)
  const userLinks = targetLinks(view, 'user', contexts)
  const clusterLinks = targetLinks(view, 'cluster', contexts)
  const users = targetColumn('user', view.users, userLinks.links, userLinks.hiddenOnly, isVisible, fileOrders)
  const clusters = targetColumn('cluster', view.clusters, clusterLinks.links, clusterLinks.hiddenOnly, isVisible, fileOrders)
  const bottom = (rows: LayoutRow[]) => rows.reduce((max, r) => Math.max(max, r.top + r.height), 0)
  return {
    users,
    contexts: contexts.rows,
    clusters,
    userEdges: edgesOf(userLinks.links, users),
    clusterEdges: edgesOf(clusterLinks.links, clusters),
    members: contexts.members,
    height: Math.max(bottom(users), bottom(contexts.rows), bottom(clusters)),
  }
}

/**
 * The rows to highlight for the row id: itself, the definition in effect of
 * an overridden row, the contexts linked to it (a group header: its
 * contexts) and everything those contexts link to.
 */
export function relatedIds(layout: KubeconfigLayout, id: string): Set<string> {
  const related = new Set([id])
  const row = [...layout.users, ...layout.contexts, ...layout.clusters].find(r => r.id === id)
  if (row?.winnerId) related.add(row.winnerId)
  const edges = [...layout.userEdges, ...layout.clusterEdges]
  const sources = new Set(edges.filter(e => e.targetId === id || e.contextId === id).map(e => e.contextId))
  for (const member of layout.members.get(id) ?? []) sources.add(member)
  for (const edge of edges) {
    if (sources.has(edge.contextId)) {
      related.add(edge.contextId)
      related.add(edge.targetId)
    }
  }
  sources.forEach(source => related.add(source))
  return related
}

/** Width of a lane step in a gutter's viewBox (100 wide). */
const LANE_STEP = 12

/** The x of a lane's vertical: the middle, then alternately left and right of it. */
export function laneX(lane: number): number {
  const offset = Math.ceil(lane / 2) * LANE_STEP
  const x = lane % 2 === 1 ? 50 - offset : 50 + offset
  return Math.min(92, Math.max(8, x))
}

/** SVG path of a link from (0, y1) to (100, y2) in a gutter's viewBox: an elbow on the lane's vertical. */
export function linkPath(y1: number, y2: number, lane = 0): string {
  if (y1 === y2) return `M0,${y1} H100`
  const x = laneX(lane)
  return `M0,${y1} H${x} V${y2} H100`
}
