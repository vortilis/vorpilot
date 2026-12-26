/**
 * topologyEdges.ts — the edges of the topology canvas: what an edge says about
 * who the NetworkPolicies let in, and the edges of nodes folded into a group.
 *
 * The hub answers for the receiving side only (TopologyAccess): who will come is
 * not known, so the words are about who is let in, never "A reaches B" or "A
 * cannot reach B".
 */
import type { TopologyAccess, TopologyEdge, TopologyPortAccess } from '@/services/adapters/types'

export type EdgeTone = 'closed' | 'limited' | 'allowed'

/** What is written on an edge; tone is the colour of the edge too. */
export interface EdgeNote {
  tone: EdgeTone
  lines: string[]
  /** The whole of it, with the names of the ends, for the tooltip. */
  title: string
}

/** Lines on an edge before the rest goes to the tooltip only. */
const MAX_LINES = 4

const CLOSED_NOT_CERTAIN = ['No NetworkPolicy lets anyone in', 'Other policies were not checked']

function whoGetsIn(port: TopologyPortAccess): string {
  if (port.state === 'CLOSED') return 'no one'
  if (port.state === 'NO_PORT') return 'no pod has this port'
  if (port.state === 'OPEN') return 'anyone'
  return port.allowedFrom.join('; ') || 'anyone, on some of the pods'
}

/** One line for all ports with the same answer; ports are named when answers differ. */
function accessLines(access: TopologyAccess): string[] {
  const byAnswer = new Map<string, string[]>()
  for (const port of access.ports) {
    const who = whoGetsIn(port)
    byAnswer.set(who, [...(byAnswer.get(who) ?? []), port.port])
  }
  const lines = byAnswer.size === 1
    ? [...byAnswer.keys()].flatMap((who) => ['Allowed from:', ...who.split('; ')])
    : [...byAnswer].map(([who, ports]) => `${ports.join(', ')}: ${who}`)
  if (access.varies) lines.push('Not the same for every pod')
  return lines
}

/** "Deployment web" of "Deployment/shop/web". */
function nameOf(nodeId: string): string {
  const [kind, , ...name] = nodeId.split('/')
  return `${kind} ${name.join('/')}`
}

/** The note of a workload the policies let in: a permission, not traffic seen. */
function allowedNote(edge: TopologyEdge): EdgeNote {
  const ports = edge.access?.ports.map((port) => port.port).filter(Boolean).join(', ')
  return {
    tone: 'allowed',
    lines: [ports ? `allowed: ${ports}` : 'allowed'],
    title: `Network policies let ${nameOf(edge.source)} in to ${nameOf(edge.target)}${ports ? `, port ${ports}` : ''}`,
  }
}

/** The note of one edge; none when nothing limits it, or nothing was checked. */
export function edgeNote(edge: TopologyEdge): EdgeNote | undefined {
  if (edge.relation === 'ALLOWED') return allowedNote(edge)
  const { access } = edge
  if (!access || access.state === 'OPEN') return undefined
  // Closed by the NetworkPolicies alone, when there are others, is not certain
  const certain = access.state === 'CLOSED' && edge.isBlocked
  let lines = accessLines(access)
  if (access.state === 'CLOSED') lines = certain ? ['No traffic allowed'] : CLOSED_NOT_CERTAIN
  if (access.state === 'NO_PORT') {
    const ports = access.ports.map((port) => port.port)
    lines = [ports.length > 1 ? `Ports ${ports.join(', ')} lead nowhere` : `Port ${ports[0]} leads nowhere`, 'None of its pods has the target port']
  }
  const policies = access.policies.length > 0 ? [`Policies: ${access.policies.join(', ')}`] : []
  return {
    tone: certain ? 'closed' : 'limited',
    lines: lines.length > MAX_LINES ? [...lines.slice(0, MAX_LINES - 1), `and ${lines.length - MAX_LINES + 1} more`] : lines,
    title: [`${nameOf(edge.source)} → ${nameOf(edge.target)}`, ...lines, ...policies].join('\n'),
  }
}

