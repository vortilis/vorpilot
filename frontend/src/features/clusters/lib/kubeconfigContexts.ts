/**
 * kubeconfigContexts.ts — the Desktop kubeconfig model (GetKubeconfigView)
 * seen per context: for each context in effect, its cluster and user
 * definitions in effect and the problems the model reports for any of the
 * three. The cluster page, the Clusters report and the unavailable-cluster
 * body read a context's sign-in, TLS and file from here; the model itself is
 * loaded by features/kubeconfig/useKubeconfigView.
 */
import type { backend } from '../../../../wailsjs/go/models'

/** A context in effect with what it resolves to. */
export interface ContextKubeconfig {
  context: backend.KubeconfigViewContext
  /** The cluster definition in effect; absent when no file defines its name. */
  cluster?: backend.KubeconfigViewCluster
  /** The user definition in effect; absent when the context names none no file defines. */
  user?: backend.KubeconfigViewUser
  /** Problems of the context, its cluster or its user, in the model's order. */
  problems: backend.KubeconfigViewProblem[]
}

/**
 * Contexts in effect by name (the app's cluster key). A context overridden by
 * an earlier file is left out: the app uses the one in effect.
 */
export function contextsById(view: backend.KubeconfigView | null | undefined): Map<string, ContextKubeconfig> {
  const byName = new Map<string, ContextKubeconfig>()
  if (!view) return byName
  const clusters = new Map((view.clusters ?? []).map(c => [c.id, c] as const))
  const users = new Map((view.users ?? []).map(u => [u.id, u] as const))
  for (const context of view.contexts ?? []) {
    if (context.shadowedBy) continue
    const ids = new Set([context.id, context.clusterId, context.userId].filter(Boolean))
    byName.set(context.name, {
      context,
      cluster: context.clusterId ? clusters.get(context.clusterId) : undefined,
      user: context.userId ? users.get(context.userId) : undefined,
      problems: (view.problems ?? []).filter(p => p.entityId !== '' && ids.has(p.entityId)),
    })
  }
  return byName
}
