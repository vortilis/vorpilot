/**
 * previousRoute.ts — the route the app's last navigation left, for a page
 * that must know where Back really goes. history.state.back alone is not
 * enough: an address typed into the tab gets a new entry whose state the
 * router copies from the page before it, back included — so it names the
 * entry before that one. A page compares the two: equal, Back goes there.
 *
 * A leaf (no imports of the app): the router registers it once
 * (trackPreviousRoute); a reload or a new tab starts with none.
 */
import type { RouteLocationNormalized, Router } from 'vue-router'

let previous: RouteLocationNormalized | null = null

/** Records the route each finished navigation left; the initial (empty) location counts as none. */
export function trackPreviousRoute(router: Router): void {
  router.afterEach((_to, from, failure) => {
    if (!failure) previous = from.matched.length > 0 ? from : null
  })
}

/** The route the last finished navigation left, or null. */
export function previousRoute(): RouteLocationNormalized | null {
  return previous
}
