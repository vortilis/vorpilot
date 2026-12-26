/**
 * debugContainerModel.ts — what the debug container dialog decides, without
 * Vue: the choices it offers, the container it targets, what the pod warns
 * about, how the start of the added container goes, and what a refusal means.
 */
import type { AddDebugContainerResponse, DebugProfile } from '@/services/adapters/types-actions'
import { parseAllContainerStatuses, type ContainerStatusEntry } from '@/utils/parseContainerStatus'

/** A pod object as the live detail stream delivers it. */
export type PodObject = Record<string, unknown>

/** The image offered when neither the user nor the administrator named one. */
export const DEFAULT_DEBUG_IMAGE = 'busybox:1.37'
/** Scout's variable with the administrator's image (services/runtimeConfig.ts). */
export const DEBUG_IMAGE_CONFIG_KEY = 'SCOUT_DEBUG_IMAGE'

export const LIFETIMES = [
  { value: '3600', label: '1 hour' },
  { value: '14400', label: '4 hours' },
  { value: '28800', label: '8 hours' },
] as const
export type Lifetime = (typeof LIFETIMES)[number]['value']

/** The profiles to choose from; Baseline is only a step of Automatic. */
export const PROFILES: readonly { value: DebugProfile; label: string; hint: string }[] = [
  { value: 'automatic', label: 'Automatic', hint: 'General, or as much of it as the namespace\'s Pod Security level allows.' },
  { value: 'general', label: 'General', hint: 'Runs as root. Can trace processes and open the target\'s files.' },
  { value: 'restricted', label: 'Restricted', hint: 'Runs as the target\'s non-root user, with no extra permissions. Cannot open the files of an application that runs as root.' },
  { value: 'networkAdmin', label: 'Network admin', hint: 'Runs as root. Can capture and change the pod\'s network traffic. The image must have the tools, such as tcpdump.' },
]

/** The name of the profile a container was added with. */
export function appliedProfileLabel(profile: DebugProfile): string {
  if (profile === 'baseline') return 'Root, no extra permissions'
  return PROFILES.find(p => p.value === profile)?.label ?? profile
}

/** The containers a debug container can share processes with: the running ones, but not other debug containers. */
export function debugTargets(pod: PodObject): string[] {
  return parseAllContainerStatuses(pod).filter(c => c.kind !== 'ephemeral' && c.state === 'running').map(c => c.name)
}

/**
 * The target to start with; '' is none. Opened from a container, it is that
 * one or none: a neighbour's processes are not what was asked for. Opened from
 * the pod, it is its first running container that is not a helper.
 */
export function defaultTarget(pod: PodObject, openedFrom: string | undefined): string {
  const running = debugTargets(pod)
  if (openedFrom) return running.includes(openedFrom) ? openedFrom : ''
  return parseAllContainerStatuses(pod).find(c => c.kind === 'regular' && c.state === 'running')?.name ?? ''
}

function specOf(pod: PodObject): Record<string, unknown> {
  return (pod.spec as Record<string, unknown> | undefined) ?? {}
}

/** Whether the pod runs its containers as a user of its own, or refuses root. */
export function podSetsUser(pod: PodObject): boolean {
  const context = specOf(pod).securityContext as { runAsUser?: number; runAsNonRoot?: boolean } | undefined
  return context?.runAsNonRoot === true || (context?.runAsUser ?? 0) !== 0
}

/** Whether the pod shares the processes of its node. */
export function sharesNodeProcesses(pod: PodObject): boolean {
  return specOf(pod).hostPID === true
}

/**
 * The kubectl profile that does the same, or null where one command does not:
 * kubectl leaves the user to the pod, so it differs for Restricted and in a pod
 * that sets a user.
 */
export function kubectlProfile(pod: PodObject, profile: DebugProfile): 'general' | 'netadmin' | null {
  if (podSetsUser(pod)) return null
  if (profile === 'automatic' || profile === 'general') return 'general'
  return profile === 'networkAdmin' ? 'netadmin' : null
}

/** How the start of an added container goes. */
export type DebugStart =
  | { state: 'starting'; detail?: string }
  | { state: 'running' }
  | { state: 'failed'; detail: string }

/** Waiting reasons of an ordinary start: nothing to tell about them. */
const ORDINARY_WAITS = new Set(['ContainerCreating', 'PodInitializing'])

/**
 * Waiting reasons that are the end for an ephemeral container, though its state
 * stays "waiting".
 * - It was created and did not start: the kubelet starts one only while the
 *   runtime has none by its name.
 * - Its image is no valid name: the kubelet goes on trying, but the image of an
 *   ephemeral container cannot be changed.
 */
const START_FAILED = 'RunContainerError'
const BAD_IMAGE_NAME = 'InvalidImageName'

/**
 * The start of `added` as `pod` shows it; pod is null once the stream reported
 * it deleted. `seen` says the stream has shown the pod the container was added
 * to, before the write or after it. Until then the stream is behind (the pod
 * was replaced just before the write), and another pod, or none, means nothing.
 */
export function debugStart(pod: PodObject | null, added: AddDebugContainerResponse, seen: boolean): DebugStart {
  if (!seen) return { state: 'starting' }
  const metadata = pod?.metadata as { uid?: string; deletionTimestamp?: string } | undefined
  if (!pod || metadata?.uid !== added.podUid) {
    return { state: 'failed', detail: 'The pod was deleted or replaced by a new one.' }
  }
  const container = parseAllContainerStatuses(pod).find(c => c.kind === 'ephemeral' && c.name === added.containerName)
  if (container?.state === 'running') return { state: 'running' }
  if (container?.state === 'terminated' || container?.stateDetail === START_FAILED || container?.stateDetail === BAD_IMAGE_NAME) {
    return { state: 'failed', detail: endedText(container) }
  }
  if (metadata.deletionTimestamp) return { state: 'failed', detail: 'The pod is being deleted.' }
  if (container?.state !== 'waiting' || !container.stateDetail || ORDINARY_WAITS.has(container.stateDetail)) {
    return { state: 'starting' }
  }
  return { state: 'starting', detail: [container.stateDetail, container.message].filter(Boolean).join(': ') }
}

function endedText(container: ContainerStatusEntry): string {
  const code = container.exitCode === undefined ? '' : ` with code ${container.exitCode}`
  const why = [container.stateDetail, container.message].filter(Boolean).join(': ')
  if (container.stateDetail === BAD_IMAGE_NAME) return `${why}.`
  const outcome = container.stateDetail === START_FAILED ? why : `The container ended${code}${why ? ` (${why})` : ''}`
  return `${outcome}. The image must have /bin/sh and sleep.`
}

/**
 * What to do about a refusal, or '' when its own text is all there is. Both a
 * missing permission and Pod Security answer 403: only the text differs.
 */
export function refusalHint(message: string, profile: DebugProfile, namespace: string): string {
  if (message.includes('violates PodSecurity')) {
    return profile === 'automatic' || profile === 'restricted'
      ? 'The pod itself does not meet the Pod Security level of its namespace, so nothing can be added to it.'
      : 'The Pod Security level of this namespace does not allow this profile. Choose Automatic or Restricted.'
  }
  if (message.includes('cannot patch resource "pods/ephemeralcontainers"')) {
    return `You need permission to patch pods/ephemeralcontainers in namespace ${namespace}. The built-in edit and admin roles do not include it.`
  }
  return ''
}
