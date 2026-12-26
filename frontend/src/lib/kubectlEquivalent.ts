/**
 * kubectlEquivalent.ts — the kubectl command that does what an action dialog
 * is about to do: rollout restart, scale, set image / env, labels, delete,
 * cordon / uncordon, CronJob suspend / resume / trigger, port-forward, a
 * merge patch (affinity).
 * Pure builders; the dialogs show the result with a copy button
 * (KubectlEquivalent.vue).
 *
 * - One command per cluster and namespace: kubectl takes one namespace (and
 *   one context) per call, so a bulk action across namespaces gives several.
 * - The resource token is kubectl's `resource.group/name`, from the app's
 *   `group.resource` kind (`apps.deployments` → `deployments.apps`); core
 *   resources have no group (`pods`).
 * - The context comes from `contextOf`: on Desktop the app's cluster id is the
 *   user's own kubeconfig context; on Server the client does not know the
 *   names in the user's kubeconfig, so no `--context` is written.
 * - Every value a user typed (image, env, labels) is POSIX-shell quoted when
 *   it needs it, so a pasted command runs as shown.
 *
 * Actions with no single-command equivalent have no builder here on purpose:
 * re-running a Job from its spec, suspending a namespace, resuming workloads
 * (to what Suspend recorded), deploying YAML, and drain — the app's drain
 * evicts pods without a controller and DaemonSet pods, skips emptyDir pods
 * instead of failing, and its "force" bypasses PodDisruptionBudgets, none of
 * which one `kubectl drain` reproduces. Workload Suspend has an approximate
 * one (workloadSuspendCommands): the app also records what Resume restores.
 */
import { ANN_SUSPENDED, ANN_SUSPENDED_AT, NEVER_MATCH_VALUE } from '@/constants/annotations'

/** One resource an action targets. */
export interface KubectlTarget {
  clusterId: string
  /** The app's kind: `group.resource` or a core resource (`pods`). */
  kind: string
  name: string
  /** Empty for cluster-scoped resources (nodes). */
  namespace?: string
}

/** A target from the keyboard layer's ref the custom dialogs receive. */
export function kubectlTargetOf(ref: { clusterId: string; name: string; namespace?: string; resourceType: string }): KubectlTarget {
  return { clusterId: ref.clusterId, kind: ref.resourceType, name: ref.name, namespace: ref.namespace }
}

/** The kubeconfig context of a cluster, or undefined to write none. */
export type ContextOf = (clusterId: string) => string | undefined

/**
 * The context rule of the platform: on Desktop a cluster id is the user's
 * kubeconfig context; elsewhere no context is written.
 */
export function contextOfPlatform(desktop: boolean): ContextOf {
  return desktop ? clusterId => clusterId : () => undefined
}

/** Shell word: unchanged when safe, otherwise single-quoted. */
export function shellQuote(value: string): string {
  if (value !== '' && /^[A-Za-z0-9@%+=:,./_-]+$/.test(value)) return value
  return `'${value.replace(/'/g, `'"'"'`)}'`
}

/**
 * `apps.deployments` → `deployments.apps`; `pods` stays `pods`. A group may
 * hold dots (`cert-manager.io`), a resource never does: the last segment is
 * the resource.
 */
export function kubectlResource(kind: string): string {
  const lower = kind.toLowerCase()
  const dot = lower.lastIndexOf('.')
  if (dot < 0) return lower
  return `${lower.slice(dot + 1)}.${lower.slice(0, dot)}`
}

function token(target: KubectlTarget): string {
  return shellQuote(`${kubectlResource(target.kind)}/${target.name}`)
}

/** Targets grouped by cluster and namespace, in first-seen order. */
function groups(targets: KubectlTarget[]): KubectlTarget[][] {
  const byKey = new Map<string, KubectlTarget[]>()
  for (const target of targets) {
    const key = `${target.clusterId}\u0000${target.namespace ?? ''}`
    const group = byKey.get(key)
    if (group) group.push(target)
    else byKey.set(key, [target])
  }
  return [...byKey.values()]
}

/** `kubectl [--context c] <args> [-n ns]` for one group. */
function command(first: KubectlTarget, args: string[], contextOf: ContextOf): string {
  const context = contextOf(first.clusterId)
  const parts = ['kubectl']
  if (context) parts.push(shellQuote(`--context=${context}`))
  parts.push(...args)
  if (first.namespace) parts.push('-n', shellQuote(first.namespace))
  return parts.join(' ')
}

function perGroup(targets: KubectlTarget[], contextOf: ContextOf, args: (group: KubectlTarget[]) => string[]): string[] {
  return groups(targets).map(group => command(group[0], args(group), contextOf))
}

export function restartCommands(targets: KubectlTarget[], contextOf: ContextOf): string[] {
  return perGroup(targets, contextOf, group => ['rollout', 'restart', ...group.map(token)])
}

export function scaleCommands(targets: KubectlTarget[], replicas: number, contextOf: ContextOf): string[] {
  return perGroup(targets, contextOf, group => ['scale', ...group.map(token), `--replicas=${replicas}`])
}

