/**
 * replicaSets.ts — reading a raw ReplicaSet object: its replica counts and
 * whether it is active. Shared by the live ReplicaSet tracking of a Deployment
 * (useOwnedByDeployment) and the Deployment → Pods drilldown, which lists the
 * active ReplicaSets before navigating; one predicate keeps the selector the
 * drilldown writes equal to the one the tracker writes after its first sync.
 */

/**
 * spec.replicas and status.replicas of a raw ReplicaSet object. Missing or
 * non-numeric values coerce to 0, so the active predicate treats them as
 * "no pods".
 */
export function getReplicas(obj: Record<string, unknown>): { spec: number; status: number } {
  const spec = obj.spec as Record<string, unknown> | undefined
  const status = obj.status as Record<string, unknown> | undefined
  const specReplicas = typeof spec?.replicas === 'number' ? spec.replicas : 0
  const statusReplicas = typeof status?.replicas === 'number' ? status.replicas : 0
  return { spec: specReplicas, status: statusReplicas }
}

/** Active at this moment: the ReplicaSet wants or still has pods. */
export function isActiveReplicaSet(obj: Record<string, unknown>): boolean {
  const replicas = getReplicas(obj)
  return replicas.spec > 0 || replicas.status > 0
}