/** An edge as drawn: one of the graph, or several drawn as one. */
export interface DrawnEdge extends TopologyEdge {
  note?: EdgeNote
}

const TONES: readonly EdgeTone[] = ['closed', 'limited', 'allowed'] // the worst first

/** Of edges that share both ends with others: far enough apart for a note each. */
const PLACES_BETWEEN = [0.25, 0.8] as const

/**
 * Where on their edges the notes stand, 0 at the source, 1 at the target, by
 * edge ID. Edges run together at an end they share, so theirs stand nearer the
 * other one; else one note would cover the next. Where both ends are shared, two
 * edges of one end take different places.
 */
export function notePlaces(edges: DrawnEdge[]): Map<string, number> {
  const noted = edges.filter((edge) => edge.note)
  const shared = (end: 'source' | 'target', id: string) => noted.filter((edge) => edge[end] === id).length > 1
  const places = new Map<string, number>()
  for (const { id, source, target } of noted) {
    const bySource = shared('source', source)
    if (!shared('target', target)) {
      places.set(id, bySource ? 0.7 : 0.5)
    } else if (!bySource) {
      places.set(id, 0.3)
    } else {
      const taken = noted.filter((edge) => edge.source === source || edge.target === target).map((edge) => places.get(edge.id))
      places.set(id, PLACES_BETWEEN.find((place) => !taken.includes(place)) ?? 0.5)
    }
  }
  return places
}

/** A point of a cubic curve given as an SVG path, "M0,0 C0,1 2,3 4,5". */
export function pointOfCurve(path: string, at: number): { x: number; y: number } {
  const numbers = path.match(/-?[\d.]+(?:e-?\d+)?/g)?.map(Number) ?? []
  const weights = [(1 - at) ** 3, 3 * (1 - at) ** 2 * at, 3 * (1 - at) * at ** 2, at ** 3]
  const along = (axis: 0 | 1) => weights.reduce((sum, weight, i) => sum + weight * numbers[2 * i + axis], 0)
  return { x: along(0), y: along(1) }
}

/** The note of several edges drawn as one: how many there are of each kind. */
function mergedNote(notes: (EdgeNote | undefined)[]): EdgeNote | undefined {
  const known = notes.filter((note) => note !== undefined)
  if (known.length === 0) return undefined
  if (notes.length === 1) return known[0]
  const counts = TONES.map((tone) => ({ tone, count: known.filter((note) => note.tone === tone).length }))
    .filter(({ count }) => count > 0)
  return {
    tone: counts[0].tone,
    lines: counts[0].count === notes.length && counts[0].tone === 'allowed'
      ? ['allowed']
      : [`${counts.map(({ tone, count }) => `${count} ${tone}`).join(', ')} of ${notes.length}`],
    title: known.map((note) => note.title).join(known.every((note) => note.tone === 'allowed') ? '\n' : '\n\n'),
  }
}

/**
 * The edges to draw when some nodes are folded into groups: those with an end
 * in a group go to the group, and the ones that then have the same ends are one.
 */
export function drawnEdges(
  edges: TopologyEdge[],
  groupOf: Map<string, string>,
): { groupEdges: DrawnEdge[]; nodeEdges: DrawnEdge[] } {
  const merged = new Map<string, { edge: TopologyEdge; notes: (EdgeNote | undefined)[] }>()
  const nodeEdges: DrawnEdge[] = []
  for (const edge of edges) {
    const note = edgeNote(edge)
    const source = groupOf.get(edge.source) ?? edge.source
    const target = groupOf.get(edge.target) ?? edge.target
    if (source === edge.source && target === edge.target) {
      nodeEdges.push({ ...edge, note })
      continue
    }
    const id = `${source}->${target}`
    const same = merged.get(id)
    if (same) same.notes.push(note)
    else merged.set(id, { edge: { ...edge, id, source, target }, notes: [note] })
  }
  const groupEdges = [...merged.values()].map(({ edge, notes }) => ({ ...edge, note: mergedNote(notes) }))
  return { groupEdges, nodeEdges }
}
