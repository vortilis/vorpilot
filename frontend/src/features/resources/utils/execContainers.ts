/**
 * execContainers — which containers of a pod ExecPanel offers, which one it
 * starts with, and why one cannot be entered.
 *
 * Debug (ephemeral) containers are offered only while they run: an ended one
 * never starts again, and its entry stays in the pod for good.
 */
import { parseAllContainerStatuses } from '@/utils/parseContainerStatus'

export type DebugContainerState = 'running' | 'starting' | 'ended'

export interface ExecContainers {
  /** The pod's own: regular, then init containers. */
  own: string[]
  /** Its debug containers by name. */
  debug: Record<string, DebugContainerState>
}

const NAMES = (list: unknown): string[] =>
  Array.isArray(list) ? (list as Array<{ name: string }>).map(c => c.name) : []

export function execContainers(pod: Record<string, unknown>): ExecContainers {
  const spec = (pod.spec ?? {}) as Record<string, unknown>
  const states = new Map(parseAllContainerStatuses(pod).filter(c => c.kind === 'ephemeral').map(c => [c.name, c.state]))
  const debug: Record<string, DebugContainerState> = {}
  for (const name of NAMES(spec.ephemeralContainers)) {
    const state = states.get(name)
    debug[name] = state === 'running' ? 'running' : state === 'terminated' ? 'ended' : 'starting'
  }
  return { own: [...NAMES(spec.containers), ...NAMES(spec.initContainers)], debug }
}

/** The names to choose from. */
export function offeredContainers(containers: ExecContainers): string[] {
  return [...containers.own, ...Object.keys(containers.debug).filter(name => containers.debug[name] === 'running')]
}

/**
 * The container a panel starts with. A pick the panel kept ('' for none) counts
 * while it is still offered. The container the panel was opened for counts even
 * when it is not: a terminal in another one would pass for it.
 */
export function initialContainer(containers: ExecContainers, kept: string, openedFor: string | undefined): string {
  const offered = offeredContainers(containers)
  if (kept && offered.includes(kept)) return kept
  return openedFor || offered[0] || ''
}

/** Why no terminal can be opened in `name`, or null. '' is the pod's default container. */
export function execObstacle(containers: ExecContainers, name: string): string | null {
  if (name === '' || containers.own.includes(name)) return null
  switch (containers.debug[name]) {
    case 'running':
      return null
    case 'starting':
      return `The debug container ${name} is not running yet`
    case 'ended':
      return `The debug container ${name} has ended. Debug on the pod adds a new one`
    default:
      return `The pod has no container ${name} anymore`
  }
}