export function setImageCommand(target: KubectlTarget, container: string, image: string, contextOf: ContextOf): string {
  return command(target, ['set', 'image', token(target), shellQuote(`${container}=${image}`)], contextOf)
}

export function setEnvCommand(
  target: KubectlTarget,
  container: string,
  set: Array<{ name: string; value: string }>,
  remove: string[],
  contextOf: ContextOf,
): string {
  const pairs = [...set.map(v => shellQuote(`${v.name}=${v.value}`)), ...remove.map(name => shellQuote(`${name}-`))]
  return command(target, ['set', 'env', token(target), '-c', shellQuote(container), ...pairs], contextOf)
}

/** A JSON merge patch of one resource, as the dialog applies it (affinity). */
export function mergePatchCommand(target: KubectlTarget, patch: unknown, contextOf: ContextOf): string {
  return command(target, ['patch', token(target), '--type', 'merge', '-p', shellQuote(JSON.stringify(patch))], contextOf)
}

export function labelCommands(
  targets: KubectlTarget[],
  set: Record<string, string>,
  remove: string[],
  contextOf: ContextOf,
): string[] {
  const pairs = [
    ...Object.entries(set).map(([key, value]) => shellQuote(`${key}=${value}`)),
    ...remove.map(key => shellQuote(`${key}-`)),
  ]
  return perGroup(targets, contextOf, group => ['label', ...group.map(token), ...pairs, '--overwrite'])
}

/**
 * The app deletes with a 30 s grace period (0 with force) whatever the pod's
 * own terminationGracePeriodSeconds, so the command says so too.
 */
export function deleteCommands(targets: KubectlTarget[], force: boolean, contextOf: ContextOf): string[] {
  const flags = force ? ['--grace-period=0', '--force'] : ['--grace-period=30']
  return perGroup(targets, contextOf, group => ['delete', ...group.map(token), ...flags])
}

/** Nodes are cluster-scoped: plain names, no namespace. */
export function cordonCommands(nodes: KubectlTarget[], uncordon: boolean, contextOf: ContextOf): string[] {
  return perGroup(nodes, contextOf, group => [uncordon ? 'uncordon' : 'cordon', ...group.map(n => shellQuote(n.name))])
}

export function cronJobSuspendCommands(targets: KubectlTarget[], suspend: boolean, contextOf: ContextOf): string[] {
  // The mark tells a CronJob suspended here from one its owner suspended
  const annotations = suspend
    ? { [ANN_SUSPENDED]: 'true' }
    : { [ANN_SUSPENDED]: null, [ANN_SUSPENDED_AT]: null }
  const patch = shellQuote(JSON.stringify({ metadata: { annotations }, spec: { suspend } }))
  return perGroup(targets, contextOf, group => ['patch', ...group.map(token), '--type=merge', '-p', patch])
}

/**
 * Workload Suspend, approximately: Deployments, StatefulSets and ReplicaSets
 * scale to 0 (the app also records each one's count, which kubectl cannot do
 * without reading it first), DaemonSets get the never-match node selector key
 * (the app also records their selector). Resume has no builder: what it
 * restores is what Suspend recorded.
 */
export function workloadSuspendCommands(targets: KubectlTarget[], contextOf: ContextOf): string[] {
  const daemonSets = targets.filter(t => t.kind.endsWith('daemonsets'))
  const others = targets.filter(t => !t.kind.endsWith('daemonsets'))
  const neverMatch = shellQuote(JSON.stringify(
    { spec: { template: { spec: { nodeSelector: { [ANN_SUSPENDED]: NEVER_MATCH_VALUE } } } } }))
  return [
    ...perGroup(others, contextOf, group => ['scale', ...group.map(token), '--replicas=0']),
    ...perGroup(daemonSets, contextOf, group => ['patch', ...group.map(token), '-p', neverMatch]),
  ]
}

/**
 * One `create job` per CronJob: kubectl creates one Job per call. The Job
 * name is an example; the app names the Job it creates itself.
 */
export function triggerCronJobCommands(targets: KubectlTarget[], contextOf: ContextOf): string[] {
  return targets.map(target =>
    command(target, ['create', 'job', shellQuote(`${target.name}-manual`), `--from=${token(target)}`], contextOf))
}

/**
 * An ephemeral debug container with a terminal in it. Approximate: kubectl's
 * container ends with its shell, the app's after its lifetime. No command after
 * `--`: `-n` comes last here and would go to it.
 */
export function debugCommand(
  target: KubectlTarget,
  image: string,
  container: string,
  profile: string,
  contextOf: ContextOf,
): string {
  const args = ['debug', '-it', token(target), `--image=${shellQuote(image)}`]
  if (container) args.push(`--target=${shellQuote(container)}`)
  return command(target, [...args, `--profile=${profile}`], contextOf)
}

export function portForwardCommand(target: KubectlTarget, localPort: number, targetPort: number, contextOf: ContextOf): string {
  return command(target, ['port-forward', token(target), `${localPort}:${targetPort}`], contextOf)
}
