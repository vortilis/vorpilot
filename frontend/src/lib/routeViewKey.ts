/**
 * routeViewKey.ts — the key of the routed view in AppLayout.
 *
 * vue-router reuses a view instance when only params or query change. A view
 * that binds its state to one target at mount then keeps acting on the
 * previous cluster or pod under the new header (the file browser
 * listed, uploaded to and deleted on the pod it was opened for). Three kinds
 * of routes:
 * - data views (meta.reopenOnIdentity) follow params themselves and are keyed
 *   on dataViewEpoch, so they remount on a changed identity;
 * - other detail views (meta.isDetail: yaml, logs, exec, files, deploy) hold a
 *   shell, stream, transfer or edit bound to one target and are keyed on that
 *   target, so a new target is a fresh mount and an identity change never
 *   remounts them. The rule follows isDetail rather than a per-route flag: a
 *   new detail view is safe without its author remembering a reset;
 * - every other route has no key.
 * A detail view with meta.queryNotTarget is keyed on its path alone: its query
 * is read once at mount (the create page's starting namespace).
 */
import type { LocationQuery, RouteMeta } from 'vue-router'
import { dataViewKey } from '@/composables/useIdentityChange'

/** The parts of a route the key depends on (a RouteLocation satisfies it). */
export interface RouteViewTarget {
  path: string
  query: LocationQuery
  meta: RouteMeta
}

function firstQueryValue(value: LocationQuery[string] | undefined): string {
  const first = Array.isArray(value) ? value[0] : value
  return first ?? ''
}

/**
 * The target of a detail view: its path (cluster, resource type, name, view)
 * plus the namespace and container query. Other query keys (yaml `mode`) are
 * read once at mount and are not part of the target.
 */
export function routeViewKey(route: RouteViewTarget, epoch: number): string | undefined {
  if (route.meta.reopenOnIdentity) return dataViewKey(epoch)
  if (!route.meta.isDetail) return undefined
  if (route.meta.queryNotTarget) return `target:${JSON.stringify([route.path])}`
  return `target:${JSON.stringify([route.path, firstQueryValue(route.query.ns), firstQueryValue(route.query.container)])}`
}
